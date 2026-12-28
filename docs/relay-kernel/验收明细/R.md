# 路由与可靠性　61 条

[核对索引](README.md) · [历史固定清单结果](gate.json) · [分阶段交付记录](../交付记录.md)

以下为 `6b31a084` 的历史定位。每一项的验收范围以所列用例、版本与试验为准。后续变更需要重验。

## R01　路由版本和只读配置

固定清单通过的用例为 `server/TestR01ConfigReadOnly`、`server/TestR01SnapshotSwap`。

- **R01.1　用例**　核对多次读取、重启、备注更新不改写预设、停用关系和子级限额。<br>
  [TestR01ConfigReadOnly](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/route_revision_test.go#L26) · [TestR01AdminPresetPreservesChild](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/route_admin_test.go#L500) · [TestR01AdminIncrementalEditsIgnoreStaleCSV](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/route_admin_test.go#L459)
- **R01.2　实现**　离线修复与运行时读取分离。检查字段省略、显式清空、更新及规则引用保护。<br>
  [route_patch.go](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/route_patch.go) · [TestR01RelationPatch](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/route_revision_test.go#L282) · [TestR01RoutingMaintenance](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/route_revision_test.go#L113) · [TestR01RuleReferences](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/route_revision_test.go#L341)
- **R01.3　实现**　配置提交关联版本，校验完整快照后交换。后续迁移区分变更作用域。<br>
  [route_revision.go](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/route_revision.go) · [route_sync.go](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/route_sync.go) · [migrations/0016_route_revisions_pg.sql](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/migrations/0016_route_revisions_pg.sql) · [migrations/0024_scoped_route_revision_pg.sql](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/migrations/0024_scoped_route_revision_pg.sql)
- **R01.4　用例**　一千条并发请求检查跨版混读，旧快照与错误配置、回滚分别验证。<br>
  [TestR01SnapshotSwap](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/route_revision_test.go#L394) · [TestR01AdminRollback](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/route_admin_test.go#L304) · [TestR01RoutingCheckInvalidTargets](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/routing_check_test.go#L100)

## R02　统一对外模型名、上游模型名与路径

固定清单通过的用例为 `forward/TestR02AliasPathParity`、`relay/TestR02StableMapping`。

- **R02.1　用例**　同一公开名、绑定名与渠道名输入，核对路径及最终模型。<br>
  [TestR02AliasPathParity](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/forward/route_alias_test.go#L10) · [TestR02StableMapping](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/route_alias_test.go#L11)
- **R02.2　实现**　固化匹配次序，按子级生效后的规则报告冲突。<br>
  [relay/route_alias.go](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/route_alias.go) · [mapping_report.go](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/mapping_report.go) · [TestR02ConflictReportHydratedTarget](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/route_alias_test.go#L52) · [TestR02EffectiveLegacyConflicts](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/route_alias_test.go#L43)
- **R02.3　实现**　按公开名和入口选规则，展开使用最终模型。正文与路径共用选择结果。<br>
  [forward/route_alias.go](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/forward/route_alias.go) · [rules_integration.go](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/rules_integration.go) · [TestR02EndpointParity](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/route_alias_test.go#L13)
- **R02.4　用例**　检查入口别名与重试，第二目标不复用首轮改写。<br>
  [TestR02AliasPathParity](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/forward/route_alias_test.go#L10) · [TestR02EndpointParity](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/route_alias_test.go#L13) · [TestP02AttemptIsolation](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/protocol_ingress_test.go#L64) · [TestR04SiblingCredentials](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/route_cursor_test.go#L94)

## R03　让目录、授权与实际目标一致

固定清单通过的用例为 `server/TestR03AccessMatrix`、`relay/TestR03TargetIdentity`。

- **R03.1　用例**　覆盖组织、私有和空组、停用关系、子目标有效身份。<br>
  [TestR03AccessMatrix](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/routing_groups_protocol_e2e_test.go#L1053) · [TestR03TargetIdentity](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/credentials_test.go#L89) · [TestR03ChildScopes](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/route_cursor_test.go#L50) · [TestRoutingGroupsSameModelMultiProtocolAndStrictIsolation](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/routing_groups_protocol_e2e_test.go#L134)
- **R03.2　实现**　已存在规范关系但全禁用时不借旧表重新放行。目录与实际可选目标对齐。<br>
  [operation_routes.go](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/operation_routes.go) · [TestR03CapabilitiesUseCurrentCatalog](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/route_mode_test.go#L72) · [VisibleModelsForKey](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/routing_index.go#L907) · [listPricedModels](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/public_pricing.go#L180)
- **R03.3　实现**　按最终目标决定有效身份。检查更换供应商及显式继承后的派发。<br>
  [target_identity.go](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/target_identity.go) · [hydrateSubTarget](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/routing_index.go#L594) · [TestR03ExplicitInheritance](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/credentials_test.go#L114) · [TestR03LiveInheritanceProvider](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/target_identity_test.go#L596)
- **R03.4　用例**　失效目标不外发，其他符合条件的目标仍可工作，任务与同步调用各有覆盖。<br>
  [TestR03CredentialAvailabilityMixed](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/target_identity_test.go#L506) · [TestR03CredentialAvailabilityForTasks](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/target_identity_test.go#L478) · [TestR03FilterBeforeFunding](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/route_mode_test.go#L14)

## R04　保留层级次序，消除重复候选

固定清单通过的用例为 `relay/TestR04TierCursor`。

- **R04.1　用例**　检查 A 失败后同层兄弟与下一层的先后，去重针对真实目标。<br>
  [TestR04TierCursor](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/route_cursor_test.go#L10) · [TestR04SiblingCredentials](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/route_cursor_test.go#L94)
- **R04.2　实现**　按请求持有候选，先分层，再选同层渠道和子目标，区分共用目标与独立账号。<br>
  [route_cursor.go](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/route_cursor.go) · [TestR04EffectiveTarget](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/target_identity_test.go#L209) · [TestR04EffectiveTargetDistinctAccounts](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/target_identity_test.go#L438)
- **R04.3　实现**　故障排除与额度受限按范围处理，扫描与发送分开计数，保留旧入口。<br>
  [route_cursor.go](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/route_cursor.go) · [TestR04DispatchCredentialSubset](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/credential_followup_test.go#L58) · [relay/PickRoutedChannel](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/routing_index.go#L858) · [forwardWithFailover](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/failover.go#L50)
- **R04.4　用例**　一万组排列检查层次和有限终止，另测跨组织排除。<br>
  [TestR04TierCursor](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/route_cursor_test.go#L10) · [TestR03AccessMatrix](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/routing_groups_protocol_e2e_test.go#L1053)

## R05　从有效终态判断成功，单独记录交付

固定清单通过的用例为 `relay/TestR05TerminalMatrix`、`relay/TestR05CommitBoundary`。

- **R05.1　用例**　协议终态和提交边界分开核对，覆盖直接和转换写出以及两种 HTTP 版本。<br>
  [TestR05TerminalMatrix](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/attempt_result_test.go#L18) · [TestR05CommitBoundary](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/attempt_result_test.go#L130) · [TestR05TransportParity](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/attempt_result_test.go#L72) · [TestR05TranslatedTerminals](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/attempt_result_test.go#L207)
- **R05.2　实现**　完整分帧后按业务语义判断进度与终态，工具、响应和操作身份参与判定。<br>
  [attempt_result.go](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/attempt_result.go) · [protocol_event.go](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/protocol_event.go) · [translated_events.go](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/translated_events.go) · [TestR05OperationAndToolIdentity](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/stream_invariants_test.go#L13)
- **R05.3　用例**　区分写前失败、最后一次写入、刷新阻塞与客户端已收全后取消。已提交禁止切换。<br>
  [TestR05CommitBoundary](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/attempt_result_test.go#L130) · [TestR05FinalFlushSettlement](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/json_flush_settlement_test.go#L31) · [TestR05FinalJSONCancelBoundary](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/complete_json_test.go#L133) · [TestR05ReadJSONBeforeFlushReturns](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/complete_json_close_test.go#L38)
- **R05.4　用例**　验证大小、错误对象、缺少有效终态和用量缺失，避免把元数据当完成。<br>
  [TestR05LargeDocumentBoundary](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/complete_json_close_test.go#L116) · [TestR05ChatJSONDeliveryBoundary](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/complete_json_test.go#L169) · [TestR05MetadataOnlyUnfinished](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/stream_invariants_test.go#L52) · [TestP12TerminalMatrix](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/protocol_terminal_test.go#L38)
- **R05.5　试验**　真实 HTTP 客户端先读到首段，截断后检查无备用派发和无伪造成功。计费与交付分别记。<br>
  [TestR05WriteFailure](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/attempt_result_test.go#L121) · [TestR05FramingOnlySettlement](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/stream_settlement_test.go#L17) · [TestG4StreamJourney](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/g4_stream_journey_test.go#L29)

## R06　统一提交边界、可重放判定和重试预算

固定清单通过的用例为 `relay/TestR06ReplaySafety`、`relay/TestR06GlobalBudget`、`relay/TestR06DelayedError`。

- **R06.1　用例**　多个模型和渠道共享派发上限，测试迟回错误与整数码。<br>
  [TestR06ReplaySafety](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/retry_policy_test.go#L18) · [TestR06GlobalBudget](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/retry_policy_test.go#L59) · [TestR06DelayedError](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/retry_policy_test.go#L110)
- **R06.2　实现**　在实际派发边界检查全局次数、剩余时间、身份与能否安全重放。<br>
  [retry_policy.go](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/retry_policy.go) · [credential_dispatch.go](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/credential_dispatch.go) · [TestR06ChainDispatches](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/retry_budget_test.go#L15) · [TestR06ReplaySafety](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/retry_policy_test.go#L18)
- **R06.3　用例**　限时限长读取错误，保留数字尾零，区分请求拒绝与诊断文本。<br>
  [TestR06DelayedError](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/retry_policy_test.go#L110) · [TestR06NonChatRequests](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/retry_budget_test.go#L108) · [TestR06TypedRejectionOutranksDiagnosticCode](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/retry_policy_test.go#L246)
- **R06.4　用例**　核对 429 所属容量池、共享重试预算、等待和禁止重放的拒绝。<br>
  [TestR06IndependentPool](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/retry_budget_test.go#L85) · [TestR06ReceivingPool](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/retry_policy_test.go#L187) · [TestR06AccountRejection](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/retry_policy_test.go#L165) · [TestR06SignedTaskThrottle](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/extension_media_contract_test.go#L151)
- **R06.5　试验**　首帧后中断与任务受理后丢回执分别测试。后者保留未知并对账，防止二次创建。<br>
  [TestR06ReplaySafety](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/retry_policy_test.go#L18) · [TestG4StreamJourney](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/g4_stream_journey_test.go#L29) · [TestG4CascadeJourney](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/media_g4_cascade_test.go#L17)

## R07　首有效帧、取消传播和慢客户端隔离

固定清单通过的用例为 `relay/TestR07HeaderThenStall`、`relay/TestR07SlowConsumerIsolation`。

- **R07.1　用例**　响应头、心跳和空工具片段均不能无限延长首个有效事件的等待。<br>
  [TestR07HeaderThenStall](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/stream_watch_test.go#L20) · [TestR07HeadersDoNotEndFirstProgressBudget](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/stream_watch_test.go#L200) · [TestR07ProgressRequiresMeaningfulToolBytes](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/stream_invariants_test.go#L96)
- **R07.2　实现**　独立处理首个有效进度、空闲和下游写超时，检查压缩头与实际连接。<br>
  [stream_watch.go](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/stream_watch.go) · [TestR07LazyCompressedHeaders](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/stream_watch_test.go#L233) · [TestR07WireTimeoutOnRealTCP](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/stream_watch_test.go#L116)
- **R07.3　实现**　有界申请和归还缓冲，单写者控制输出，大帧与慢读不能耗尽其他连接。<br>
  [frame_admission.go](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/frame_admission.go) · [stream_watch.go](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/stream_watch.go) · [TestR07LargeFramePressure](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/frame_admission_test.go#L12)
- **R07.4　用例**　百轮阻塞写与 99 个正常写同测，另用真实 TCP 检查截止时间。断开后仅允许有限用量收尾。<br>
  [TestR07SlowConsumerIsolation](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/stream_watch_test.go#L81) · [TestR07TailRequiresValidatedUsage](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/stream_invariants_test.go#L76) · [TestR07WireTimeoutOnRealTCP](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/stream_watch_test.go#L116)

## R08　两实例共用熔断状态，管理端真实控制

固定清单通过的用例为 `relay/TestR08SingleProbeAcrossNodes`、`server/TestR08ResetCAS`。

- **R08.1　用例**　所有可选目标熔断时默认暂拒，保留旧策略和按版本重置的独立案例。<br>
  [TestR08SingleProbeAcrossNodes](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/breaker_test.go#L147) · [TestR08ResetCAS](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/breaker_admin_test.go#L14) · [TestR08LegacyBypassIsNotDefault](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/breaker_test.go#L245) · [TestBreakerPickerReopenBypass](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/breaker_test.go#L116)
- **R08.2　实现**　按目标和凭据区分故障。第五次后校验冷却、探活及恢复。<br>
  [relay/breaker.go](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/breaker.go) · [TestR08SubCredentialIsolation](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/target_identity_test.go#L348) · [TestR08SubCredentialRealtimeRejection](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/target_identity_test.go#L558) · [TestR08RealDispatchStopsAtOpen](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/breaker_admin_test.go#L73)
- **R08.3　试验**　跨节点半开租约与旧代回包分测。a914202e 三轮竞态复核，连续五错切备用，单目标 30 秒后只发一笔探测，并发被拒，探测成功后恢复。<br>
  [TestR08SingleProbeAcrossNodes](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/breaker_test.go#L147) · [TestR08SignedStandby](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/extension_standby_test.go#L16) · [TestR08RealDispatchStopsAtOpen](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/breaker_admin_test.go#L73) · [TestR08ChoiceCircuitRecovery](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/choice_recovery_test.go#L21)
- **R08.4　用例**　管理状态保留兼容字段，重置核对期望版本、实际清除数与新版本。后台 UI 暂缓。<br>
  [breaker_admin.go](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/breaker_admin.go) · [TestR08ResetCAS](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/breaker_admin_test.go#L14)

## R09　统一容量令牌，限制过载传播

固定清单通过的用例为 `server/TestR09LeaseLifetime`、`relay/TestR09PoolIsolation`。

- **R09.1　用例**　阻塞真实处理流程核对不同入口占位存续，覆盖 Gemini 双向并发。<br>
  [TestR09LeaseLifetime](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/inflight_lease_test.go#L19) · [TestR09PoolIsolation](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/bulkhead_test.go#L15) · [TestP09SharedInflight](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/protocol_gemini_test.go#L147)
- **R09.2　实现**　按顺序取容量并按一次性释放协议清理。检查请求、组织和目标上限。<br>
  [capacity.go](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/admission/capacity.go) · [entrance.go](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/admission/entrance.go) · [bulkhead.go](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/bulkhead.go) · [TestR09LocalDimensions](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/bulkhead_test.go#L106)
- **R09.3　用例**　分工作负载，保留交互名额，检查排队上限、组织公平和取消。<br>
  [TestR09FairEntrance](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/admission/entrance_test.go#L10) · [TestR09OnlyOneQueue](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/admission/entrance_test.go#L153) · [TestR09ClassifyAfterDecode](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/admission/entrance_test.go#L113) · [TestR09GenerationReservation](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/inflight_lease_test.go#L105)
- **R09.4　用例**　共享租约、分片与丢租中止分别验证。上游实际是否停止仍需核对任务回执。<br>
  [TestR09LostLeaseAbortsWork](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/bulkhead_test.go#L78) · [TestR09Limits](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/admission/entrance_test.go#L73) · [TestR09PoolIsolation](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/bulkhead_test.go#L15)

## R10　覆盖子配置的并发速率控制

固定清单通过的用例为 `relay/TestR10AdmissionWindows`、`relay/TestR10RedisDegraded`。

- **R10.1　用例**　跨实例窗口按实际外发核对，失去共享计数单测拒绝路径。<br>
  [TestR10AdmissionWindows](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/tpm_test.go#L85) · [TestR10RedisDegraded](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/tpm_test.go#L174) · [TestR10GatewayDispatch](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/rate_window_test.go#L18) · [TestReserveAndReconcileTPM](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/tpm_test.go#L26)
- **R10.2　实现**　区分逻辑请求、轮次、实际派发与任务首次创建的记次时点。<br>
  [windows.go](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/admission/windows.go) · [reservation.go](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/admission/reservation.go) · [TestR10TaskCreationWindow](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/ratelimit_task_retry_test.go#L13) · [TestP06SocketAndTurnHooks](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/protocol_ws_capacity_test.go#L117)
- **R10.3　用例**　以请求可执行上界预留。验证多候选、跨窗回补和幂等结算，缺量与零值分别处理。<br>
  [token_window.go](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/token_window.go) · [TestR10StrictOutbound](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/tpm_test.go#L207) · [TestR10StrictGateway](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/rate_window_test.go#L91) · [TestR10RecoverTokenWindow](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/admission/reservation_test.go#L10)
- **R10.4　边界**　共享存储失联时严格配置会拒绝新请求，旧版放行预期发生变化。已发本机额度限时限量。<br>
  [TestR10RedisDegraded](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/tpm_test.go#L174) · [TestR10LocalGrantAcrossBoundary](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/admission/task_creation_test.go#L13) · [TestR10AdmissionWindows](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/tpm_test.go#L85)

## R11　分离会话续接与缓存亲和

固定清单通过的用例为 `relay/TestR11StrictVsSoft`、`relay/TestR11CrossNodeEviction`。

- **R11.1　用例**　区分组织、子级账号与代际，延迟回写不可复活已驱逐关系。<br>
  [TestR11StrictVsSoft](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/affinity_test.go#L180) · [TestR11CrossNodeEviction](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/affinity_test.go#L254) · [TestR11ScopedInvalidation](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/affinity_test.go#L336)
- **R11.2　实现**　每次按归属、可见性及实际目标核对。强绑定目标不可用时不得偷换同父渠道。<br>
  [response_binding.go](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/response_binding.go) · [TestP04BindingIsolation](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/protocol_continuation_test.go#L117) · [TestP04GrantRevocation](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/protocol_reference_test.go#L18) · [TestR11ConcurrentStrictFirstUse](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/affinity_test.go#L304)
- **R11.3　实现**　分会话、缓存键和前缀，检查允许来源与作用域。按配置启用提示。<br>
  [affinity_rule.go](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/affinity_rule.go) · [TestR11StrictVsSoft](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/affinity_test.go#L180)
- **R11.4　用例**　双节点检查命中、撤销和代际。仅已确认结果能够支持续接。<br>
  [TestR11DualGateway](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/affinity_lease_test.go#L16) · [TestR11CrossNodeEviction](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/affinity_test.go#L254) · [TestP04UnconfirmedReferences](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/protocol_continuation_test.go#L316)

## R12　消除旧缓存回写，保证跨实例收敛

固定清单通过的用例为 `relay/TestR12InvalidateWhileLoading`、`server/TestR12MissedEvent`。

- **R12.1　用例**　用屏障重排慢加载、驱逐与版本提交，并注入通知丢失。<br>
  [TestR12InvalidateWhileLoading](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/cache_test.go#L169) · [TestR12MissedEvent](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/route_version_test.go#L24)
- **R12.2　实现**　回源时关联版本，加载后重验，避免旧快照覆盖新授权。<br>
  [relay/cache.go](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/cache.go) · [invalidate.go](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/invalidate.go) · [route_sync.go](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/route_sync.go) · [TestR12WarmChannelCreate](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/route_scope_revision_test.go#L136)
- **R12.3　用例**　核对变更类型、代际、通知与主库追平。时延只在对应测试规模有效。<br>
  [TestR12MissedEvent](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/route_version_test.go#L24) · [TestR12ChangingAdapterFlags](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/route_scope_revision_test.go#L100) · [TestR12BindingInputsChangeGeneration](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/route_scope_revision_test.go#L154)
- **R12.4　用例**　核对撤销后再次派发及重试期间的变更。已获许可的在途操作独立处理。<br>
  [TestR12KeyOnlyChangeDuringFailover](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/route_scope_revision_test.go#L42) · [TestP04GrantRevocation](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/protocol_reference_test.go#L18) · [TestR12ChangingAdapterFlags](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/route_scope_revision_test.go#L100)
- **R12.5　边界**　限定缓存对象和租户作用域。模型前缀提示与生成结果复用分开，不引入共享生成正文。<br>
  [relay/cache.go](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/cache.go) · [affinity_rule.go](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/affinity_rule.go) · [TestP10ScopedKey](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/protocol_cache_test.go#L94)

## R13　用真实尝试数据优化择路

固定清单通过的用例为 `relay/TestR13NoFalseFastRoute`、`relay/TestR13ThroughputAndStability`。

- **R13.1　用例**　快速报错与零样本不能优于有成功数据者，比较有效生成区间和波动。<br>
  [TestR13NoFalseFastRoute](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/policy_test.go#L151) · [TestR13ThroughputAndStability](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/policy_test.go#L161)
- **R13.2　实现**　按实际尝试形成分桶短窗和长窗。取消、下游慢与真实上游失败分别计入。<br>
  [route_feedback.go](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/route_feedback.go) · [TestR13AttemptFacts](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/policy_test.go#L246)
- **R13.3　用例**　用有效样本排序，计量不可比、过期或退出时回到配置顺序。<br>
  [adaptive_policy.go](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/adaptive_policy.go) · [TestR13ThroughputAndStability](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/policy_test.go#L161) · [TestR13LoopExit](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/policy_test.go#L355)
- **R13.4　用例**　检查样本预热、探测资格与份额变化，跨层、强绑定及副作用不参与随意探索。<br>
  [TestR13WarmUpWithoutJump](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/policy_test.go#L383) · [TestR13ExactProbeEvidence](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/probe_feedback_test.go#L11) · [TestR13CursorAndShadow](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/policy_test.go#L274)
- **R13.5　边界**　默认保留观察模式。配对数据未达标前不能据模拟选择改变真实派发。<br>
  [TestR13CursorAndShadow](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/policy_test.go#L274) · [scripts/relay-conformance/study/README.md](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/scripts/relay-conformance/study/README.md)

## R14　用可复现故障回放验证是否真正超过基准

固定清单通过的用例为 `server/TestR14ReplayMatrix`。

- **R14.1　用例**　固定故障和种子，检查派发、接收、首帧与终态。另在 macOS 和 Linux 各复核 50 次解析等待、首响应头超时和客户取消，含实扣及释放。<br>
  [TestR14ReplayMatrix](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/route_replay_test.go#L485) · [relay/testdata/routing/cases.jsonl](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/testdata/routing/cases.jsonl) · [TestR14DelayedDNS](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/route_replay_dns_test.go#L63) · [TestR14CancelAfterChunk](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/route_replay_cancel_test.go#L34)
- **R14.2　实现**　将单测和三方实测分开。共用场景定义，校准后按登记组合运行。<br>
  [scripts/relay-conformance/replay/run.py](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/scripts/relay-conformance/replay/run.py) · [scripts/relay-conformance/scouting/ladder.py](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/scripts/relay-conformance/scouting/ladder.py) · [TestR14ReplayMatrix](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/route_replay_test.go#L485)
- **R14.3　实现**　共同操作与附加能力分列。保留拒绝、超时、未完成和负载发生器记录。<br>
  [scripts/relay-conformance/replay/evidence.py](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/scripts/relay-conformance/replay/evidence.py) · [scripts/relay-conformance/benchmark_gate.py](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/scripts/relay-conformance/benchmark_gate.py)
- **R14.4　试验**　2dff2123 双网关共享一池连续 8 轮，健康窗 10 笔各发一次，故障窗 80 笔重试 17 次、上限 18。过载返回 429，恢复为 200。另在 c90aca76 验证 4,248 笔连接恢复。三方结果须另判。 另核对零余额连续三次未发往上游，入账后调用才有一笔实扣。<br>
  [TestR14ReplayMatrix](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/route_replay_test.go#L485) · [scripts/relay-conformance/study/suite.py](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/scripts/relay-conformance/study/suite.py) · [TestG4StreamJourney](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/g4_stream_journey_test.go#L29) · [TestR14RejectedUsageWrites](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/usage_rejected_pg_test.go#L20) · [scripts/relay-conformance/profile/capacity.py](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/scripts/relay-conformance/profile/capacity.py) · [TestR14CompletionReserve](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/completion_reserve_test.go#L16) · [TestR14CoalescedUsageAcknowledgement](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/usage_coalescer_pg_test.go#L21) · [TestR14CoalescedUsageEndToEnd](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/usage_coalescer_pg_test.go#L265) · [TestR06GlobalBudget](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/retry_policy_test.go#L59) · [TestPGUsageDriftConcurrentCredit](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/usage_drift_pg_test.go#L16) · [TestSweepStuckHoldsWithAccountDrift](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/ledger/drift_test.go#L10) · [TestAttemptBatchBudget](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/dberr/attempt_completion_test.go#L66) · [TestR14SharedOriginRecovery](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/route_replay_budget_test.go#L22) · [TestRelayFundingAfterRepeated402](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/relay_funding_test.go#L20)
- **R14.5　待证**　要求相同成功吞吐下两条基线的配对结果与置信区间。尚不能判定综合领先。<br>
  [scripts/relay-conformance/study/README.md](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/scripts/relay-conformance/study/README.md) · [scripts/relay-conformance/benchmark_gate.py](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/scripts/relay-conformance/benchmark_gate.py)
