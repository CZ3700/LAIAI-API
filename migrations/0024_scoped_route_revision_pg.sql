-- A nullable internal row number lets an existing request distinguish
-- another key's revocation from its own. Older events deliberately stay
-- unscoped. No credentials, key hashes or client data enter notifications.
ALTER TABLE route_revisions ADD COLUMN IF NOT EXISTS changed_api_key_id BIGINT;
COMMENT ON COLUMN route_revisions.changed_api_key_id IS '密钥变更涉及的内部行号，仅供主库核验，不随版本通知发布';

CREATE OR REPLACE FUNCTION laiai_route_changed() RETURNS trigger
LANGUAGE plpgsql AS $route$
DECLARE
    v BIGINT;
    a BIGINT;
    changed_key BIGINT;
    event_time TIMESTAMPTZ := clock_timestamp();
BEGIN
    IF TG_OP='UPDATE' AND NEW IS NOT DISTINCT FROM OLD THEN
        RETURN NULL;
    END IF;
    IF TG_TABLE_NAME='api_keys' AND TG_OP IN ('UPDATE','DELETE') THEN
        changed_key := OLD.id;
    END IF;
    UPDATE route_generation SET
        access_revision = CASE WHEN TG_ARGV[0]='access' THEN revision + 1 ELSE access_revision END,
        revision = revision + 1, changed_at=event_time
    WHERE singleton=1 RETURNING revision, access_revision INTO STRICT v, a;
    INSERT INTO route_revisions(revision, access_revision, kind, scope, changed_at, checksum, changed_api_key_id)
    VALUES (v, a, TG_OP, TG_TABLE_NAME, event_time,
        encode(sha256(convert_to(concat_ws('/',v,a,TG_OP,TG_TABLE_NAME),'UTF8')),'hex'), changed_key);
    RETURN NULL;
END;
$route$;

CREATE OR REPLACE TRIGGER gateway_route_policy AFTER UPDATE OF priority,weight,
    upstream_cost_ratio,strict_response,max_concurrent_tasks,thinking_to_content ON channels
    FOR EACH ROW EXECUTE FUNCTION laiai_route_changed('config');
CREATE OR REPLACE TRIGGER gateway_route_binding_inputs AFTER UPDATE OF display_name,mid,pre_deduction,
    site_discount,site_discount_enabled,global_discount,global_discount_enabled,
    discount_schedule,group_ratios_json ON model_rule_bindings
    FOR EACH ROW EXECUTE FUNCTION laiai_route_changed('config');
