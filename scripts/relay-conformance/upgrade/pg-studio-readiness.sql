-- A fixed, read-only inventory. Run with psql -X -qAtw on the LAIAI primary.
-- Uses public model identifiers only. No customer rows, hosts or key material are returned.
\set ON_ERROR_STOP on
\set VERBOSITY terse
BEGIN ISOLATION LEVEL REPEATABLE READ READ ONLY;
SET LOCAL search_path = pg_catalog;
SET LOCAL statement_timeout = '3s';
SET LOCAL lock_timeout = '300ms';
SET LOCAL idle_in_transaction_session_timeout = '6s';
SELECT 'database', current_setting('transaction_read_only'), pg_is_in_recovery(),
       current_setting('server_version_num')::int/10000, count(*), max(left(version,4))
FROM public.schema_migrations;
SELECT 'studio', count(*), bool_or(tablename='playground_2026_workflows'),
       bool_or(tablename='playground_2026_workflow_assets')
FROM pg_tables WHERE schemaname='public' AND tablename LIKE 'playground\_2026\_%';
SELECT 'settings', count(*) FILTER (WHERE name='pg2026_schemes_json'),
       count(*) FILTER (WHERE name='pg2026_user_nav_modules'),
       count(*) FILTER (WHERE name='pg2026_model_overrides')
FROM public.ext_settings;
WITH nav AS (
    SELECT CASE WHEN value IS JSON ARRAY THEN value::jsonb ELSE '[]'::jsonb END AS items
    FROM public.ext_settings WHERE name='pg2026_user_nav_modules'
)
SELECT 'tool', item->>'id', item->>'enabled'='true'
FROM nav, jsonb_array_elements(items) item
WHERE item->>'id' IN ('image','video','video_enhance','image_edit','audio','chat','workflow','skills','skill')
ORDER BY 2;
WITH cfg AS (
    SELECT coalesce((SELECT CASE WHEN value IS JSON OBJECT THEN value::jsonb ELSE '{}'::jsonb END
                     FROM public.ext_settings WHERE name='storage_settings' AND btrim(value)<>''),
                    (SELECT CASE WHEN value IS JSON OBJECT THEN value::jsonb->'storage' END
                     FROM public.ext_settings WHERE name='v1_full_settings_json'), '{}'::jsonb) j
), storage AS (
    SELECT j, CASE lower(btrim(coalesce(j->>'default_provider','')))
        WHEN 'cos' THEN 'cos' WHEN 'tos' THEN 'tos' WHEN '' THEN 'off'
        WHEN 'none' THEN 'off' ELSE 'unknown' END kind FROM cfg
)
SELECT 'storage', kind,
       (SELECT count(*) FROM unnest(ARRAY[CASE WHEN kind='cos' THEN 'secret_id' ELSE 'access_key' END,
                                           'secret_key','endpoint','region','bucket']) field
        WHERE btrim(coalesce(j->>(kind||'_'||field),''))<>'') FROM storage;
SELECT 'groups', count(*) FILTER (WHERE status=1), count(*) FILTER (WHERE status=1 AND is_public=1),
       (SELECT count(*) FROM public.service_group_grants)
