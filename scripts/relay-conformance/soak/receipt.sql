-- PostgreSQL 16. Bind org id, numeric key id, request id and settlement
-- sequence in a READ ONLY snapshot. Zero rows means unknown, never unpaid.
WITH pending AS MATERIALIZED (
    SELECT l.org_id, l.request_id, l.cost_usd, k.used_amount,
           CASE WHEN l.response_content IS JSON OBJECT WITH UNIQUE KEYS
                 AND pg_input_is_valid(l.response_content, 'jsonb')
                THEN l.response_content::jsonb -> 'pending_settlement' END AS p
    FROM logs l
    JOIN api_keys k ON k.org_id = l.org_id AND k.id = l.api_key_id
    WHERE current_setting('transaction_read_only') = 'on'
      AND l.org_id = $1::bigint AND l.api_key_id = $2::bigint
      AND l.request_id = $3::text AND $4::int > 0
      AND l.modality = 'realtime' AND l.error_brief = 'billing_unknown'
      AND l.status_code = 503 AND l.finish_reason = 'unknown'
), unresolved AS (
    SELECT q.org_id, q.request_id, q.cost_usd, q.used_amount, t.delivery,
           CASE WHEN (q.p ->> 'expected_usd') ~ '^[0-9]{1,12}([.][0-9]{1,8})?$'
                THEN (q.p ->> 'expected_usd')::numeric END AS expected
    FROM pending q
    JOIN invocation_attempts t ON t.org_id = q.org_id AND t.request_id = q.request_id
        AND t.attempt::text = q.p ->> 'turn'
    WHERE q.p ->> 'stage' = 'commit'
      AND jsonb_typeof(q.p -> 'turn') = 'number'
      AND jsonb_typeof(q.p -> 'sequence') = 'number'
      AND q.p ->> 'sequence' = $4::int::text
      AND t.operation = 'turn' AND t.terminal = 'unknown'
      AND t.status_code = 503 AND t.error_family = 'billing'
      AND t.delivery IN ('none', 'partial')
      AND NOT EXISTS (
          SELECT 1 FROM invocation_attempts other
          WHERE other.org_id = q.org_id AND other.request_id = q.request_id
            AND other.attempt = t.attempt AND other.event_seq <> t.event_seq
      )
)
SELECT h.captured_amount AS visible_charge, u.cost_usd AS logged_session_cost,
       u.used_amount AS cumulative_key_usage, u.delivery AS original_delivery
FROM unresolved u
JOIN ledger_accounts a ON a.org_id = u.org_id AND a.type = 'user_credit'
JOIN ledger_holds h ON h.account_id = a.id
    AND h.idempotency_key = 'rt:' || u.request_id || ':' || $4::int::text
    AND h.ref_type = 'realtime' AND h.ref_id = u.request_id
    AND h.status = 1 AND h.amount = u.expected AND h.captured_amount = u.expected
JOIN ledger_journal j ON j.hold_id = h.id AND j.account_id = a.id AND j.kind = 'capture'
WHERE u.expected > 0 AND j.idempotency_key = 'capture:' || h.id::text
    AND j.ref_type = h.ref_type AND j.ref_id = h.ref_id AND j.delta = -u.expected
    AND (SELECT count(*) FROM unresolved) = 1
    AND NOT EXISTS (
        SELECT 1 FROM ledger_journal extra
        WHERE extra.hold_id = h.id AND extra.kind = 'capture' AND extra.id <> j.id
    );
