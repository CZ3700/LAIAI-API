-- Redis eviction must not let a later synchronous response claim a live
-- background ID (or the reverse). This key only arbitrates ownership.
CREATE TABLE IF NOT EXISTS relay_response_references (
    org_id BIGINT NOT NULL,
    api_key_id BIGINT NOT NULL,
    reference VARCHAR(64) NOT NULL,
    registration VARCHAR(64) NOT NULL,
    background BOOLEAN NOT NULL,
    expires_at BIGINT NOT NULL,
    PRIMARY KEY (org_id, api_key_id, reference)
);
CREATE INDEX IF NOT EXISTS idx_response_reference_expiry ON relay_response_references(expires_at);
INSERT INTO relay_response_references(org_id, api_key_id, reference, registration, background, expires_at)
    SELECT org_id, api_key_id, reference, request_id, TRUE, expires_at
      FROM relay_response_jobs WHERE reference IS NOT NULL
    ON CONFLICT (org_id, api_key_id, reference) DO NOTHING;
COMMENT ON TABLE relay_response_references IS '同步与后台共用的响应标识排他登记，不保存正文或上游标识';
COMMENT ON COLUMN relay_response_references.registration IS '原创建请求号，Redis 缓存命中时也必须一致';
COMMENT ON COLUMN relay_response_references.expires_at IS '原登记的过期时间，续接和状态变更均不能延长';
