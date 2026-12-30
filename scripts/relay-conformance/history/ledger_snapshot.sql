-- Run as a single statement in a READ ONLY transaction on an isolated copy.
-- Compatible with 0015 and later. No identities, amounts or content leave the query.
WITH postings AS (
    SELECT account_id, sum(delta) AS posted, count(*) AS entries
    FROM ledger_journal GROUP BY account_id
), reservations AS (
    SELECT account_id, sum(amount) FILTER (WHERE status = 0) AS held
    FROM ledger_holds GROUP BY account_id
), accounts AS (
    SELECT count(a.id) AS account_rows, coalesce(sum(p.entries), 0) AS journal_rows,
           count(*) FILTER (WHERE a.id IS NULL) AS missing_accounts,
           count(*) FILTER (WHERE a.posted_balance <> coalesce(p.posted, 0)
                                  OR a.posted_balance = 'NaN'::numeric) AS posted_drift,
           count(*) FILTER (WHERE a.held_amount <> coalesce(r.held, 0)
                                  OR a.held_amount = 'NaN'::numeric) AS held_drift
    FROM ledger_accounts a
    FULL JOIN postings p ON p.account_id = a.id
    FULL JOIN reservations r ON r.account_id = coalesce(a.id, p.account_id)
), captures AS (
    -- An overage is a separate debit. A capture of zero has no journal row.
    SELECT hold_id, count(*) AS entries, min(account_id) AS account_id,
           min(ref_type) AS ref_type, min(ref_id) AS ref_id, min(delta) AS delta
    FROM ledger_journal WHERE kind = 'capture' GROUP BY hold_id
), holds AS (
    SELECT count(h.id) AS hold_rows,
           count(*) FILTER (WHERE h.status = 0) AS active_holds,
           count(*) FILTER (WHERE h.status NOT IN (0, 1, 2) OR h.amount <= 0
                               OR h.amount = 'NaN'::numeric OR h.captured_amount = 'NaN'::numeric
                               OR h.captured_amount NOT BETWEEN 0 AND h.amount
                               OR (h.status <> 1 AND h.captured_amount <> 0)) AS invalid_holds,
           count(*) FILTER (WHERE h.id IS NOT NULL AND
               CASE WHEN h.status = 1 AND h.captured_amount > 0 THEN
                   c.entries IS DISTINCT FROM 1 OR c.account_id <> h.account_id
                   OR c.ref_type <> h.ref_type OR c.ref_id <> h.ref_id
                   OR c.delta <> -h.captured_amount
               ELSE c.entries IS NOT NULL END) AS capture_mismatch,
           coalesce(sum(c.entries) FILTER (WHERE h.id IS NULL), 0) AS orphan_captures
    FROM ledger_holds h FULL JOIN captures c ON c.hold_id = h.id
), bindings AS (
    SELECT t.status, h.status AS hold_state,
           h.id IS NULL OR a.id IS NULL OR a.org_id <> t.org_id OR a.type <> 'user_credit'
           OR h.ref_type <> 'task' OR h.ref_id <> t.task_id AS mismatched
    FROM tasks t
    LEFT JOIN ledger_holds h ON h.id = t.hold_id
    LEFT JOIN ledger_accounts a ON a.id = h.account_id
), jobs AS (
    SELECT count(*) AS task_rows,
           count(*) FILTER (WHERE status IN ('queued', 'running')) AS pending_tasks,
           count(*) FILTER (WHERE mismatched) AS task_binding,
           count(*) FILTER (WHERE NOT mismatched AND
               CASE WHEN status IN ('queued', 'running') THEN hold_state <> 0
                    WHEN status = 'succeeded' THEN hold_state <> 1
                    WHEN status IN ('failed', 'cancelled') THEN hold_state <> 2
                    ELSE true END) AS task_state
    FROM bindings
), stranded AS (
    SELECT count(*) AS unbound_active_tasks FROM ledger_holds h
    WHERE h.status = 0 AND h.ref_type = 'task' AND NOT EXISTS (
        SELECT 1 FROM tasks t WHERE t.task_id = h.ref_id AND t.hold_id = h.id
    )
)
SELECT row_to_json(counts)::text AS report
FROM (SELECT 1 AS version, accounts.*, holds.*, jobs.*, stranded.*
      FROM accounts CROSS JOIN holds CROSS JOIN jobs CROSS JOIN stranded) counts
WHERE current_setting('transaction_read_only') = 'on';
