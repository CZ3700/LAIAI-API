-- Companion to pg-layout.sql for the legacy 0011 database only.
-- Pass the layout check first. A clear instant cannot authorize a cutover.
-- Return booleans only. No payload, identifiers, amounts or SQL text.
\set ON_ERROR_STOP on
BEGIN ISOLATION LEVEL REPEATABLE READ READ ONLY;
SET LOCAL lock_timeout = '200ms';
SET LOCAL statement_timeout = '1500ms';
SET LOCAL idle_in_transaction_session_timeout = '6s';
SET LOCAL search_path = pg_catalog;
SELECT 1 AS expected_legacy
WHERE current_setting('transaction_read_only')='on'
  AND current_setting('server_version_num')::int/10000=16
  AND (SELECT count(*)=11 AND max(version)='0011_invocation_contents_pg'
         FROM public.schema_migrations)
  AND (SELECT count(*)=8 AND bool_and(c.relkind='r' AND NOT row_security_active(c.oid))
         FROM pg_class c JOIN pg_namespace n ON n.oid=c.relnamespace
        WHERE n.nspname='public' AND c.relname IN
          ('tasks','ledger_holds','notify_outbox','schema_migrations',
           'users','usage_daily_stats','invocations','invocations_archive'))
\gset

WITH locks AS MATERIALIZED (
    SELECT relation,locktype,classid,objid,objsubid
    FROM pg_locks
    WHERE database=(SELECT oid FROM pg_database WHERE datname=current_database())
      AND pid IS DISTINCT FROM pg_backend_pid()
)
SELECT NOT EXISTS (SELECT 1 FROM public.tasks WHERE status IN ('queued','running')) AS tasks_clear,
       NOT EXISTS (SELECT 1 FROM public.ledger_holds WHERE status=0) AS holds_clear,
       NOT EXISTS (SELECT 1 FROM public.notify_outbox WHERE status='pending') AS outbox_clear,
       NOT EXISTS (SELECT 1 FROM locks WHERE locktype='relation' AND relation IN
           ('public.users'::regclass, 'public.invocations'::regclass,
            'public.invocations_archive'::regclass, 'public.usage_daily_stats'::regclass)) AS tables_clear,
       NOT EXISTS (SELECT 1 FROM locks WHERE locktype='advisory' AND objsubid=1
           AND (classid::bigint << 32) + objid::bigint = 7829140001) AS migrator_clear
\gset
\echo tasks_clear=:tasks_clear holds_clear=:holds_clear outbox_clear=:outbox_clear tables_clear=:tables_clear migrator_clear=:migrator_clear
-- Zero rows stop psql without causing any server-side error.
SELECT 1 AS sampled WHERE :'tasks_clear'::boolean AND :'holds_clear'::boolean AND :'outbox_clear'::boolean
                         AND :'tables_clear'::boolean AND :'migrator_clear'::boolean
\gset
ROLLBACK;