FROM public.group_ratios;
SELECT 'channels', count(*), count(*) FILTER (WHERE status=1), count(*) FILTER (WHERE status=2)
FROM public.channels WHERE owner_org_id=0;
SELECT 'asr_preset', is_active, billing_type='requests', billing_rule='standard', fixed_rate
FROM public.billing_rules WHERE pid='79321';
SELECT 'asr_catalog', count(*), count(*) FILTER (WHERE is_active=1 AND is_listed=1)
FROM public.model_rule_bindings
WHERE concat_ws(' ',model,original_id,display_name,model_alias) ~* 'whisper|transcri|asr|语音识别|语音转文字|录音转文字|语音转写';
WITH platform AS (
    SELECT ch.id,ch.models,
        CASE WHEN EXISTS (SELECT 1 FROM public.channel_sub_targets WHERE channel_id=ch.id)
             THEN EXISTS (SELECT 1 FROM public.channel_sub_targets st
                          JOIN public.channel_configs cfg ON cfg.id=st.config_id
                          WHERE st.channel_id=ch.id AND st.status=1 AND cfg.status=1 AND cfg.api_key_enc<>'')
             WHEN EXISTS (SELECT 1 FROM public.channel_credentials WHERE channel_id=ch.id)
             THEN EXISTS (SELECT 1 FROM public.channel_credentials k
                          WHERE k.channel_id=ch.id AND k.status=1 AND k.credential_enc<>'')
             ELSE ch.credential_enc<>'' END AS configured,
        CASE WHEN EXISTS (SELECT 1 FROM public.channel_groups WHERE channel_id=ch.id)
             THEN EXISTS (SELECT 1 FROM public.channel_groups g
                          WHERE g.channel_id=ch.id AND g.status=1)
             ELSE true END AS grouped
    FROM public.channels ch WHERE ch.status=1 AND ch.owner_org_id=0
), routes AS (
    SELECT p.id,m.model,p.configured,p.grouped,m.billing_rule_id,m.forward_rule_id
    FROM platform p JOIN public.channel_models m ON m.channel_id=p.id AND m.enabled=1
    UNION ALL
    SELECT p.id,btrim(k),p.configured,p.grouped,0,0 FROM platform p,unnest(string_to_array(p.models,',')) k
    WHERE NOT EXISTS (SELECT 1 FROM public.channel_models WHERE channel_id=p.id)
), overrides AS (
    SELECT coalesce((SELECT CASE WHEN value IS JSON OBJECT THEN value::jsonb END
        FROM public.ext_settings WHERE name='pg2026_model_overrides'),'{}'::jsonb) j
), catalog AS (
    SELECT b.model,b.billing_rule_id,
           coalesce(o.j->nullif(b.mid,''),o.j->b.model,'{}'::jsonb)->>'enabled' IS DISTINCT FROM 'false' AS shown,
           concat_ws(' ',b.model,b.original_id,b.display_name,b.model_alias)
               ~* 'whisper|transcri|asr|语音识别|语音转文字|录音转文字|语音转写' AS asr
    FROM public.model_rule_bindings b CROSS JOIN overrides o
    WHERE b.is_active=1 AND b.is_listed=1
)
SELECT 'model',regexp_replace(left(b.model,120),'[[:cntrl:]|]','','g'),b.shown,
       count(distinct r.id),count(distinct r.id) FILTER (WHERE r.configured AND r.grouped),
       count(distinct r.id) FILTER (WHERE r.configured AND r.grouped AND (br.id IS NOT NULL OR pr.id IS NOT NULL)),
       b.asr,CASE WHEN b.asr THEN string_agg(DISTINCT
           CASE WHEN br.id IS NOT NULL THEN concat_ws('/',br.billing_type,br.billing_rule,br.fixed_rate)
                WHEN pr.id IS NOT NULL THEN 'per_call/'||pr.transcription_usd_per_call ELSE 'missing' END,',') END
FROM catalog b LEFT JOIN routes r ON r.model=b.model
LEFT JOIN public.billing_rules extra ON extra.id=r.billing_rule_id AND extra.is_active=1
LEFT JOIN public.billing_rules br ON br.id=coalesce(extra.id,b.billing_rule_id) AND br.is_active=1
LEFT JOIN public.model_prices pr ON pr.model=b.model
GROUP BY b.model,b.shown,b.asr ORDER BY b.model;
SELECT to_regclass('public.logs') IS NOT NULL AS current_logs \gset
\if :current_logs
\set log_table public.logs
\else
\set log_table public.invocations
\endif
WITH sample AS (
    SELECT model,channel_id,status_code,created_at FROM :log_table
    WHERE created_at>now()-interval '7 days' ORDER BY created_at DESC LIMIT 2000
)
SELECT 'recent',regexp_replace(left(s.model,120),'[[:cntrl:]|]','','g'),
       count(*) FILTER (WHERE s.status_code BETWEEN 200 AND 299),
       count(*) FILTER (WHERE s.status_code IN (401,403)),
       count(*) FILTER (WHERE s.status_code=429),
       count(*) FILTER (WHERE s.status_code>=500)
FROM sample s JOIN public.channels c ON c.id=s.channel_id AND c.owner_org_id=0
JOIN public.model_rule_bindings b ON b.model=s.model AND b.is_listed=1 AND b.is_active=1
GROUP BY s.model ORDER BY s.model;
ROLLBACK;
