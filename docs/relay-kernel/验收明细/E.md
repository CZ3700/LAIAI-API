# 扩展、观测与运维　32 条

[核对索引](README.md) · [历史固定清单结果](gate.json) · [分阶段交付记录](../交付记录.md)

以下为 `6b31a084` 的历史定位。每一项的验收范围以所列用例、版本与试验为准。后续变更需要重验。

## E01　建立可版本化的供应商清单

固定清单通过的用例为 `relay/TestE01Registry`。

- **E01.1　实现**　注册表按厂商、版本和操作声明，再按模型、入口及当前配置收窄。<br>
  [provider_registry.go](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/provider_registry.go) · [relay/extension_store.go](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/extension_store.go) · [TestE01FilterSignedFieldsBeforePriority](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/extension_contract_test.go#L64)
- **E01.2　实现**　整版校验可用动作与路径约束。由宿主路由，拒绝冲突和未定义能力。<br>
  [provider_registry.go](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/provider_registry.go) · [TestE01Registry](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/registry_test.go#L18) · [TestE02ChoiceContractRestrictions](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/extension_choice_test.go#L88)
- **E01.3　边界**　限制签名、版本和可调用操作。历史自建渠道与新增内置名称重合时先核对绑定。<br>
  [TestE01Registry](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/registry_test.go#L18) · [TestE05HostCatalog](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/host_matrix_catalog_test.go#L43)

## E02　常见厂商通过规则接入，复杂厂商通过受限插件接入

固定清单通过的用例为 `server/TestE02AdapterBoundary`。

- **E02.1　实现**　区分缺字段、零值和显式空值，映射与请求身份分开处理。<br>
  [forward/mapping.go](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/forward/mapping.go) · [forward/http_build.go](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/forward/http_build.go) · [TestE02AdapterBoundary](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/extensions_test.go#L254)
- **E02.2　实现**　单独进程执行受约束数据接口，宿主负责授权、派发和输出，默认不开启脚本。<br>
  [core/cmd/adapter-worker/main.go](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/cmd/adapter-worker/main.go) · [adapterhost/host.go](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/adapterhost/host.go) · [TestIsolatedWorker](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/adapterhost/host_test.go#L23)
- **E02.3　待证**　单事件 10 毫秒。6b31a084 八轮共 16,000 条签名流，25 条交付部分内容后超时。四核可用且背景分离的两轮 4,000 条完整，其他配置仍会超时。默认关闭。<br>
  [TestE02StreamTrial](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/adapterhost/stream_trial_test.go#L164) · [TestE02ChunkIsolation](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/extension_chunk_test.go#L97) · [TestE02TrialRequiresIncrementalDecode](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/extension_contract_test.go#L95) · [TestE02PairedStreamTrial](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/adapterhost/paired_trial_test.go#L13) · [scripts/relay-conformance/adapters/paired.py](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/scripts/relay-conformance/adapters/paired.py) · [TestE02MixedGateway](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/extension_pressure_test.go#L333) · [TestE02MixedFrameChecks](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/extension_pressure_test.go#L24) · [TestE02WorkerFailureDiagnostics](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/extension_failure_test.go#L26) · [TestE02ResponseCode](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/extension_diagnostic_test.go#L12) · [scripts/relay-conformance/adapters/cpu_pair.py](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/scripts/relay-conformance/adapters/cpu_pair.py) · [TestE02TimeoutCircuit](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/extension_pressure_test.go#L234)
- **E02.4　试验**　6b31a084 每次并发两条签名流及一条内置请求。普通请求 8,000/8,000。24,000 笔归属、派发和实扣及日志相符，冻结归零。cd24acf7 曾有 61 条状态缺失，保留失败。<br>
  [TestE02AdapterBoundary](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/extensions_test.go#L254) · [TestE02SignedChatChunks](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/extension_chunk_test.go#L13) · [TestE02MappedDelivery](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/extension_delivery_test.go#L17) · [TestIsolatedWorker](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/adapterhost/host_test.go#L23)

## E03　发布前试跑、按版本激活和退回

固定清单通过的用例为 `server/TestE03VersionPin`。

- **E03.1　边界**　内核提供试跑、差异、审批和版本记录。管理界面设计及交互暂缓。<br>
  [extension_versions.go](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/extension_versions.go) · [TestE03DirectoryAndRenewal](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/extension_contract_test.go#L131) · [TestE03TrialReleaseDifference](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/extension_contract_test.go#L107)
- **E03.2　实现**　按组织与版本选择。冷启动、撤回和已受理的引用分别验证，试跑不额外外发真实业务。<br>
  [extension_routing.go](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/extension_routing.go) · [TestE03ColdRolloutUsesOnlySelectedRelease](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/extension_contract_test.go#L167) · [TestE03MaterializedVersionPin](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/extension_delivery_test.go#L66)
- **E03.3　用例**　挂起调用与切换交错，核对版本和派发次数，原账号被替换后不能跟随。<br>
  [TestE03VersionPin](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/extensions_test.go#L179) · [TestE03SessionCannotFollowReplacedAccount](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/extension_contract_test.go#L30) · [TestE03TrialReleaseDifference](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/extension_contract_test.go#L107)

## E04　授权凭据生命周期和供给容量

固定清单通过的用例为 `relay/TestE04Rotation`。

- **E04.1　实现**　凭据值与账户范围、有效期、冷却和可用状态分离，后续动作核对初始授权。<br>
  [credential_lease.go](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/credential_lease.go) · [credential_refresh.go](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/credential_refresh.go) · [TestE04FollowupCredential](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/credential_followup_test.go#L11)
- **E04.2　用例**　验证重叠轮换、并发刷新、到期以及 401 和 429 的影响范围。<br>
  [TestE04Rotation](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/credential_lease_test.go#L22) · [TestE04SignedOverlapExpired](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/extension_media_contract_test.go#L107) · [TestE04DispatchObservations](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/dispatch_observation_test.go#L10) · [TestE04SignedTaskRotation](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/extension_media_contract_test.go#L90)
- **E04.3　边界**　后端状态与操作独立核验。管理按钮、刷新后的页面状态等 UI 验收暂缓。<br>
  [credential_leases.go](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/credential_leases.go) · [TestE04SignedTaskRevocation](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/extension_media_contract_test.go#L206) · [TestE04SignedPausedTaskFallback](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/extension_media_contract_test.go#L182)
- **E04.4　用例**　假时钟与多节点检查刷新去重、迟回、暂停及撤销。真实云账号尚未接入测试。<br>
  [TestE04Rotation](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/credential_lease_test.go#L22) · [TestE04SignedTaskDownloadBreaker](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/extension_media_contract_test.go#L117) · [TestE04SignedTaskRevocation](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/extension_media_contract_test.go#L206)

## E05　补齐剩余标准入口及迁移清单

固定清单通过的用例为 `server/TestE05Inventory`。

- **E05.1　实现**　核对模型目录、补全、审核和扩展入口。按操作、传输方法与授权范围登记。<br>
  [server/server.go](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/server.go) · [infra/Caddyfile](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/infra/Caddyfile) · [TestE05Inventory](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/relay_inventory_test.go#L62) · [TestE05CompletionStreamContract](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/host_matrix_contract_test.go#L241)
- **E05.2　边界**　保留值、未装载驱动及不适用动作分列。旧版文本协议另以显式渠道完成 9 项正例和 12 项拒绝或错误处理，默认结果未变。<br>
  [scripts/relay-conformance/inventory/README.md](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/scripts/relay-conformance/inventory/README.md) · [TestE05InventoryIntegrity](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/host_matrix_contract_test.go#L174) · [TestE05LedgerEvidence](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/relay_inventory_test.go#L264) · [TestE05LegacyTextChannels](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/legacy_text_test.go#L16) · [docs/relay-kernel/vendor-legacy-text.md](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/docs/relay-kernel/vendor-legacy-text.md)
- **E05.3　试验**　72d19f0c 的 150 条有效登记展开 191 个动作变体，Gin 和 Caddy 共 1,528 项，另查 18 条输入与 121 份模型声明。只代表已定义的合成样本。<br>
  [TestE05Inventory](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/relay_inventory_test.go#L62) · [TestE05JSONContracts](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/host_matrix_contract_test.go#L140) · [TestE05NativeContracts](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/host_matrix_contract_test.go#L208) · [TestE05MediaContracts](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/host_matrix_contract_test.go#L276)

## E06　把请求、尝试、任务和交付串联

固定清单通过的用例为 `server/TestE06AttemptTrace`。

- **E06.1　实现**　外部关联标识与内部请求号分离，每次派发可归到请求和版本。<br>
  [attempt_event.go](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/attempt_event.go) · [TestE06AttemptTrace](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/trace_contract_test.go#L79) · [TestE06RealtimeUpgradeID](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/dispatch_trace_test.go#L46)
- **E06.2　实现**　按尝试写明细。聊天和向量本地拒绝从实际派发区分。72d19f0c 的 517 条无派发记录均不带渠道，首次沿用旧检查失败，经 8676255c 逐笔复核。 6b31a084 另验本地 503、模拟上游实际返回的 503 和主渠道失败后备用被拒。<br>
  [invocation/attempt.go](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/invocation/attempt.go) · [TestE06PartitionBoundaries](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/trace_contract_test.go#L140) · [TestE06BoundedQueue](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/invocation/attempt_test.go#L9) · [TestE06TaskLink](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/trace_contract_test.go#L186) · [TestE06DispatchCapacityAttribution](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/admission_record_test.go#L66) · [TestE06DispatchRouteRetainsLastAdmittedFields](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/request_log_test.go#L12) · [scripts/relay-conformance/hotspot/verify.py](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/scripts/relay-conformance/hotspot/verify.py) · [TestE06CircuitDispatchRecord](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/admission_record_test.go#L156)
- **E06.3　用例**　相同外部头下两个请求独立。检查权限、分段读取、失败尝试与逻辑完成。<br>
  [TestE06AttemptTrace](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/trace_contract_test.go#L79) · [TestE06AttemptPages](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/log_attempts_test.go#L102) · [TestE06AttemptCompleteness](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/log_attempts_test.go#L141)

## E07　区分上游时延、网关开销和客户读慢

固定清单通过的用例为 `relay/TestE07Phases`。

- **E07.1　实现**　首字节、上游有效帧和实际交付分开，排除心跳及尚未可交付的工具内容。<br>
  [relay/metrics.go](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/metrics.go) · [TestE07RealStream](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/trace_contract_test.go#L214) · [TestE07HeldBedrockTool](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/terminal_metrics_test.go#L111)
- **E07.2　边界**　使用有限标签，区分派发和任务指标。采集接口与访客展示分开，UI 暂缓。<br>
  [relay/metrics.go](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/metrics.go) · [task/metrics.go](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/task/metrics.go) · [TestE07OperationLabels](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/dispatch_metrics_test.go#L46) · [TestE07PinnedDriverAndMediaLabels](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/dispatch_metrics_test.go#L59)
- **E07.3　用例**　核对首字节、心跳、文本和阻塞写出时序，检查序列数量与导出异常。<br>
  [TestE07Phases](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/metrics_test.go#L13) · [TestE07DispatchCounters](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/dispatch_metrics_test.go#L8) · [TestE07TerminalContent](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/terminal_metrics_test.go#L62)

## E08　让故障可以复盘，同时保留最少数据

固定清单通过的用例为 `server/TestE08CaptureOff`。

- **E08.1　实现**　正文采集与调试授权有明确范围和期限，记录、读取、撤销与清理一起验证。<br>
  [log_capture.go](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/log_capture.go) · [log_metadata.go](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/log_metadata.go) · [log_privacy.go](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/log_privacy.go) · [TestE08InFlightRevocation](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/log_diagnostic_contract_test.go#L28)
- **E08.2　边界**　按权限返回请求与尝试明细。时间线交互暂缓，复跑仅允许隔离合成数据。<br>
  [log_attempts.go](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/log_attempts.go) · [TestE08AttemptProjection](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/log_attempts_test.go#L36) · [TestE08LegacyPreviewGrantAndClear](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/log_diagnostic_contract_test.go#L251)
- **E08.3　用例**　合成标记核对禁采、历史清理与记录器断开，独立保留入口侧分母。<br>
  [TestE08CaptureOff](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/trace_contract_test.go#L21) · [TestE08IngressWithoutRecorder](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/ingress_metrics_test.go#L14) · [TestE08LegacyTaskClear](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/log_diagnostic_contract_test.go#L181) · [TestE08UntrustedMetadata](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/log_capture_contract_test.go#L19)

## E09　进程就绪、优雅排空及代理边界

固定清单通过的用例为 `server/TestE09Drain`。

- **E09.1　实现**　按角色判断就绪、停新请求、停认领和等待资源释放，存活与依赖可用性分离。<br>
  [server/drain.go](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/drain.go) · [core/cmd/core/drain.go](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/cmd/core/drain.go) · [TestE09RoleWithoutKeyring](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/drain_test.go#L231) · [TestE09NoResponsePollingAfterDrain](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/drain_test.go#L247)
- **E09.2　用例**　核对反代选路、长流、WS、上传下载与主动摘除。生产代理未操作。<br>
  [infra/Caddyfile](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/infra/Caddyfile) · [TestE09Proxy](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/drain_proxy_test.go#L143) · [TestE09Drain](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/drain_test.go#L29)
- **E09.3　试验**　隔离双实例排空，核对新派发、在途连接和未确认任务。仅对应本地配置。<br>
  [TestE09Drain](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/drain_test.go#L29) · [TestE09Proxy](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/drain_proxy_test.go#L143)

## E10　基于剖析结果优化热路径

固定清单通过的用例为 `relay/TestE10ByteParity`。

- **E10.1　试验**　按直通、转换、观测和插件分别采集基准，竞争检测下插件合同曾超时。<br>
  [scripts/relay-conformance/profile/README.md](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/scripts/relay-conformance/profile/README.md) · [scripts/relay-conformance/profile/run.py](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/scripts/relay-conformance/profile/run.py) · [TestE10ProfileContracts](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/hotpath_profile_test.go#L29)
- **E10.2　实现**　减少重复构造和计数开销，保留主库和授权检查，输入精度与存活期单独验证。<br>
  [raw_request.go](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/raw_request.go) · [token_count_exact.go](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/token_count_exact.go) · [vector_count.go](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/vector_count.go) · [TestE10DispatchPrimaryAuthority](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/dispatch_authority_test.go#L25)
- **E10.3　试验**　32 KiB 构造热点十轮分配字节下降 97.411%，分配次数下降 16.667%。端到端收益另看 R14。<br>
  [TestE10ByteParity](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/hotpath_test.go#L14) · [TestE10ExactTokenParity](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/token_count_exact_test.go#L56) · [scripts/relay-conformance/profile/e10.py](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/scripts/relay-conformance/profile/e10.py)
