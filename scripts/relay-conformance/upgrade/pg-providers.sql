-- For the 0011 primary only. Run pg-layout.sql for 11 first.
-- Match the fixed provider snapshot in history/providers.py. Keep disabled
-- rows in scope. No channel IDs, owner IDs, counts or field values are output.
\set ON_ERROR_STOP on
BEGIN ISOLATION LEVEL REPEATABLE READ READ ONLY;
SET LOCAL lock_timeout = '200ms';
SET LOCAL statement_timeout = '1500ms';
SET LOCAL idle_in_transaction_session_timeout = '6s';
SET LOCAL search_path = pg_catalog;
SELECT 1 AS expected_legacy
WHERE current_setting('transaction_read_only')='on'
  AND current_setting('server_version_num')::int/10000=16
  AND NOT pg_is_in_recovery()
  AND (SELECT count(*)=11 AND max(version COLLATE "C")='0011_invocation_contents_pg'
       FROM public.schema_migrations)
  AND (SELECT count(*)=2 AND bool_and(c.relkind='r' AND NOT c.relispartition
                                    AND NOT row_security_active(c.oid))
       FROM pg_class c JOIN pg_namespace n ON n.oid=c.relnamespace
       WHERE n.nspname='public' AND c.relname IN ('channels','schema_migrations'))
\gset

-- Use case-sensitive comparisons, including for the four compatibility
-- aliases. Include Unicode edge whitespace handled by Python str.strip().
WITH inputs AS (
    SELECT id,owner_org_id,provider COLLATE "C" AS name,converter COLLATE "C" AS conversion
    FROM public.channels
), checks AS (
    SELECT owner_org_id,
           id>0 AND owner_org_id>=0 AND conversion IS NOT NULL AND name<>''
             AND name=btrim(name,E' \t\r\n\f\013\034\035\036\037' ||
                     U&'\0085\00A0\1680\2000\2001\2002\2003\2004\2005\2006\2007\2008\2009\200A\2028\2029\202F\205F\3000') AS valid,
           name NOT IN (
                 'bedrock_bearer','coze_chat','dify_chat','jimeng_gateway',
                 'spark_ws','vertex_express','xai_video') AS no_collision,
           conversion IN ('','none','openai_chat_to_anthropic_messages',
                          'openai_chat_to_gemini_generate_content','openai_chat_to_openai_responses') AS known_converter,
           conversion<>'' OR name IN (
                 'advanced_custom','ai360','anthropic','azure','baidu','bedrock',
                 'cohere','dashscope','deepseek','doubao','fireworks','gemini',
                 'groq','hailuo','hunyuan','jimeng_video','jina','kimi',
                 'kling','kling_video','lingyiwanwu','midjourney','minimax','minimax_video',
                 'mistral','modelark','moonshot','ollama','oneapi','openai',
                 'openai-responses','openrouter','perplexity','qwen','replicate','siliconflow',
                 'sora','spark','stepfun','submodel','suno','tencent_vod_video',
                 'together','veo','vertex','vidu','vllm','volcengine',
                 'volcengine_media_enhance','wan','xai','xinference','zhipu',
                 'openai_compat','openai_compatible','openai-compatible','兼容') AS declared
    FROM inputs
), assessed AS (
    SELECT *,valid AND no_collision AND known_converter AND declared AS stable FROM checks
)
SELECT coalesce(bool_and(valid IS TRUE),true) AS shape_clear,
       coalesce(bool_and(stable IS TRUE) FILTER (WHERE owner_org_id=0),true) AS platform_clear,
       coalesce(bool_and(stable IS TRUE) FILTER (WHERE owner_org_id>0),true) AS organization_clear,
       coalesce(bool_and(no_collision IS TRUE),true) AS names_clear,
       coalesce(bool_and(known_converter IS TRUE),true) AS converters_clear,
       coalesce(bool_and((declared OR NOT no_collision) IS TRUE),true) AS protocols_clear
FROM assessed
\gset
\echo shape_clear=:shape_clear platform_clear=:platform_clear organization_clear=:organization_clear names_clear=:names_clear converters_clear=:converters_clear protocols_clear=:protocols_clear
SELECT 1 AS sampled
WHERE :'shape_clear'::boolean AND :'platform_clear'::boolean AND :'organization_clear'::boolean
  AND :'names_clear'::boolean AND :'converters_clear'::boolean AND :'protocols_clear'::boolean
\gset
ROLLBACK;
