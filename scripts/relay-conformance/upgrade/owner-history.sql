-- Run only in the isolated 0011 fixture, after the client creates
-- two synthetic accounts and before it sends the first chat request.
\set ON_ERROR_STOP on
BEGIN;
SET LOCAL statement_timeout = '3s';
SET LOCAL lock_timeout = '250ms';
SET LOCAL search_path = pg_catalog;

SELECT 1 AS ready
WHERE current_database() = 'kernel_sample'
  AND current_user = 'sample_runner'
  AND (SELECT count(*) = 11 AND max(version) = '0011_invocation_contents_pg'
       FROM public.schema_migrations)
  AND (SELECT count(*) = 2 FROM public.users
       WHERE email IN ('continuity@example.test', 'unrelated@example.test'))
  AND (SELECT count(*) = 1 FROM public.api_keys WHERE name = 'kernel-isolated')
\gset

INSERT INTO public.invocations_archive
    (id, org_id, request_id, model, status, status_code, created_at)
SELECT 900003, org_id, 'kernel-owner-archive', 'prior-model', 'success', 200, now() - interval '2 days'
FROM public.api_keys WHERE name = 'kernel-isolated'
RETURNING 1 AS added
\gset
COMMIT;
