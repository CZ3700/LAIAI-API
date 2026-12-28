# 上游扩展内核

管理接口位于 `/api/admin/extensions`。没有受信任发布公钥时，已登记 Go 驱动和明确声明的兼容渠道仍可运行。未知协议会被拒绝。`GET /compatibility` 可分页查看平台渠道的迁移状态。

## 宿主与发行包

`infra/core.Dockerfile` 把当前架构的独立进程放在 `/app/adapter-worker`，权限为 0555。没有默认路径、信任摘要或发布公钥。启用前由构建方独立交付对应制品的校验记录，应用方核对架构和版本后再设置路径、摘要与授权。不要在应用启动时从待信任文件现场生成信任配置。

仅在明确加载 `infra/docker-compose.kernel.yml` 时转交内核选项。分角色时在基础文件和 `infra/docker-compose.roles.yml` 后依次加载 `infra/docker-compose.kernel.yml` 和 `infra/docker-compose.roles-kernel.yml`。后者只把同一组内核设置交给管理和工作进程。共享模式用相同策略，静态容量分片必须按进程单独分配节点号。`python3 -B scripts/relay-conformance/packaging/check.py` 只用合成值离线核对配置，不启动容器。

- `LAIAI_ADAPTER_PUBLIC_KEYS` 是只读 JSON 对象，键为签发者 ID，值为标准 Base64 编码的 Ed25519 公钥。私钥由签发方保管。
- `LAIAI_ADAPTER_GRANTS` 可为管理端的数字用户 ID 或 `root-token` 设置操作数组。可选操作为 `upload`、`trial`、`approve`、`activate`、`rollback`、`deactivate`。未配置时仅限超级管理员写入。无效配置会拒绝写入。
- 声明式映射使用 `driver=mapping`。`driver=js` 还需要独立 worker。在 `core` 下用 `go build -o <受控路径> ./cmd/adapter-worker` 构建。`LAIAI_ADAPTER_WORKER` 填写普通可执行文件的绝对路径，`LAIAI_ADAPTER_WORKER_SHA256` 填写该文件 SHA-256 的小写十六进制值。只允许受信任运维人员写入二进制和上级目录。
- 每个 JS 调用或流使用独立进程。宿主在收到系统隔离证明前不会发送脚本。缺少进程限制、内存监测或校验失败时拒绝启用。Darwin 需要 cgo 和系统沙箱，Linux 支持 amd64 与 arm64，依赖 seccomp TSYNC 和可读的进程内存统计。
- Linux 子进程在接收脚本前设置 1536 MiB 地址空间上限与 128 MiB 数据段上限。Go 运行时预留地址不等于已驻留内存。运行时软目标 48 MiB，宿主监测驻留量 96 MiB。若继承的资源上限更小，子进程不提升上限，宿主拒绝本次加载。单进程限制不代替容器总内存预算。参阅[打包与镜像验收](../../../scripts/relay-conformance/packaging/README.md)。
- 包使用 [relay.SignedAdapter](../relay/provider_registry.go) 格式。调用 `SigningBytes()` 生成待签名字节，将 Ed25519 签名写入 `signature`。签名覆盖紧凑 JSON 的字节序列，签名后不可改写清单字段顺序。`expires_at` 和审批的 `until` 均为 Unix 秒。
- 参考 [TestE01Registry](../relay/registry_test.go) 的清单、[TestE02AdapterBoundary 和 TestE03VersionPin](../server/extensions_test.go) 的 JS、合成签发及任务样例。支持 `chat.text` 与 `video.task`。路径、上游身份、授权头、网络访问和结果交付由宿主管理。JS 只接收限定字段，排队任务与下载使用受校验的引用。

## 单条文本结果

纯文本上游返回标准 Chat 结果时，可在签名发布包中选用内置输出格式。仅适用于 `driver=mapping`、`protocol=openai.chat`、`operation=chat.text`。输入沿用字段映射，必须有直接的 `messages` 映射。两种输出均不执行 JS。

| 完整的 output 声明 | transport | features.stream | 输入与返回 |
| --- | --- | --- | --- |
| `{"format":"chat.completion"}` | `json` | `false` | 只处理普通 JSON。 |
| `{"format":"chat.completion.chunk"}` | `sse` | `true` | 输入必须直接映射 `stream`。非流式请求仍返回普通 JSON，流式请求按单条文本事件逐帧核对。 |

完整回答要求 `choices` 只含索引 0 的助手文本。流式可先返回助手角色，再返回正文和 `stop`、`length` 或 `content_filter` 结束原因，最后发送 `[DONE]`。上游可在结束原因帧或其后的单独空选项帧报告用量，只能报告一次。可选的输入和输出数须为非负整数，显式合计要求两个分量齐全且相加一致。用量明细、工具、多个选项以及混合内容不在这个格式内。上游编号和模型只用于同一次流中的一致性校验。外发结果重建公开编号和模型。

发布前先在本地验证 `TestE02DeclarativeChatChoice`、`TestE02SignedChatChunks`、`TestE02ChunkContract`、`TestE02ChunkIsolation`。原 JSON 版本保持原能力，需要流时另行签名、试跑和激活。撤回时恢复上一个已批准版本。已输出的流不能切换为另一条回答。

## 发布、回退与排查

