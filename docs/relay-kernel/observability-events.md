# E06–E08 中转事件与查询

## 请求和派发如何计数

`GET /internal/relay/metrics` 沿用管理员权限。关闭内部导出后，公共健康页仍不返回这些指标。

| 字段 | 统计口径 |
| --- | --- |
| `ingress.requests` | 进入新调用处理链的 HTTP 请求数，包含鉴权、准入和请求格式失败。每次 WS 握手计一次。目录读取、轮询、下载、取消和素材管理不增加该数。 |
| `ingress.client_errors`、`ingress.server_errors` | 同一入口的 HTTP 4xx、5xx。按同一时间窗口取计数增量，再分别除以请求增量。分母为零时不计算比例。 |
| `series[].count` | 实际派发次数。向量的每一批和实时会话的每一轮各占一条。 |
| `series[].retries` | 同一重试预算中已经发生过派发，本次再次派发。按实际重发计数，单有重试依据不增加该数。 |
| `log_drops`、`attempt_drops` | 分别统计丢失的聚合行和尝试行。未配置记录器、关闭后投递、队列满、写入失败均可见。主动暂停明细不算队列丢失。 |

入口分母与调用日志独立。未鉴权的请求不生成租户日志。已经返回 HTTP 200 的流仍可能截断，因此排查流式交付时另看 `terminal`、`delivery`、`error_family` 与 `no_content`。指标属于本进程，重启后计数从零开始。

## 关联与时序

- HTTP 响应和 Realtime WS 的 101 响应都返回宿主生成的 `X-Request-Id`。使用该值关联聚合记录和物理尝试。不要把调用者传入的标识当成主键。
- `adapter_version` 来自在途请求实际固定的实现。内置驱动为 `native-v1`，映射和受限 JS 驱动分别用 `mapping-`、`plugin-` 加已验证的发布版本。驱动类型进入指标，版本号仅保留在明细。
- `first_content_us`、`last_content_us` 和 `first_write_us` 从本次请求的本机单调时钟起算。零表示尚无观测。心跳、元数据和预热确认不触发首内容时间。含输出的末帧保留到达时刻。需要等流结束才能交付的工具或快照，在校验通过后再确认内容并记录写出时间。非法尾帧不会让未交付的暂存内容显示为成功。
- Responses 重复确认已有增量时不重复计帧。Gemini 的 `generate_content` 和 `interactions` 分开统计。独立客户端的时钟只用于测量客户端自身耗时。

## 查询长链与核查权限

`GET /api/v1/logs/:id/attempts` 使用聚合日志行号。普通入口按当前组织查询热表，未找到再查归档。其他组织的行返回 404。每项只给出序号、终态、交付结果、短原因和能否重试。只有整条记录完整、没有交付或可能生效的操作，并且最后一次明确未发送或被限流拒绝时，才可能返回 `retryable=true`。

`GET /api/admin/logs/:id/attempts` 仅供平台管理员使用，读取目标聚合行后按其组织查询明细，沿用管理审计。客服角色无此权限。管理员访问普通入口时仍受该入口的组织范围和摘要字段限制。

两个入口每页最多 128 条，按 `attempt`、`event_seq` 升序。若 `has_more=true`，将 `next_cursor` 原样作为下一次的 `cursor` 查询参数。每一页的计数与记录在同一只读快照中读取。

- `recorded` 是整条链可见的事件数。`expected` 按聚合尝试数和每次尝试已观察到的最大事件序号推算。跨页不会减少这两个数字。
- `complete` 表示尝试和事件序号连续，且各尝试有已知结论。失败也可能拥有完整证据。尚在处理、等待用量、结果未知、暂停记录或事件缺失时保留未完成状态。缺失的尾部如果没有后继序号，需要结合聚合状态及丢弃计数判断。
- 接入刚结束时，异步写入和只读副本可能仍在追赶。重新从首页读取可以看到之后到达的事件。归档日志保留时间可能长于尝试明细的滚动窗口。

## 本地复核

使用已隔离的测试 PostgreSQL 和本地合成上游。从仓库根执行以下命令并检查没有跳过、失败或竞态报告。

```sh
go test -race -tags=sonic -count=1 -v -run '^Test(E0[678]|Recorder)' ./core/internal/invocation ./core/internal/relay ./core/internal/server
make vet
```

重点用例覆盖 `TestE08IngressWithoutRecorder`、`TestE06AggregateLoss`、`TestE07DispatchCounters`、`TestE07TerminalContent`、`TestE06RealtimeUpgradeID`、`TestE06AttemptPages` 和 `TestE08AttemptProjection`。回退可暂停尝试明细或仅导出计数。聚合记录、任务状态、计费和实际重试策略独立保留。

### 本地限流与上游拒绝

同为 HTTP 429，请结合实际尝试数与归属。认证后在准入阶段直接拒绝、尚无上游尝试的请求沿用 `no_channel`，原因为 `local capacity or rate limit`。有实际上游 429 的请求保留上游错误和尝试归属。两者的客户端状态码、限额和结算流程不变。旧记录没有回写，历史统计需结合 `attempts`、错误码和上游观测辨别。回归 `TestE06LocalAndUpstreamRejections` 覆盖聊天、向量和真实 HTTP 模拟上游。

在选中渠道、构造转发请求之后，调度容量或派发窗口仍可能拒绝请求。`TestE06DispatchCapacityAttribution` 分别在聊天和向量入口验证两个渠道都满，以及主渠道实际返回 503、备用渠道没有容量。前者不能保留候选渠道或虚构上游正文。后者仍记已尝试的主渠道，说明 `local capacity or rate limit after upstream attempt`，最终 HTTP 429 不是主渠道的实收状态。若仅继承了上次上游 429 而没有新的本地拒绝，应保留原上游错误。逐次状态以尝试明细为准。历史数据需按版本区分，不能凭一项聚合标签推断供应商故障。
