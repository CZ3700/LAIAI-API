-- Run pg-layout.sql for 27, 28 or 29 first. A quiet sample is not a write barrier.
-- psql -X -qAt -w -f pg-drain.sql, using the primary and an unfiltered reader.
\set ON_ERROR_STOP on
BEGIN ISOLATION LEVEL REPEATABLE READ READ ONLY;
SET LOCAL lock_timeout = '200ms';
SET LOCAL statement_timeout = '2500ms';
SET LOCAL idle_in_transaction_session_timeout = '6s';
SET LOCAL search_path = pg_catalog;

-- Reject replicas, a legacy or partial upgrade, views and filtered reads.
-- These conditions must hold before any per-queue result can be trusted.
SELECT 1 AS expected_current
WHERE current_setting('transaction_read_only')='on'
  AND current_setting('server_version_num')::int/10000=16
  AND NOT pg_is_in_recovery()
  AND (SELECT (count(*)=27 AND max(version COLLATE "C")='0027_key_usage_checkpoints_pg')
           OR (count(*)=28 AND max(version COLLATE "C")='0028_playground_2026_pg')
           OR (count(*)=29 AND max(version COLLATE "C")='0029_poll_progress_pg')
       FROM public.schema_migrations)
  AND (SELECT count(*)=9 AND bool_and(c.relkind='r' AND NOT c.relispartition
                                      AND NOT row_security_active(c.oid))
       FROM pg_class c JOIN pg_namespace n ON n.oid=c.relnamespace
       WHERE n.nspname='public' AND c.relname IN
          ('schema_migrations','tasks','task_runs','ledger_holds','notify_outbox',
           'task_deliveries','relay_response_jobs','asset_claims','task_asset_refs'))
\gset

-- "uncertain" responses, expired claims and deliveries awaiting manual
-- review still need an owner. Never treat lease expiry alone as settlement.
WITH locks AS MATERIALIZED (
    SELECT relation,mode,locktype,classid,objid,objsubid
    FROM pg_locks
    WHERE database=(SELECT oid FROM pg_database WHERE datname=current_database())
      AND pid IS DISTINCT FROM pg_backend_pid()
)
SELECT NOT EXISTS (SELECT 1 FROM public.tasks
                   WHERE (status IN ('succeeded','failed','cancelled')) IS NOT TRUE) AS tasks_clear,
       NOT EXISTS (SELECT 1 FROM public.task_runs WHERE phase IS DISTINCT FROM 'terminal') AS runs_clear,
       NOT EXISTS (SELECT 1 FROM public.ledger_holds WHERE (status IN (1,2)) IS NOT TRUE) AS holds_clear,
       NOT EXISTS (SELECT 1 FROM public.notify_outbox WHERE (status IN ('sent','dead')) IS NOT TRUE) AS outbox_clear,
       NOT EXISTS (SELECT 1 FROM public.task_deliveries
                   WHERE (status IN ('acknowledged','skipped')) IS NOT TRUE) AS deliveries_clear,
       NOT EXISTS (SELECT 1 FROM public.relay_response_jobs WHERE settled IS NOT TRUE) AS responses_clear,
       NOT EXISTS (SELECT 1 FROM public.asset_claims
                   WHERE (state IN ('ready','rejected','deleted')) IS NOT TRUE) AS claims_clear,
       NOT EXISTS (SELECT 1 FROM public.task_asset_refs WHERE released_at IS NULL) AS refs_clear,
       NOT EXISTS (SELECT 1 FROM locks l JOIN pg_class c ON c.oid=l.relation
                   JOIN pg_namespace n ON n.oid=c.relnamespace
                   WHERE n.nspname='public' AND l.locktype='relation'
                     AND l.mode <> 'AccessShareLock') AS tables_clear,
       NOT EXISTS (SELECT 1 FROM locks WHERE locktype='advisory' AND objsubid=1
                   AND (classid::bigint << 32) + objid::bigint = 7829140001) AS migrator_clear,
       NOT EXISTS (SELECT 1 FROM pg_prepared_xacts WHERE database=current_database()) AS prepared_clear
\gset
\echo tasks_clear=:tasks_clear runs_clear=:runs_clear holds_clear=:holds_clear outbox_clear=:outbox_clear deliveries_clear=:deliveries_clear responses_clear=:responses_clear claims_clear=:claims_clear refs_clear=:refs_clear tables_clear=:tables_clear migrator_clear=:migrator_clear prepared_clear=:prepared_clear
SELECT 1 AS sampled
WHERE :'tasks_clear'::boolean AND :'runs_clear'::boolean AND :'holds_clear'::boolean
  AND :'outbox_clear'::boolean AND :'deliveries_clear'::boolean AND :'responses_clear'::boolean
  AND :'claims_clear'::boolean AND :'refs_clear'::boolean AND :'tables_clear'::boolean
  AND :'migrator_clear'::boolean AND :'prepared_clear'::boolean
\gset
ROLLBACK;
