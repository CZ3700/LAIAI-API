-- No secrets or customer data in the release catalog. Packages are immutable.
CREATE TABLE IF NOT EXISTS adapter_versions (
    digest VARCHAR(64) PRIMARY KEY,
    provider VARCHAR(48) NOT NULL,
    version VARCHAR(32) NOT NULL,
    operation VARCHAR(32) NOT NULL,
    driver VARCHAR(16) NOT NULL,
    signing_key VARCHAR(64) NOT NULL,
    expires_at BIGINT NOT NULL,
    host_min INTEGER NOT NULL,
    host_max INTEGER NOT NULL,
    package_json TEXT NOT NULL,
    submit_path VARCHAR(512) NOT NULL,
    uploaded_by VARCHAR(96) NOT NULL,
    uploaded_at BIGINT NOT NULL,
    trial_json TEXT NOT NULL DEFAULT '',
    trial_by VARCHAR(96) NOT NULL DEFAULT '',
    trial_at BIGINT NOT NULL DEFAULT 0,
    approved_until BIGINT NOT NULL DEFAULT 0,
    approved_by VARCHAR(96) NOT NULL DEFAULT '',
    approved_at BIGINT NOT NULL DEFAULT 0,
    UNIQUE (provider, version, operation),
    UNIQUE (provider, version, submit_path)
);

CREATE TABLE IF NOT EXISTS adapter_bindings (
    org_id BIGINT NOT NULL CHECK (org_id > 0),
    channel_id BIGINT NOT NULL CHECK (channel_id > 0),
    config_id BIGINT NOT NULL,
    model VARCHAR(255) NOT NULL,
    operation VARCHAR(32) NOT NULL,
    digest VARCHAR(64) NOT NULL,
    previous_digest VARCHAR(64) NOT NULL,
    rollout_bps INTEGER NOT NULL CHECK (rollout_bps BETWEEN 1 AND 10000),
    revision BIGINT NOT NULL,
    changed_by VARCHAR(96) NOT NULL,
    changed_at BIGINT NOT NULL,
    PRIMARY KEY (org_id, channel_id, config_id, model, operation)
);

CREATE TABLE IF NOT EXISTS adapter_references (
    org_id BIGINT NOT NULL,
    api_key_id BIGINT NOT NULL,
    ref_hash VARCHAR(64) NOT NULL,
    ref_kind VARCHAR(16) NOT NULL,
    digest VARCHAR(64) NOT NULL REFERENCES adapter_versions(digest),
    channel_id BIGINT NOT NULL,
    config_id BIGINT NOT NULL,
    model VARCHAR(255) NOT NULL,
    scope_hash VARCHAR(64) NOT NULL,
    credential_id BIGINT NOT NULL,
    expires_at BIGINT NOT NULL,
    PRIMARY KEY (org_id, api_key_id, ref_kind, ref_hash)
);
CREATE INDEX IF NOT EXISTS idx_adapter_references_digest ON adapter_references (digest, expires_at);

CREATE TABLE IF NOT EXISTS adapter_events (
    id VARCHAR(64) PRIMARY KEY,
    org_id BIGINT NOT NULL DEFAULT 0,
    channel_id BIGINT NOT NULL DEFAULT 0,
    config_id BIGINT NOT NULL DEFAULT 0,
    model VARCHAR(255) NOT NULL DEFAULT '',
    digest VARCHAR(64) NOT NULL,
    previous_digest VARCHAR(64) NOT NULL DEFAULT '',
    revision BIGINT NOT NULL DEFAULT 0,
    action VARCHAR(24) NOT NULL,
    actor VARCHAR(96) NOT NULL,
    occurred_at BIGINT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_adapter_events_digest ON adapter_events (digest, occurred_at);

-- Only authenticated keyring envelopes are written to *_enc. Scope, grants,
-- refresh fencing and the externally reported capacity are non-secret metadata.
CREATE TABLE IF NOT EXISTS credential_leases (
    -- channel_id remains the historical scope. A managed preset can survive
    -- its parent only while explicitly detached and unable to dispatch.
    channel_id BIGINT NOT NULL,
    live_channel_id BIGINT REFERENCES channels(id) ON DELETE RESTRICT,
    config_id BIGINT NOT NULL,
    credential_id BIGINT NOT NULL,
    owner_org_id BIGINT NOT NULL,
    provider VARCHAR(48) NOT NULL,
    project VARCHAR(128) NOT NULL,
    account_ref VARCHAR(64) NOT NULL,
    scope_hash VARCHAR(64) NOT NULL,
    kind VARCHAR(32) NOT NULL,
    state VARCHAR(16) NOT NULL,
    version BIGINT NOT NULL,
    issued_at BIGINT NOT NULL,
    expires_at BIGINT NOT NULL,
    refresh_at BIGINT NOT NULL DEFAULT 0,
    last_success BIGINT NOT NULL DEFAULT 0,
    credential_enc TEXT NOT NULL,
    token_enc TEXT NOT NULL DEFAULT '',
    previous_enc TEXT NOT NULL DEFAULT '',
    previous_until BIGINT NOT NULL DEFAULT 0,
    previous_expires_at BIGINT NOT NULL DEFAULT 0,
    lease_owner VARCHAR(64) NOT NULL DEFAULT '',
    lease_until BIGINT NOT NULL DEFAULT 0,
    cooldown_until BIGINT NOT NULL DEFAULT 0,
    reset_at BIGINT NOT NULL DEFAULT 0,
    quota_remaining BIGINT,
    usage_source VARCHAR(32) NOT NULL DEFAULT 'unknown',
    CHECK ((live_channel_id IS NOT NULL AND live_channel_id = channel_id)
        OR (live_channel_id IS NULL AND config_id > 0 AND owner_org_id = 0 AND state IN ('paused', 'revoked'))),
    PRIMARY KEY (channel_id, config_id, credential_id)
);
CREATE INDEX IF NOT EXISTS idx_credential_leases_live ON credential_leases(live_channel_id);
CREATE UNIQUE INDEX IF NOT EXISTS idx_credential_leases_config ON credential_leases (config_id) WHERE config_id > 0;
CREATE INDEX IF NOT EXISTS idx_credential_leases_account ON credential_leases
    (owner_org_id, provider, project, account_ref);

CREATE TABLE IF NOT EXISTS credential_cooldowns (
    owner_org_id BIGINT NOT NULL,
    provider VARCHAR(48) NOT NULL,
    project VARCHAR(128) NOT NULL,
    account_ref VARCHAR(64) NOT NULL,
    model VARCHAR(255) NOT NULL,
    reset_at BIGINT NOT NULL,
    PRIMARY KEY (owner_org_id, provider, project, account_ref, model)
);

-- PostgreSQL route outbox
-- A change of adapter is a change of route authority, including rollback
-- and deactivation. The outbox is written in the same commit as the binding.
CREATE OR REPLACE TRIGGER gateway_route_extensions AFTER INSERT OR UPDATE OR DELETE ON adapter_bindings
    FOR EACH ROW EXECUTE FUNCTION laiai_route_changed('access');