1. 将已签名包 POST 到管理接口根路径，保存返回的 `digest`。上传只验签和编译声明。`GET /:digest/history` 查看操作记录。
2. POST `/:digest/trial`，首次使用 `{}`，替换旧版时使用 `{"against":"<原摘要>"}`。试跑仅使用内置合成夹具。流式聊天包须同时通过普通及流式模式，任务标识和产物引用仅允许字段改名。对比会校验旧包的签发者和已审批记录，并读取历史试跑摘要，过期脚本不会重跑。确认后 POST `/:digest/approve` 并填写 `until`。试跑无外发。
3. GET `/binding`，指定 `org_id`、`channel_id`、`config_id`、`model` 和 `operation`，读取 `revision`。首次绑定为 0。POST `/:digest/activate` 时提供同一组织、渠道、配置和模型，另加 `expected_revision` 与 `rollout_bps`。操作由包决定，分桶范围为 1 到 10000。冲突返回 409，先读回并核对新版本。
4. POST `/:当前摘要/rollback`，使用最新修订号与相同绑定参数。回退只切换新调用。旧会话、任务与在途流继续按其已验证的摘要和身份处理。GET 管理根路径可读有效引用计数。授权过期或撤销会阻止新派发，禁止改用其他账号重放已接受的任务。
5. 若原签发者公钥已撤下或无可用旧版，POST `/:当前摘要/deactivate`，提供相同绑定参数和当前 `expected_revision`。停用仅清除新请求的默认版本，并记录原摘要和新修订号。已绑定请求仍须通过实时授权校验。重新发布需从有效的试跑及审批开始。

### 已进入扩展响应处理后的诊断

`logs.upstream_error_code` 把宿主变换超时、脚本失败、进程或隔离不可用、非法输出分别记为 `adapter_transform_timeout`、`adapter_transform_failed`、`adapter_worker_unavailable` 和 `adapter_output_invalid`。只按宿主识别的内部错误分类。文本相同的普通错误不会继承这些编码。连接断开、上游明确错误、网关整体时限仍按各自路径记录。编码、网络派发前失败及未进入扩展回包处理的请求不由此处归因。

固定时限超出的尝试在 `invocation_attempts` 沿用 `terminal=timeout` 与 `error_family=timeout`，根据提交状态另查 `delivery`。普通 502 和已提交后的通用流错误消息保持原样，客户端不能据此重放已产生输出的请求。用隔离 PostgreSQL 执行 `go test -tags=sonic -count=1 -run '^TestE02(ResponseCode|WorkerFailureDiagnostics)$' ./core/internal/relay ./core/internal/server`。

## 凭据管理

平台超级管理员使用 `/api/admin/channels/:id/credential-leases`，组织管理者使用 `/api/org/byok-channels/:id/credential-leases`。GET 返回状态和容量来源。POST 根路径登记已有密文，填写 `kind`、`project`、`account` 及相应的 `credential_id` 或 `config_id`。平台仅支持 API Key 和授权的 Vertex 服务账户，组织仅支持本组织渠道的 API Key。缺少用量证据时容量为未知。

POST 子路径 `/test` 执行本地校验。`/rotate`、`/rollback`、`/pause`、`/resume`、`/revoke` 和服务账户的 `/refresh` 使用当前 `version`，操作后读取状态。API Key 的 `overlap_seconds` 最长为 86400 秒，并受旧密钥到期时间限制。撤销会清除对应密文和令牌，无法用恢复操作撤销该决定。

旧预设若已把同一密文复制到其他渠道，登记会返回冲突。先分开密钥来源。选择子配置时，应登记其 `config_id`，保留同一渠道的原有镜像。托管后禁止复制到其他渠道，也不能作为素材代理或分组查询的通用密钥。分组查询可继续使用独立管理令牌。上游只报告剩余额度时，`reset_at=0` 表示重置时刻未知，网关仅短时使用该次观测。

删除托管渠道前先解绑其他渠道、进行中的任务、需要凭据下载的产物、扩展或素材引用。存在引用时返回 409。未被引用的独立预设保留密文并暂停，管理权记录仍会阻止原始密钥访问。

## 本地验证

每个实例按会话复用一个监控协程和计时器。宿主在写入前重新检查预算，监控超时或取消会中断阻塞读写。正常变换为 50 毫秒，单个流事件为 10 毫秒。两条受控并发流各 500 个有序事件是集成验证。`go test -tags=sonic -run '^$' -bench '^BenchmarkSessionFrameWatch$' -benchmem ./internal/adapterhost` 仅测宿主监控和合成握手，不能用于推断脚本执行时间或网关吞吐。遇到超时应同时核对宿主调度、管道和实际解码，保留被拒绝的轮次。

在 `core` 目录执行以下命令。测试会自行构建 worker，使用内存数据库和本机合成 HTTP 服务。`TestPG` 测试只应搭配私有测试实例运行，它们读取 `LAIAI_PG_TEST_DSN` 并创建独立 schema。没有该变量时 PostgreSQL 测试会跳过。

```sh
go test -tags=sonic -count=1 ./internal/adapterhost ./internal/forward
go test -tags=sonic -count=1 ./internal/ark ./internal/relay ./internal/server ./internal/task \
  -run '^Test(E0[1234]|Adapter|Extension|Credential|Managed|PGCredential|PGExtension)'
```
