-- Optional dispatch observations only. No backfill or update to job ownership.
ALTER TABLE task_steps
    ADD COLUMN IF NOT EXISTS trace_route_revision bigint CHECK (trace_route_revision > 0),
    ADD COLUMN IF NOT EXISTS trace_adapter_version varchar(96),
    ADD COLUMN IF NOT EXISTS trace_dispatch_us bigint CHECK (trace_dispatch_us > 0),
    ADD COLUMN IF NOT EXISTS trace_first_byte_us bigint CHECK (trace_first_byte_us > 0),
    ADD COLUMN IF NOT EXISTS trace_released_us bigint CHECK (trace_released_us > 0),
    ADD COLUMN IF NOT EXISTS trace_status_code integer CHECK (trace_status_code BETWEEN 100 AND 599);

COMMENT ON COLUMN task_steps.trace_route_revision IS '派发路由快照版本，增强步骤使用受理时固定的版本';
COMMENT ON COLUMN task_steps.trace_adapter_version IS '本次派发的宿主适配版本或已签名的扩展发布版本';
COMMENT ON COLUMN task_steps.trace_dispatch_us IS '本机本步骤开始至请求派发的单调时钟微秒偏移';
COMMENT ON COLUMN task_steps.trace_first_byte_us IS '本机本步骤开始至上游 HTTP 首字节的微秒偏移';
COMMENT ON COLUMN task_steps.trace_released_us IS '本机本步骤开始至上游提交响应体关闭的微秒偏移';
COMMENT ON COLUMN task_steps.trace_status_code IS '上游提交响应的 HTTP 状态码，不表示任务终态';
