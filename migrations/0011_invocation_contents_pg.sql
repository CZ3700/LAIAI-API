CREATE TABLE IF NOT EXISTS invocation_contents (
    invocation_id        BIGINT PRIMARY KEY,
    request_id           VARCHAR(64) NOT NULL DEFAULT '',
    request_content      TEXT NOT NULL DEFAULT '',
    response_content     TEXT NOT NULL DEFAULT '',
    upstream_req_content TEXT NOT NULL DEFAULT '',
    billing_detail       TEXT NOT NULL DEFAULT '',
    created_at           TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_invocation_contents_created_at
    ON invocation_contents (created_at);
