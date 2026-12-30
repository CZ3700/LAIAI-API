-- Readers must understand both versions before any media.workflow org is enabled.
ALTER TABLE tasks ADD COLUMN IF NOT EXISTS workflow_version SMALLINT NOT NULL DEFAULT 1;
-- task_steps and the authoritative task row must fit the same receipt.
ALTER TABLE tasks ALTER COLUMN upstream_task_id TYPE varchar(512);
CREATE INDEX IF NOT EXISTS idx_task_owner_cursor ON tasks(org_id,api_key_id,id DESC);
CREATE INDEX IF NOT EXISTS idx_task_v1_poll ON tasks(updated_at,id) WHERE workflow_version=1 AND status IN ('queued','running');

-- No FK to tasks here. A claim is committed before a task, quota reservation or upload exists.
CREATE TABLE IF NOT EXISTS task_runs (
    task_id varchar(128) PRIMARY KEY,
    org_id bigint NOT NULL,
    api_key_id bigint NOT NULL,
    model varchar(255) NOT NULL,
    action varchar(64) NOT NULL,
    origin_provider varchar(64) NOT NULL DEFAULT '',
    cascade_bucket varchar(64) NOT NULL DEFAULT '',
    parent_id varchar(128) NOT NULL DEFAULT '',
    request_hash varchar(64) NOT NULL,
    idempotency_key varchar(64),
    retain_until timestamptz,
    phase varchar(32) NOT NULL CHECK (phase IN ('reserved','dispatching','confirming','bound','running','materializing','cancel_pending','terminal')),
    reason_code varchar(64) NOT NULL DEFAULT '',
    stage integer NOT NULL DEFAULT 1,
    attempt integer NOT NULL DEFAULT 0,
    revision bigint NOT NULL DEFAULT 1,
    bind_deadline timestamptz NOT NULL,
    deadline timestamptz NOT NULL,
    next_due timestamptz NOT NULL DEFAULT clock_timestamp(),
    lease_owner varchar(64) NOT NULL DEFAULT '',
    lease_epoch bigint NOT NULL DEFAULT 1,
    lease_until timestamptz,
    poll_count integer NOT NULL DEFAULT 0,
    unknown_status_hash varchar(64) NOT NULL DEFAULT '',
    unknown_status_count integer NOT NULL DEFAULT 0,
    admitted boolean NOT NULL DEFAULT FALSE,
    asset_reuse_disabled boolean NOT NULL DEFAULT FALSE,
    callback_enc text NOT NULL DEFAULT '',
    route_enc text NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    CHECK (bind_deadline <= deadline)
);
CREATE UNIQUE INDEX IF NOT EXISTS uk_task_request ON task_runs(org_id,api_key_id,action,idempotency_key) WHERE idempotency_key IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_task_due ON task_runs(next_due,task_id) WHERE phase <> 'terminal';
CREATE INDEX IF NOT EXISTS idx_task_cascade_slots ON task_runs(cascade_bucket) WHERE phase<>'terminal' AND cascade_bucket<>'';
CREATE INDEX IF NOT EXISTS idx_task_tenant_due ON task_runs(org_id,next_due,task_id) WHERE phase <> 'terminal';
CREATE INDEX IF NOT EXISTS idx_task_retain ON task_runs(retain_until) WHERE phase='terminal' AND idempotency_key IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_task_deadline ON task_runs(deadline) WHERE phase <> 'terminal';

CREATE TABLE IF NOT EXISTS task_steps (
    task_id varchar(128) NOT NULL REFERENCES task_runs(task_id),
    stage integer NOT NULL,
    attempt integer NOT NULL,
    dispatch_id varchar(64) NOT NULL UNIQUE,
    provider varchar(64) NOT NULL,
    account_scope varchar(64) NOT NULL,
    operation varchar(64) NOT NULL,
    channel_id bigint NOT NULL,
    channel_config_id bigint NOT NULL,
    credential_id bigint NOT NULL,
    route_version varchar(64) NOT NULL,
    intent_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    confirmation varchar(32) NOT NULL,
    upstream_id varchar(512) NOT NULL DEFAULT '',
    observed_id varchar(512) NOT NULL DEFAULT '',
    PRIMARY KEY (task_id, stage, attempt)
);
CREATE UNIQUE INDEX IF NOT EXISTS uk_task_remote ON task_steps(provider,account_scope,operation,upstream_id) WHERE upstream_id <> '';

-- A v1 callback, v2 receipt and replay worker must arbitrate in the same
-- namespace. Keep the first-stage owner when a cascade advances and the
-- verified receipt when a tasks backfill has to be retried.
CREATE TABLE IF NOT EXISTS task_remote_owners (
    provider varchar(64) NOT NULL,
    account_scope varchar(64) NOT NULL,
    operation varchar(64) NOT NULL,
    upstream_id varchar(512) NOT NULL,
    task_id varchar(128) NOT NULL,
    stage integer NOT NULL,
    attempt integer NOT NULL,
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    PRIMARY KEY (provider,account_scope,operation,upstream_id),
    UNIQUE(task_id,stage),
    CHECK (account_scope<>'' AND upstream_id<>'')
);
CREATE INDEX IF NOT EXISTS idx_task_historical_remote ON tasks(upstream_task_id)
    WHERE workflow_version=1 AND upstream_task_id<>'';
