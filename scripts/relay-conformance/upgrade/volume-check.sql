-- Additional invariants for both upgrade paths and the independently restored head.
\set ON_ERROR_STOP on
BEGIN READ ONLY;
SELECT 1 AS passed
WHERE (SELECT count(*) = 300 * :scale AND count(DISTINCT uid) = count(*)
              AND bool_and(uid = '100' || lpad(((id * 7919 + 810834) % 10000000)::text, 7, '0'))
       FROM users)
  AND (SELECT count(*) = 3000 * :scale AND count(u.id) = count(*)
       FROM logs l LEFT JOIN users u ON u.id = l.user_id)
  AND (SELECT count(*) = 1000 * :scale AND count(u.id) = count(*)
       FROM logs_archive a LEFT JOIN users u ON u.id = a.user_id)
  AND (SELECT count(*) = 30 * :scale
       FROM invocation_contents c JOIN logs l ON (l.id, l.request_id) = (c.invocation_id, c.request_id))
  AND (SELECT count(*) = 500 * :scale AND count(DISTINCT id) = count(*)
              AND bool_and(user_id = 0 AND api_key_id = 0 AND channel_id = 0 AND action_type = ''
                           AND fail_count = 2 AND total_tokens = prompt_tokens + completion_tokens)
       FROM usage_daily_stats)
\gset

WITH wanted (rel, idx) AS (VALUES
    ('logs', 'idx_logs_user_created'),
    ('logs_archive', 'idx_logs_archive_created_id'),
    ('logs_archive', 'idx_logs_archive_user_created'),
    ('usage_daily_stats', 'uidx_usage_daily_stats_dims'),
    ('usage_daily_stats', 'idx_usage_daily_stats_date_org'),
    ('usage_daily_stats', 'idx_usage_daily_stats_date_user'),
    ('usage_daily_stats', 'idx_usage_daily_stats_date_model'))
SELECT 1 AS indexes_ok, count(*) AS indexes, sum(pg_relation_size(indexrelid)) AS index_bytes
FROM wanted w
JOIN pg_index i ON i.indrelid = to_regclass('public.' || w.rel)
               AND i.indexrelid = to_regclass('public.' || w.idx)
WHERE i.indisready AND i.indisvalid AND i.indislive AND pg_relation_size(indexrelid) > 0
HAVING count(*) = 7
\gset
\echo indexes=:indexes bytes=:index_bytes
ROLLBACK;
