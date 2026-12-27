-- The body of a background response lives only at the upstream. The gateway
-- persists a scoped locator, immutable billing inputs and fencing metadata.
CREATE TABLE IF NOT EXISTS relay_response_jobs (
    request_id    VARCHAR(64) PRIMARY KEY,
    org_id        BIGINT NOT NULL,
    api_key_id    BIGINT NOT NULL,
    model         TEXT NOT NULL,
    hold_id       BIGINT NOT NULL UNIQUE,
    reference     VARCHAR(64) UNIQUE,
    response_enc  TEXT NOT NULL DEFAULT '',
    route         TEXT NOT NULL,
    funds         TEXT NOT NULL,
    state         VARCHAR(24) NOT NULL,
    settled       BOOLEAN NOT NULL DEFAULT FALSE,
    cancel_sent   BOOLEAN NOT NULL DEFAULT FALSE,
    usage_json    TEXT NOT NULL DEFAULT '',
    status_code   INTEGER NOT NULL DEFAULT 0,
    revision      BIGINT NOT NULL,
    epoch         BIGINT NOT NULL,
    owner         VARCHAR(64) NOT NULL DEFAULT '',
    lease_until   BIGINT NOT NULL DEFAULT 0,
    next_poll     BIGINT NOT NULL,
    retries       INTEGER NOT NULL DEFAULT 0,
    submitted_at  BIGINT NOT NULL,
    expires_at    BIGINT NOT NULL,
    updated_unix  BIGINT NOT NULL,
    CHECK (state IN ('submitting','uncertain','queued','in_progress','cancelled','completed','incomplete','failed','rejected')),
    CHECK (revision > 0 AND epoch > 0 AND expires_at > submitted_at),
    CHECK (NOT settled OR state IN ('cancelled','completed','incomplete','failed','rejected'))
);
CREATE INDEX IF NOT EXISTS idx_response_poll ON relay_response_jobs(next_poll,lease_until)
    WHERE settled = FALSE AND state <> 'uncertain';
CREATE INDEX IF NOT EXISTS idx_response_expiry ON relay_response_jobs(expires_at)
    WHERE reference IS NOT NULL;
COMMENT ON TABLE relay_response_jobs IS '原生 Responses 后台任务。只保存加密定位符、路由摘要和结算快照，不含历史正文。';
COMMENT ON COLUMN relay_response_jobs.reference IS '组织、Key、协议及响应 ID 的摘要，租户内反查，过期清除';
COMMENT ON COLUMN relay_response_jobs.response_enc IS '恢复轮询用的信封加密响应 ID，过期清除';
COMMENT ON COLUMN relay_response_jobs.funds IS '冻结时定价、倍率、预留金额与配额窗口，禁止按恢复时费率重新计价';
COMMENT ON COLUMN relay_response_jobs.lease_until IS '数据库时间的 Unix 秒，提交和轮询都按 owner、epoch、revision 校验';
COMMENT ON COLUMN relay_response_jobs.cancel_sent IS '取消意图先于网络调用落盘，结果未知时只查原任务';
