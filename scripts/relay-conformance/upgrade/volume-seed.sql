-- Input only for test-pg-volume.sh in its private, socket-only cluster.
\set ON_ERROR_STOP on
BEGIN;
SELECT 1 AS ready
WHERE current_user = 'volume_sample' AND current_database() = 'volume_source'
  AND current_setting('listen_addresses') = '' AND :'scale'::integer IN (1, 10, 50)
  AND (SELECT count(*) FROM schema_migrations) = 11
\gset
INSERT INTO users (email, email_canonical, display_name)
SELECT addr, addr, 'sample-' || i
FROM generate_series(1, 300 * :scale) i
CROSS JOIN LATERAL (SELECT 'user-' || i || '@example.test' AS addr) a;

INSERT INTO invocations
    (org_id, user_id, request_id, model, status, prompt_tokens, completion_tokens, cost_usd)
SELECT 50000 + i % 50, 1 + i % (300 * :scale), 'hot-' || i, 'group-' || (i % 51),
       CASE WHEN i % 9 = 0 THEN 'error' ELSE 'success' END, i, 5, i * 0.00001001
FROM generate_series(1, 3000 * :scale) i;

INSERT INTO invocations_archive
    (id, org_id, user_id, request_id, model, status, prompt_tokens, completion_tokens, cost_usd)
SELECT 900000 + i, 50000 + i % 50, 1 + i % (300 * :scale),
       'cold-' || i, 'group-' || (i % 51), 'success', 17, i, i * 0.00002343
FROM generate_series(1, 1000 * :scale) i;

-- Reserve existing archived IDs before any subsequent insert.
SELECT setval(pg_get_serial_sequence('invocations', 'id'), max(id)) FROM invocations_archive;
INSERT INTO invocation_contents (invocation_id, request_id, request_content, response_content)
SELECT id, request_id, 'input-' || id, 'output-' || id FROM invocations WHERE id % 100 = 0;

INSERT INTO usage_daily_stats
    (stat_date, org_id, model, request_count, success_count, prompt_tokens, completion_tokens, cost_usd)
SELECT DATE '2026-11-17', 50000 + i, 'group-' || (i % 51), 21, 19, i, i % 4, 0.00112233 * i
FROM generate_series(1, 500 * :scale) i;
COMMIT;
