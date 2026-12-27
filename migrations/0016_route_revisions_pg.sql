-- A singleton, transactionally updated watermark serializes configuration
-- commits. The event row is the outbox. It never stores keys or rule bodies.
CREATE TABLE IF NOT EXISTS route_generation (
    singleton SMALLINT PRIMARY KEY CHECK (singleton = 1),
    revision BIGINT NOT NULL CHECK (revision >= 1),
    access_revision BIGINT NOT NULL CHECK (access_revision <= revision),
    changed_at TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp()
);
INSERT INTO route_generation(singleton, revision, access_revision)
    VALUES (1, 1, 1) ON CONFLICT DO NOTHING;

CREATE TABLE IF NOT EXISTS route_revisions (
    revision BIGINT PRIMARY KEY,
    access_revision BIGINT NOT NULL,
    kind VARCHAR(24) NOT NULL,
    scope VARCHAR(64) NOT NULL,
    changed_at TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp(),
    checksum VARCHAR(64) NOT NULL,
    published_at TIMESTAMPTZ
);
CREATE INDEX IF NOT EXISTS idx_route_revisions_pending
    ON route_revisions(revision) WHERE published_at IS NULL;
COMMENT ON TABLE route_generation IS '原子路由版本与授权撤销边界';
COMMENT ON TABLE route_revisions IS '不含业务正文的配置事件及待投递记录';

CREATE OR REPLACE FUNCTION laiai_route_changed() RETURNS trigger
LANGUAGE plpgsql AS $route$
DECLARE
    v BIGINT;
    a BIGINT;
    event_time TIMESTAMPTZ := clock_timestamp();
BEGIN
    IF TG_OP='UPDATE' AND NEW IS NOT DISTINCT FROM OLD THEN
        RETURN NULL;
    END IF;
    UPDATE route_generation SET
        access_revision = CASE WHEN TG_ARGV[0]='access' THEN revision + 1 ELSE access_revision END,
        revision = revision + 1, changed_at=event_time
    WHERE singleton=1 RETURNING revision, access_revision INTO STRICT v, a;
    INSERT INTO route_revisions(revision, access_revision, kind, scope, changed_at, checksum)
    VALUES (v, a, TG_OP, TG_TABLE_NAME, event_time,
        encode(sha256(convert_to(concat_ws('/',v,a,TG_OP,TG_TABLE_NAME),'UTF8')),'hex'));
    RETURN NULL;
END;
$route$;

-- Do not invalidate caches for last-used, quota counters or health samples.
CREATE OR REPLACE TRIGGER gateway_route_channels AFTER INSERT OR DELETE OR UPDATE OF
    provider,base_url,credential_enc,owner_org_id,status,models,model_mapping,config_json,
    default_forward_rule_id,user_groups_csv,exclude_user_groups_csv,proxy,param_override,
    header_override,credential_mode,converter,upstream_path,preset_id,raw_provider_type ON channels
    FOR EACH ROW EXECUTE FUNCTION laiai_route_changed('access');
CREATE OR REPLACE TRIGGER gateway_route_policy AFTER UPDATE OF priority,weight,
    upstream_cost_ratio,strict_response,max_concurrent_tasks ON channels
    FOR EACH ROW EXECUTE FUNCTION laiai_route_changed('config');
CREATE OR REPLACE TRIGGER gateway_route_configs AFTER INSERT OR DELETE OR UPDATE OF
    provider_type,base_url,api_key_enc,status,rate,priority,weight ON channel_configs
    FOR EACH ROW EXECUTE FUNCTION laiai_route_changed('access');
CREATE OR REPLACE TRIGGER gateway_route_credentials AFTER INSERT OR DELETE OR UPDATE OF
    channel_id,credential_enc,status,mode_weight ON channel_credentials
    FOR EACH ROW EXECUTE FUNCTION laiai_route_changed('access');
CREATE OR REPLACE TRIGGER gateway_route_keys AFTER DELETE OR UPDATE OF
    key_hash,status,org_id,user_id,group_name,expires_at,model_limits,allow_ips,scopes,
    policy_version,route_policy,rps_limit,rpm_limit,tpm_limit,high_availability,
    quota_limit,daily_quota_limit,weekly_quota_limit,monthly_quota_limit ON api_keys
    FOR EACH ROW EXECUTE FUNCTION laiai_route_changed('access');
CREATE OR REPLACE TRIGGER gateway_route_users AFTER DELETE OR UPDATE OF status ON users
    FOR EACH ROW EXECUTE FUNCTION laiai_route_changed('access');
CREATE OR REPLACE TRIGGER gateway_route_members AFTER DELETE OR UPDATE OF user_id,org_id,role ON org_members
    FOR EACH ROW EXECUTE FUNCTION laiai_route_changed('access');
CREATE OR REPLACE TRIGGER gateway_route_orgs AFTER DELETE OR UPDATE OF status,group_name ON organizations
    FOR EACH ROW EXECUTE FUNCTION laiai_route_changed('access');
CREATE OR REPLACE TRIGGER gateway_route_groups AFTER INSERT OR UPDATE OR DELETE ON group_ratios
    FOR EACH ROW EXECUTE FUNCTION laiai_route_changed('access');
CREATE OR REPLACE TRIGGER gateway_route_grants AFTER INSERT OR UPDATE OR DELETE ON service_group_grants
    FOR EACH ROW EXECUTE FUNCTION laiai_route_changed('access');
CREATE OR REPLACE TRIGGER gateway_route_channel_groups AFTER INSERT OR UPDATE OR DELETE ON channel_groups
    FOR EACH ROW EXECUTE FUNCTION laiai_route_changed('access');
CREATE OR REPLACE TRIGGER gateway_route_models AFTER INSERT OR UPDATE OR DELETE ON channel_models
    FOR EACH ROW EXECUTE FUNCTION laiai_route_changed('access');
CREATE OR REPLACE TRIGGER gateway_route_children AFTER INSERT OR UPDATE OR DELETE ON channel_sub_targets
    FOR EACH ROW EXECUTE FUNCTION laiai_route_changed('access');
CREATE OR REPLACE TRIGGER gateway_route_rules AFTER INSERT OR DELETE OR UPDATE OF
    config_json,category,is_active,sort_order,rule_type ON forward_rules
    FOR EACH ROW EXECUTE FUNCTION laiai_route_changed('access');
CREATE OR REPLACE TRIGGER gateway_route_bindings AFTER INSERT OR DELETE OR UPDATE OF
    model,model_alias,is_active,forward_rule_ids,billing_rule_id,enable_log_content ON model_rule_bindings
    FOR EACH ROW EXECUTE FUNCTION laiai_route_changed('access');
CREATE OR REPLACE TRIGGER gateway_route_model_ratios AFTER INSERT OR DELETE OR UPDATE ON model_group_ratios
    FOR EACH ROW EXECUTE FUNCTION laiai_route_changed('config');
CREATE OR REPLACE TRIGGER gateway_route_prices AFTER INSERT OR DELETE OR UPDATE ON model_prices
    FOR EACH ROW EXECUTE FUNCTION laiai_route_changed('config');
CREATE OR REPLACE TRIGGER gateway_route_billing AFTER INSERT OR DELETE OR UPDATE ON billing_rules
    FOR EACH ROW EXECUTE FUNCTION laiai_route_changed('config');
