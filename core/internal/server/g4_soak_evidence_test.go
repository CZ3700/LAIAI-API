//go:build unix && g4restart

package server

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
	"gorm.io/gorm"
)

// Read exact numeric equalities in PG after the handler, poller and
// recorder have joined. No sweep or forced reconciliation is run here.
func soakEvidence(t *testing.T, out string, db *gorm.DB, cache *redis.Client, metrics map[string]any, active int64, elapsed time.Duration) {
	t.Helper()
	var leases int64
	keys, err := cache.Keys(t.Context(), hotPrefix+"*").Result()
	hotRequire(t, err)
	for _, key := range keys {
		n, err := cache.ZCard(t.Context(), key).Result()
		hotRequire(t, err)
		leases += n
	}
	var drain map[string]any
	hotRequire(t, db.Raw(soakDrainSQL).Scan(&drain).Error)
	drain["elapsed_ms"], drain["in_flight"] = elapsed.Milliseconds(), active
	drain["redis_leases"], drain["dropped"] = leases, metrics["log_drops"]
	for _, key := range []string{"attempt_drops", "active", "queued", "dispatches_in_flight"} {
		drain[key] = metrics[key]
	}
	hotSave(t, out, "drain", drain)

	rows, err := db.Raw(soakAttemptsSQL).Rows()
	hotRequire(t, err)
	defer rows.Close()
	w := soakFile(t, out, "attempts")
	for rows.Next() {
		var raw []byte
		hotRequire(t, rows.Scan(&raw))
		hotRequire(t, w.Encode(json.RawMessage(raw)))
	}
	hotRequire(t, rows.Err())
}

// Retain counts only. A lost COMMIT reply, blocked quota, failed capture
// and unavailable recorder have different follow-up paths.
func soakFailure(t *testing.T, out string, db *gorm.DB) {
	t.Helper()
	pool, err := db.DB()
	hotRequire(t, err)
	stats := pool.Stats()
	var diag map[string]any
	hotRequire(t, db.Raw(soakFailureSQL).Scan(&diag).Error)
	diag["db_wait_count"], diag["db_wait_ms"] = stats.WaitCount, stats.WaitDuration.Milliseconds()
	hotSave(t, out, "reconciliation", diag)
}

const soakFailureSQL = `WITH pending AS (
    SELECT org_id,api_key_id,request_id,NULLIF(response_content,'')::jsonb->'pending_settlement' AS p
    FROM logs WHERE modality='realtime' AND error_brief='billing_unknown'
), captures AS (
    SELECT h.id,h.account_id,h.ref_id,h.ref_type,h.amount,h.captured_amount,h.idempotency_key,h.status,
        count(j.hold_id) AS entries,sum(j.delta) AS delta,
        bool_and(j.idempotency_key='capture:'||h.id AND j.ref_type=h.ref_type AND j.ref_id=h.ref_id) AS exact_ref
    FROM ledger_holds h LEFT JOIN ledger_journal j
        ON j.hold_id=h.id AND j.account_id=h.account_id AND j.kind='capture'
    GROUP BY h.id
), late AS (
    SELECT q.org_id,q.api_key_id,c.captured_amount
    FROM pending q
    JOIN ledger_accounts a ON a.org_id=q.org_id AND a.type='user_credit'
    JOIN captures c ON c.account_id=a.id AND c.ref_id=q.request_id AND c.ref_type='realtime'
    WHERE q.p->>'stage'='commit' AND c.idempotency_key='rt:'||q.request_id||':'||(q.p->>'sequence')
        AND c.status=1 AND c.captured_amount>0 AND c.captured_amount=c.amount
        AND c.amount=(q.p->>'expected_usd')::numeric
        AND c.entries=1 AND c.exact_ref AND c.delta=-c.captured_amount
)
SELECT count(*) AS uncertain,
    COALESCE(sum((p->>'readbacks')::int),0) AS readbacks,
    (SELECT count(*) FROM late) AS late_receipts,
    (SELECT count(*) FROM captures WHERE status=2) AS released_holds,
    (SELECT count(*) FROM captures WHERE
        (status=1 AND (captured_amount<=0 OR entries<>1 OR delta IS DISTINCT FROM -captured_amount))
        OR (status<>1 AND entries>0)) AS inconsistent_captures,
    (SELECT count(*) FROM api_keys k WHERE used_amount<>COALESCE(
        (SELECT sum(cost_usd) FROM logs l WHERE l.api_key_id=k.id AND l.org_id=k.org_id),0)
        +COALESCE((SELECT sum(captured_amount) FROM late l WHERE l.api_key_id=k.id AND l.org_id=k.org_id),0)
    ) AS remaining_quota_mismatch,
    count(*) FILTER (WHERE p->>'cause'='timeout') AS timed_out,
    count(*) FILTER (WHERE p->>'cause'='storage') AS storage,
    count(*) FILTER (WHERE p->>'stage'='begin') AS begin_pending,
    count(*) FILTER (WHERE p->>'stage'='key_lock') AS key_lock,
    count(*) FILTER (WHERE p->>'stage'='hold') AS reservation,
    count(*) FILTER (WHERE p->>'stage'='account') AS account,
    count(*) FILTER (WHERE p->>'stage'='replay') AS replay,
    count(*) FILTER (WHERE p->>'stage'='quota') AS quota,
    count(*) FILTER (WHERE p->>'stage'='capture') AS capture,
    count(*) FILTER (WHERE p->>'stage'='commit') AS commit_pending,
    (SELECT count(*) FROM ledger_holds WHERE ref_type='realtime' AND status=1) AS captured_turns
FROM pending`

