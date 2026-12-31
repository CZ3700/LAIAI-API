-- Additional checks for a 0028 -> 0029 handoff, after pg-layout.sql
-- and pg-drain.sql. Count only. Do not log objects, paths or task IDs.
\set ON_ERROR_STOP on
BEGIN ISOLATION LEVEL REPEATABLE READ READ ONLY;
SET LOCAL lock_timeout = '200ms';
SET LOCAL statement_timeout = '2500ms';
SET LOCAL search_path = pg_catalog;

SELECT 1 AS studio_visible
WHERE NOT pg_is_in_recovery()
  AND NOT row_security_active('public.playground_2026_assets'::regclass)
  AND (SELECT count(*)=4 FROM generate_series(0,1) d CROSS JOIN (VALUES ('log'), ('tsk')) s(prefix)
       JOIN pg_inherits i ON i.inhparent='public.invocation_attempts'::regclass
        AND i.inhrelid=to_regclass('public.inv_attempt_'||prefix||'_'||
             to_char((now() AT TIME ZONE 'UTC')::date+d, 'YYYYMMDD')))
\gset

SELECT count(*) FILTER (WHERE status NOT IN ('done','error')) AS pending,
       count(*) FILTER (WHERE source_type='work' AND status='pending'
                         AND coalesce(upstream_task_id,'')='') AS unlinked,
       count(*) FILTER (WHERE source_type='upload' AND status='pending') AS uploads,
       count(*) FILTER (WHERE source_type='work' AND status='done'
                         AND coalesce(object_key,'')='') AS unpersisted
FROM public.playground_2026_assets WHERE is_deleted=0
\gset
\echo pending=:pending unlinked=:unlinked uploads=:uploads unpersisted=:unpersisted
-- Completed temporary downloads may still exist. Preserve them across
-- this forward-only rollout and never use a snapshot for a live rollback.
SELECT 1 AS studio_idle WHERE :'pending'::bigint=0
\gset
ROLLBACK;