CREATE INDEX IF NOT EXISTS idx_task_historical_enhancer ON tasks(task_id)
    WHERE workflow_version=1 AND request_meta_json LIKE '%"s2_task_id"%';

-- Authoritative platform creation window shared across PG-backed gateway processes.
CREATE TABLE IF NOT EXISTS task_create_windows (
    bucket varchar(400) NOT NULL,
    minute bigint NOT NULL,
    used integer NOT NULL,
    PRIMARY KEY (bucket,minute)
);
CREATE INDEX IF NOT EXISTS idx_task_window_expiry ON task_create_windows(minute);

CREATE TABLE IF NOT EXISTS task_vendor_events (
    task_id varchar(128) NOT NULL REFERENCES task_runs(task_id),
    dispatch_id varchar(64) NOT NULL,
    event_hash varchar(64) NOT NULL,
    payload_hash varchar(64) NOT NULL,
    observed_hash varchar(64) NOT NULL,
    disposition varchar(32) NOT NULL,
    received_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    PRIMARY KEY(task_id,dispatch_id,event_hash)
);

CREATE TABLE IF NOT EXISTS task_events (
    event_id varchar(64) PRIMARY KEY,
    task_id varchar(128) NOT NULL REFERENCES task_runs(task_id),
    revision bigint NOT NULL,
    kind varchar(32) NOT NULL,
    status varchar(32) NOT NULL,
    version smallint NOT NULL DEFAULT 2,
    reason_code varchar(64) NOT NULL DEFAULT '',
    usage_source varchar(32) NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    UNIQUE (task_id,revision,kind)
);
CREATE UNIQUE INDEX IF NOT EXISTS uk_task_terminal ON task_events(task_id) WHERE kind='terminal';
CREATE INDEX IF NOT EXISTS idx_task_awaiting_bind ON task_runs(bind_deadline,task_id) WHERE phase IN ('reserved','dispatching','confirming','cancel_pending');

CREATE TABLE IF NOT EXISTS task_invocation_receipts (
    event_id varchar(64) PRIMARY KEY REFERENCES task_events(event_id),
    task_id varchar(128) NOT NULL UNIQUE REFERENCES task_runs(task_id),
    org_id bigint NOT NULL,
    recorded_at timestamptz NOT NULL DEFAULT clock_timestamp()
);
ALTER TABLE notify_outbox ADD COLUMN IF NOT EXISTS task_event_id varchar(64), ADD COLUMN IF NOT EXISTS task_target_id varchar(64);
CREATE UNIQUE INDEX IF NOT EXISTS uk_notify_task_target ON notify_outbox(task_event_id,task_target_id) WHERE task_event_id IS NOT NULL;

CREATE TABLE IF NOT EXISTS task_deliveries (
    event_id varchar(64) NOT NULL REFERENCES task_events(event_id),
    task_id varchar(128) NOT NULL REFERENCES task_runs(task_id),
    target_type varchar(32) NOT NULL,
    target_id varchar(64) NOT NULL,
    status varchar(32) NOT NULL,
    next_due timestamptz NOT NULL DEFAULT clock_timestamp(),
    attempt integer NOT NULL DEFAULT 0,
    lease_until timestamptz,
    lease_epoch bigint NOT NULL DEFAULT 0,
    result_class varchar(32) NOT NULL DEFAULT '',
    expires_at timestamptz NOT NULL DEFAULT clock_timestamp()+interval '24 hours',
    PRIMARY KEY(event_id,target_type,target_id)
);
CREATE INDEX IF NOT EXISTS idx_task_delivery_due ON task_deliveries(next_due,event_id) WHERE status IN ('pending','sending');
CREATE UNIQUE INDEX IF NOT EXISTS uk_task_delivery_serial ON task_deliveries(task_id,target_type,target_id) WHERE status='sending';
CREATE INDEX IF NOT EXISTS idx_task_delivery_task ON task_deliveries(task_id,target_type,status);

-- Stable action-local ordering. Only the envelope keyring can resolve a private reference.
CREATE TABLE IF NOT EXISTS task_artifacts (
    task_id varchar(128) NOT NULL REFERENCES task_runs(task_id),
    stage integer NOT NULL,
    kind varchar(32) NOT NULL,
    ordinal integer NOT NULL CHECK (ordinal>0),
    primary_ordinal integer NOT NULL DEFAULT 0 CHECK(primary_ordinal>=0 AND primary_ordinal<ordinal),
    org_id bigint NOT NULL,
    parent_id varchar(128) NOT NULL DEFAULT '',
    visibility varchar(16) NOT NULL CHECK (visibility IN ('internal','customer')),
    reference_enc text NOT NULL,
    state varchar(32) NOT NULL,
    byte_size bigint NOT NULL DEFAULT 0,
    media_type varchar(96) NOT NULL DEFAULT '',
    resolution varchar(64) NOT NULL DEFAULT '',
    duration_ms bigint NOT NULL DEFAULT 0,
    duration_source varchar(24) NOT NULL DEFAULT 'unknown',
    expires_at timestamptz,
    PRIMARY KEY(task_id,stage,kind,ordinal),
    UNIQUE(task_id,stage,ordinal)
);
