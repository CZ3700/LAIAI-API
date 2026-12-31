-- An inventory of known layouts, not a migration or cutover command.
-- Run with psql -X -v expected=11, 27, 28 or 29 in the public schema.
-- Only the migration history and catalog metadata are read.
\set ON_ERROR_STOP on
BEGIN ISOLATION LEVEL REPEATABLE READ READ ONLY;
SET LOCAL lock_timeout = '400ms';
SET LOCAL statement_timeout = '3s';
SET LOCAL idle_in_transaction_session_timeout = '8s';
SET LOCAL search_path = pg_catalog;

WITH versions AS (
    SELECT array_agg(version::text ORDER BY version COLLATE "C") AS applied
    FROM public.schema_migrations
), expected AS (
    SELECT ARRAY[
        '0001_init_pg',
        '0002_indexes_pg',
        '0003_volc_ark_and_assets_pg',
        '0004_channel_config_sync_pg',
        '0005_tokens_tkeapi_parity_pg',
        '0006_maintenance_and_relay_pg',
        '0007_invocations_zero_err_idx_pg',
        '0008_routing_schema_and_perf_pg',
        '0009_unified_roles_and_team_join_pg',
        '0010_billing_rules_classifications_pg',
        '0011_invocation_contents_pg',
        '0012_users_kyc_redemptions_pg',
        '0013_entity_ids_alignment_pg',
        '0014_logs_archive_and_stats_alignment_pg',
        '0015_full_db_comments_pg',
        '0016_route_revisions_pg',
        '0017_media_workflow_pg',
        '0018_media_assets_pg',
        '0019_attempts_pg',
        '0020_adapter_drivers_pg',
        '0021_response_jobs_pg',
        '0022_response_references_pg',
        '0023_context_revision_pg',
        '0024_scoped_route_revision_pg',
        '0025_task_step_trace_pg',
        '0026_adapter_account_pg',
        '0027_key_usage_checkpoints_pg',
        '0028_playground_2026_pg',
        '0029_poll_progress_pg'
    ]::text[] AS manifest, :'expected'::integer AS n
), relations AS (
    SELECT c.relname, c.oid, c.relkind
    FROM pg_catalog.pg_class c JOIN pg_catalog.pg_namespace ns ON c.relnamespace = ns.oid
    WHERE ns.nspname = 'public'
), added AS (
    SELECT relkind FROM relations WHERE relname IN (
        'logs','logs_archive','user_kyc','redemption_codes','redemption_logs','route_generation',
        'route_revisions','task_runs','task_steps','task_events','task_artifacts','task_invocation_receipts',
        'adapter_versions','adapter_bindings','relay_response_jobs','relay_response_references','key_usage_checkpoints'
    )
), studio AS (
    SELECT relkind FROM relations WHERE relname IN (
        'playground_2026_assets','playground_2026_albums','playground_2026_album_items',
        'playground_2026_conversations','playground_2026_conversation_messages',
        'playground_2026_user_prefs','playground_2026_user_model_configs','playground_2026_space_grants',
        'playground_2026_skill_categories','playground_2026_skills',
        'playground_2026_workflows','playground_2026_workflow_assets'
    )
), shape AS (
    SELECT
        (SELECT count(*) FROM relations WHERE relname IN
            ('users','channels','api_keys','ledger_accounts','ledger_holds','ledger_journal',
             'usage_daily_stats','invocation_contents','tasks','schema_migrations') AND relkind = 'r') = 10 AS common_ok,
        (SELECT count(*) FROM relations WHERE relname IN ('invocations','invocations_archive') AND relkind = 'r') AS legacy_tables,
        (SELECT count(*) FROM relations WHERE relname IN ('invocations','invocations_archive')) AS legacy_names,
        (SELECT count(*) FROM added WHERE relkind='r') AS head_tables,
        (SELECT count(*) FROM studio WHERE relkind='r') = 12 AND
            EXISTS(SELECT 1 FROM pg_attribute a JOIN relations r ON a.attrelid=r.oid
                   WHERE r.relname='api_keys' AND a.attname='only_playground_2026'
                     AND NOT a.attisdropped AND a.atttypid='int2'::regtype
                     AND a.attnotnull AND a.atthasdef) AS studio_ok,
        EXISTS(SELECT 1 FROM pg_proc p
               WHERE p.oid=to_regprocedure('public.laiai_poll_progress(bigint,varchar,varchar,bigint,varchar,varchar,bigint,bigint,bigint,timestamptz,timestamptz)')
                 AND p.prokind='f' AND p.prorettype='void'::regtype
                 AND NOT p.prosecdef AND p.provolatile='v') AS progress_ok,
        (SELECT count(*) FROM added) + (SELECT count(*) FROM relations WHERE relname='invocation_attempts') AS head_names,
        EXISTS(SELECT 1 FROM relations WHERE relname='invocation_attempts' AND relkind='p') AS has_partitions,
        (SELECT array_agg(a.attname::text ORDER BY k.pos)
         FROM pg_index i JOIN relations r ON r.oid=i.indrelid
         CROSS JOIN LATERAL unnest(i.indkey) WITH ORDINALITY k(attnum,pos)
         JOIN pg_attribute a ON a.attrelid=i.indrelid AND a.attnum=k.attnum
         WHERE r.relname='usage_daily_stats' AND i.indisprimary AND i.indisvalid AND i.indisready) AS daily_pk,
        (SELECT array_agg(a.attname::text ORDER BY k.pos)
         FROM pg_index i JOIN relations r ON r.oid=i.indrelid JOIN relations idx ON idx.oid=i.indexrelid
         CROSS JOIN LATERAL unnest(i.indkey) WITH ORDINALITY k(attnum,pos)
         JOIN pg_attribute a ON a.attrelid=i.indrelid AND a.attnum=k.attnum
         WHERE r.relname='usage_daily_stats' AND idx.relname='uidx_usage_daily_stats_dims' AND i.indisunique
           AND i.indisvalid AND i.indisready AND i.indpred IS NULL) AS daily_dims,
        EXISTS(SELECT 1 FROM pg_attribute a JOIN relations r ON a.attrelid=r.oid
               WHERE r.relname='users' AND a.attname='uid' AND NOT a.attisdropped) AS has_uid
), checks AS (
    SELECT current_setting('transaction_read_only') = 'on' AS read_only,
           current_setting('server_version_num')::integer / 10000 = 16 AS pg16,
           n IN (11,27,28,29) AND applied=manifest[1:n] AS history_ok,
           common_ok AND (n < 28 OR studio_ok) AND (n < 29 OR progress_ok) AND CASE
            WHEN n = 11 THEN legacy_tables=2 AND head_names=0 AND NOT has_uid AND
                daily_pk=ARRAY['stat_date','org_id','model'] AND daily_dims IS NULL
            WHEN n IN (27,28,29) THEN legacy_names=0 AND head_tables=17 AND has_partitions AND has_uid AND
                daily_pk=ARRAY['id'] AND daily_dims=ARRAY['stat_date','org_id','user_id','model','api_key_id','channel_id','action_type']
            ELSE false
           END AS tables_ok
    FROM versions,expected,shape
)
SELECT coalesce(read_only AND pg16 AND history_ok AND tables_ok,false) AS shape_ok,
       coalesce(history_ok,false) AS history_ok, coalesce(tables_ok,false) AS tables_ok,
       pg16, read_only FROM checks
\gset
\echo read_only=:read_only postgres16=:pg16 history_ok=:history_ok tables_ok=:tables_ok
-- Zero result rows cause psql's \gset to stop with a non-zero exit. No
-- server-side error or write is required to reject a mismatched target.
SELECT 1 AS ready WHERE :'shape_ok'::boolean
\gset
SELECT c.relname, pg_total_relation_size(c.oid) AS bytes_including_indexes
FROM pg_class c JOIN pg_namespace n ON c.relnamespace=n.oid
WHERE n.nspname='public' AND c.relname IN ('users','invocations','invocations_archive','logs','logs_archive','usage_daily_stats')
ORDER BY c.relname;
ROLLBACK;