const soakDrainSQL = `SELECT
        (SELECT count(*) FROM task_runs WHERE lease_until IS NOT NULL OR lease_owner<>'') task_leases,
        (SELECT count(*) FROM task_deliveries WHERE lease_until IS NOT NULL) delivery_leases,
        (SELECT count(*) FROM task_deliveries WHERE status NOT IN ('acknowledged','skipped')) pending_deliveries,
        (SELECT count(*) FROM ledger_holds WHERE status=0) holds,
        (SELECT count(*) FROM ledger_holds) total_holds,
        (SELECT count(*) FROM ledger_accounts WHERE held_amount<>0) held_accounts,
        (SELECT count(*) FROM api_keys k WHERE used_amount<>COALESCE(
            (SELECT sum(cost_usd) FROM logs l WHERE l.api_key_id=k.id AND l.org_id=k.org_id),0)) quota_mismatch,
        (SELECT count(*) FROM ledger_holds h LEFT JOIN
            (SELECT hold_id,account_id,count(*) n,sum(delta) delta FROM ledger_journal WHERE kind='capture' GROUP BY hold_id,account_id) j
            ON h.id=j.hold_id AND h.account_id=j.account_id
            WHERE h.status<>1 OR h.captured_amount<=0 OR j.n IS DISTINCT FROM 1 OR j.delta<>-h.captured_amount) bad_captures,
        (SELECT count(*) FROM task_runs WHERE phase<>'terminal') unfinished,
        (SELECT count(*) FROM task_runs) runs, (SELECT count(*) FROM tasks) tasks,
        (SELECT count(*) FROM task_steps) steps, (SELECT count(*) FROM task_artifacts) artifacts,
        (SELECT count(*) FROM tasks t WHERE t.status<>'succeeded' OR t.workflow_version<>2
            OR NOT EXISTS (SELECT 1 FROM task_runs r
                JOIN task_steps s USING(task_id,stage,attempt)
                JOIN task_remote_owners o USING(task_id,stage,attempt,upstream_id)
                JOIN task_artifacts a ON a.task_id=r.task_id AND a.org_id=r.org_id AND a.ordinal=1
                JOIN task_events e ON e.task_id=r.task_id AND e.kind='terminal'
                JOIN task_invocation_receipts i ON i.event_id=e.event_id AND i.task_id=r.task_id
                JOIN ledger_holds h ON h.id=t.hold_id
                WHERE r.task_id=t.task_id AND r.org_id=t.org_id AND r.api_key_id=t.api_key_id
                  AND r.lease_epoch>1 AND s.confirmation='accepted' AND s.upstream_id=t.upstream_task_id
                  AND e.revision=r.revision AND e.status=t.status AND i.org_id=t.org_id
                  AND a.visibility='customer' AND a.kind='video' AND h.ref_id=t.task_id AND h.captured_amount=t.cost_usd)) bad_tasks,
        (SELECT count(*) FROM logs WHERE status<>'success' OR status_code<>200 OR attempts<1 OR cost_usd<=0) bad_logs,
        (SELECT count(*) FROM logs) logs`

const soakAttemptsSQL = `SELECT row_to_json(x) FROM (
        SELECT a.request_id,a.org_id,a.operation,a.attempt,a.stream,a.terminal,a.delivery,
            l.request_id AS log_id,l.model,l.attempts,t.upstream_task_id AS remote
        FROM invocation_attempts a
        LEFT JOIN task_runs r ON a.operation='task_create' AND r.initial_request_id=a.request_id AND r.org_id=a.org_id
        LEFT JOIN tasks t ON t.task_id=r.task_id AND t.org_id=a.org_id
        LEFT JOIN logs l ON l.request_id=COALESCE(t.task_id,a.request_id) AND l.org_id=a.org_id AND l.channel_id=a.channel_id
        ORDER BY a.request_id,a.attempt) x`
