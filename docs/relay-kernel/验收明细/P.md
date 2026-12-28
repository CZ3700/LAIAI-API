# 协议与客户端　51 条

[核对索引](README.md) · [历史固定清单结果](gate.json) · [分阶段交付记录](../交付记录.md)

以下为 `6b31a084` 的历史定位。每一项的验收范围以所列用例、版本与试验为准。后续变更需要重验。

## P01　能力协商与真实模型目录

固定清单通过的用例为 `server/TestP01CapabilityIntersection`、`server/TestP01HiddenTarget`。

- **P01.1　用例**　同一端点求交，禁用或无授权时不能借用其他渠道的能力。<br>
  [TestP01CapabilityIntersection](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/protocol_matrix_test.go#L69) · [TestP01HiddenTarget](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/protocol_matrix_test.go#L120)
- **P01.2　实现**　版本、目标与凭据变动影响证据。没有真实上游凭据的条目按条件支持。<br>
  [protocolDecisionFor](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/protocol_capability.go#L319) · [lookupProfileVersion](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/protocol_capability.go#L276) · [ProbeProtocol](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/protocol_capability.go#L234) · [TestP01EndpointChangeBeforeCacheRefresh](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/protocol_catalog_test.go#L76)
- **P01.3　边界**　核对授权后的目录与可达路由。访客首页按要求暂停。<br>
  [HandleCapabilities](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/protocol_capability.go#L571) · [listPricedModels](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/public_pricing.go#L180) · [TestP01EvidenceAndRoutePriority](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/protocol_catalog_test.go#L10)
- **P01.4　用例**　能力不可用、模型未授权、探针回退分别测试。保留不支持请求的拒绝。<br>
  [TestP01ProbeTransportsAndRollback](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/protocol_probe_transports_test.go#L21) · [TestP01HiddenTarget](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/protocol_matrix_test.go#L120)

## P02　把 Chat 共用治理与协议转换分离

固定清单通过的用例为 `server/TestP02SanitizeIngress`、`server/TestP02AttemptIsolation`、`server/TestP02BodyLimit`。

- **P02.1　用例**　覆盖空 provider、两次尝试独立及限长加一。<br>
  [TestP02SanitizeIngress](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/protocol_ingress_test.go#L18) · [TestP02AttemptIsolation](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/protocol_ingress_test.go#L64) · [TestP02BodyLimit](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/protocol_ingress_test.go#L122)
- **P02.2　实现**　公共入口先按当前协议处理信封，再构造目标所需请求。<br>
  [planProtocol](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/protocol_ingress.go#L134) · [readProtocolBody](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/protocol_ingress.go#L75) · [bridgeChatRequest](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/protocol_ingress.go#L285)
- **P02.3　用例**　根据字段是否存在决定剥离和透传。选择模型、别名和参数改写相互隔离。<br>
  [scrubInternalFields](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/protocol_ingress.go#L92) · [prepareAttempt](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/protocol_attempt.go#L12) · [TestP02ChatOverrideBoundary](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/protocol_override_test.go#L9) · [TestP02ModelAlternatives](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/protocol_compatibility_test.go#L17)
- **P02.4　用例**　未授权、未知正文长度和拒绝记账均有独立输入。<br>
  [TestP02BodyLimit](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/protocol_ingress_test.go#L122) · [TestP02AuthPrecedence](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/protocol_compatibility_test.go#L146) · [TestP02AuthenticatedRejectionLog](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/protocol_rejection_log_test.go#L15) · [TestP02CounterAdmissionRecordedOnce](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/protocol_rejection_log_test.go#L95)

## P03　Responses HTTP 原生直通

固定清单通过的用例为 `server/TestP03NoSilentManagedTool`、`server/TestP03NativeJSON`、`server/TestP03NativeSSE`。

- **P03.1　用例**　核对普通与流式原生输出顺序，明确拒绝仅 Chat 可用目标上的托管工具。<br>
  [TestP03NativeJSON](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/protocol_responses_test.go#L43) · [TestP03NativeSSE](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/protocol_responses_test.go#L109) · [TestP03NoSilentManagedTool](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/protocol_responses_test.go#L13)
- **P03.2　实现**　检查对原生字段、内容和工具的保留，覆盖重写后重新准入。<br>
  [responses_native.go](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/responses_native.go) · [TestP03OverridesPreserveAdmission](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/protocol_object_test.go#L82) · [TestP03MessageIntegrity](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/protocol_message_integrity_test.go#L13)
- **P03.3　用例**　区分无状态桥接、默认不存储与显式授权存储，检查撤销后的行为。<br>
  [TestResponsesInboundStatelessBoundary](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/responses_inbound_e2e_test.go#L299) · [TestP03NativeJSON](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/protocol_responses_test.go#L43) · [TestP04GrantRevocation](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/protocol_reference_test.go#L18)
- **P03.4　用例**　核验流式终态、输出项、ID，阻止错误或矛盾响应建立续接关系。<br>
  [TestP03NativeSSE](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/protocol_responses_test.go#L109) · [TestP03ValidateBeforeBinding](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/protocol_probe_rule_test.go#L111) · [TestP03ContradictoryResponseCannotContinue](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/protocol_continuation_test.go#L425)

## P04　多轮续接与跨节点一致性

固定清单通过的用例为 `server/TestP04CrossNodeContinuation`、`server/TestP04BindingIsolation`、`server/TestP04BackgroundLookup`。

- **P04.1　用例**　两网关共享测试状态，核对原 Key 续接和不同组织、密钥、过期或缺失时的拒绝。<br>
  [TestP04CrossNodeContinuation](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/protocol_continuation_test.go#L69) · [TestP04BindingIsolation](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/protocol_continuation_test.go#L117) · [TestG4SDKJourney](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/g4_sdk_journey_test.go#L28)
- **P04.2　实现**　按原归属限制可见性和有效期，验证多个进程同时建立绑定和并发分支。<br>
  [response_binding.go](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/response_binding.go) · [TestP04SQLRegistrationRace](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/protocol_reference_test.go#L158) · [TestP04ConcurrentBranches](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/protocol_reference_test.go#L129)
- **P04.3　用例**　目标或授权变化后重新验证，区分引用不可见和存储不可用。连接内状态单列至 P06。<br>
  [TestP04GrantRevocation](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/protocol_reference_test.go#L18) · [TestP04ForwardRewriteInvalidatesParent](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/protocol_probe_rule_test.go#L75) · [TestP04ReferenceOwnerSurvivesEviction](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/protocol_reference_test.go#L52)
- **P04.4　用例**　不确认的首轮不能续接。只有获得服务端证据的请求保留引用。<br>
  [TestP04UnconfirmedReferences](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/protocol_continuation_test.go#L316) · [TestResponsesInboundStatelessBoundary](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/responses_inbound_e2e_test.go#L299) · [TestP04PendingStreamThenContinue](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/protocol_continuation_test.go#L363)

## P05　独立压缩与服务端自动压缩

固定清单通过的用例为 `server/TestP05CompactEndpoint`、`server/TestP05AutoCompaction`。

- **P05.1　用例**　检查正常项和压缩项混排、空窗口及跨节点父引用约束。<br>
  [TestP05CompactEndpoint](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/protocol_compact_test.go#L15) · [TestP05CompactContract](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/protocol_compact_contract_test.go#L14)
- **P05.2　实现**　独立压缩和内嵌能力各自登记。内嵌通过不授予独立路径。<br>
  [responses_compact.go](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/responses_compact.go) · [TestP05AdminEnrollmentAndWindow](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/protocol_probe_features_test.go#L300) · [TestP05InlineCompactionProofWithoutStandaloneEndpoint](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/protocol_probe_features_test.go#L393)
- **P05.3　用例**　检查目标入口、拒绝、日志内容范围及压缩窗口原样续答。<br>
  [TestP05AutoCompaction](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/protocol_compact_test.go#L91) · [TestP05CompactContract](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/protocol_compact_contract_test.go#L14) · [TestG4SDKJourney](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/g4_sdk_journey_test.go#L28)

## P06　Responses WebSocket、预热和多路复用

固定清单通过的用例为 `server/TestP06WSOrdering`、`server/TestP06WSPrewarm`、`server/TestP06WSClose`。

- **P06.1　用例**　真实回环连接检查同路顺序、异路先完成，以及慢读与取消时的清理。<br>
  [TestP06WSOrdering](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/protocol_responses_ws_test.go#L175) · [TestP06WSSlowReader](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/protocol_responses_ws_test.go#L377) · [TestP06CancelledStream](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/protocol_ws_capacity_test.go#L48)
- **P06.2　实现**　升级和业务轮次分别占位，与 Realtime 分开选择事件协议。<br>
  [responses_ws.go](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/responses_ws.go) · [TestP06WSConnectionSlots](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/protocol_responses_ws_test.go#L462) · [TestP06WSSharedCallCapacity](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/protocol_ws_capacity_test.go#L76)
- **P06.3　用例**　覆盖单路与多路上限、队列等待、权限收窄和预热收到输出时的处理。<br>
  [TestP06WSLimitsAndReauthorization](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/protocol_responses_ws_test.go#L262) · [TestP06QueuedStreamDeadline](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/responses_ws_test.go#L11) · [TestP06WSProfileNarrowing](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/protocol_responses_ws_test.go#L493) · [TestP06WSPrewarm](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/protocol_responses_ws_test.go#L202) · [TestP06PrewarmRejectsGeneration](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/protocol_prewarm_test.go#L103)
- **P06.4　用例**　对 101、帧和关闭做本地反代验证。Realtime 维持独立回归，生产链路未触碰。<br>
  [testP06Caddy](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/protocol_responses_ws_test.go#L311) · [TestP06WSClose](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/protocol_responses_ws_test.go#L221) · [TestRealtimeHappyPathBilling](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/realtime_e2e_test.go#L120)

## P07　工具、结构化输出和多模态内容

固定清单通过的用例为 `server/TestP07ToolInterleave`、`server/TestP07StrictSchema`、`server/TestP07MultimodalBlocks`。

- **P07.1　用例**　逐块比较交错参数、图文、工具标识和 schema，拒绝丢失必要信息的转换。<br>
  [TestP07ToolInterleave](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/protocol_blocks_test.go#L13) · [TestP07MultimodalBlocks](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/protocol_blocks_test.go#L89) · [TestP07StrictSchema](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/protocol_blocks_test.go#L73) · [TestP07NativeToolConsistency](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/protocol_blocks_test.go#L130)
- **P07.2　实现**　保留有序块及工具索引，终态前检查角色、完整参数与标识。<br>
  [protocol_blocks.go](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/protocol_blocks.go) · [responses_native_tools.go](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/responses_native_tools.go) · [TestP07BridgeIdentityAndTerminal](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/protocol_bridge_stream_test.go#L32)
- **P07.3　实现**　入口和出站均需检查语义。不能表达的字段要求原生通道或明确拒绝。<br>
  [protocol_conversion.go](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/protocol_conversion.go) · [TestP07OrderedItemConversion](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/protocol_conversion_test.go#L226) · [TestP07RejectLossyVendorBridge](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/protocol_conversion_test.go#L160) · [TestP09ToolBridge](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/protocol_gemini_test.go#L327)
- **P07.4　用例**　对照语义和数组顺序，验证可转换、需原生及不支持三种结果。<br>
  [TestResponsesInboundIngressConversion](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/responses_inbound_e2e_test.go#L89) · [TestP07LosslessChatConversion](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/protocol_conversion_test.go#L16) · [TestP03NoSilentManagedTool](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/protocol_responses_test.go#L13) · [TestP07ResponsesToChatSemantics](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/protocol_reverse_test.go#L104)

## P08　Claude Messages 与 Claude Code

固定清单通过的用例为 `server/TestP08MessagesRoundTrip`、`server/TestP08CountTokens`、`server/TestP08MessagesInterrupted`。

- **P08.1　用例**　核对三条路径、工具回填、签名、版本和流中断，包含多轮。<br>
  [TestP08MessagesRoundTrip](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/protocol_messages_test.go#L68) · [TestP08VersionedMessages](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/protocol_messages_test.go#L288) · [TestP08MessagesInterrupted](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/protocol_messages_test.go#L177)
- **P08.2　实现**　经版本与能力判定后转发原生内容，验证元数据、块顺序和出站身份边界。<br>
  [anthropic_native.go](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/anthropic_native.go) · [TestP08MessagesInputFidelity](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/anthropic_projection_test.go#L148) · [TestP08NativeMessageEvidence](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/anthropic_projection_test.go#L48)
- **P08.3　实现**　独立计数操作和权限，禁止把计数改成实际生成。<br>
  [anthropic_count.go](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/anthropic_count.go) · [TestP08CountTokens](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/protocol_messages_test.go#L116) · [TestP08CountIsIndependent](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/protocol_messages_test.go#L235)
- **P08.4　用例**　验证缓存、工具参数、计数命中和降级处理，特殊块无法表达时拒绝。<br>
  [TestP08MessagesRoundTrip](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/protocol_messages_test.go#L68) · [TestP08MessagesStartAndCallBoundaries](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/anthropic_projection_test.go#L164) · [TestP08CountTokens](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/protocol_messages_test.go#L116) · [TestP08NoLossyConversion](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/protocol_messages_test.go#L273)

## P09　Gemini GenerateContent 与 Interactions

固定清单通过的用例为 `server/TestP09GenerateContent`、`server/TestP09Interactions`、`server/TestP09SharedInflight`。

- **P09.1　用例**　分 v1 和 v1beta 检查候选、签名、反向工具结果与阻断终态。<br>
  [TestP09GenerateContent](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/protocol_gemini_test.go#L34) · [TestP09GeminiFunctionHistory](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/protocol_cloud_test.go#L307) · [TestP09DetachedSignatureHistory](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/gemini_delivery_test.go#L119) · [TestP09GeminiTerminal](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/protocol_gemini_test.go#L102)
- **P09.2　实现**　分发生成、流式和会话，保持工具、状态、候选与签名的对应关系。<br>
  [gemini_native.go](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/gemini_native.go) · [gemini_interactions.go](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/gemini_interactions.go) · [TestP09InteractionStream](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/protocol_gemini_test.go#L383) · [TestP09NoLossyBridge](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/protocol_gemini_test.go#L304)
- **P09.3　用例**　用明确的模型路由进入并发保护，挂起第一条请求后检查另一路。<br>
  [TestP09SharedInflight](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/protocol_gemini_test.go#L147) · [HandleGeminiNative](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/gemini_inbound.go#L19)
- **P09.4　用例**　验证两种版本互斥、思考用量去重、阻断和会话结束。<br>
  [TestP09SharedInflight](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/protocol_gemini_test.go#L147) · [TestP09GoogleMeterParity](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/gemini_delivery_test.go#L30) · [TestP09GeminiTerminal](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/protocol_gemini_test.go#L102) · [TestP09InteractionStepAccounting](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/gemini_step_test.go#L26)

## P10　缓存边界、模型别名与上下文上限

固定清单通过的用例为 `server/TestP10CacheBoundaries`、`server/TestP10AliasWindow`。

- **P10.1　用例**　检查工具、system 与用户断点，缓存读和分档写，组织与别名分别验证。<br>
  [TestP10CacheBoundaries](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/protocol_cache_test.go#L33) · [TestP10CacheUsageReconciliation](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/protocol_cache_test.go#L9) · [TestP10AliasWindow](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/protocol_cache_test.go#L150) · [TestP10ScopedKey](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/protocol_cache_test.go#L94)
- **P10.2　实现**　保留原始位置，短写、长写和未知写与合计分开处理，覆盖流式与撤销。<br>
  [protocol_context.go](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/protocol_context.go) · [cache_observation.go](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/cache_observation.go) · [TestP10StreamingCacheUsage](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/protocol_cache_test.go#L66) · [TestP10CacheRollback](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/protocol_cache_test.go#L384)
- **P10.3　用例**　先按公开模型取规则，再用映射目标选择窗口。计数没有可靠依据时不截断。<br>
  [TestP10AliasWindow](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/protocol_cache_test.go#L150) · [TestP10AdapterOutputWindow](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/protocol_control_test.go#L62) · [TestP10NoImplicitIncrease](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/protocol_control_test.go#L137) · [TestP10WindowRevision](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/protocol_cache_test.go#L304)
- **P10.4　用例**　逐项核对缓存控制、作用域、读写量和回退，保留按租户隔离。<br>
  [TestP10CacheBoundaries](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/protocol_cache_test.go#L33) · [TestP10ScopedKey](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/protocol_cache_test.go#L94) · [TestP10ResponsesScope](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/protocol_cache_test.go#L359) · [TestP10CacheRollback](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/protocol_cache_test.go#L384)

## P11　Azure、方舟、Vertex 和 Bedrock 适配

固定清单通过的用例为 `server/TestP11Azure`、`server/TestP11Ark`、`server/TestP11Vertex`、`server/TestP11Bedrock`。

- **P11.1　用例**　四类本地适配分别验证部署与版本、请求内容和终态，有效配置和异常分开记录。<br>
  [TestP11Azure](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/protocol_cloud_test.go#L98) · [TestP11Ark](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/protocol_ark_test.go#L12) · [TestP11Vertex](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/protocol_cloud_test.go#L161) · [TestP11Bedrock](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/protocol_cloud_test.go#L252)
- **P11.2　实现**　区分公开模型、真实模型和部署。不能表示的组合在申请额度和外发前拒绝。<br>
  [cloud_target.go](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/cloud_target.go) · [azure_volcengine.go](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/azure_volcengine.go) · [TestP11IncompatibleBeforeFunding](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/protocol_cloud_test.go#L344) · [TestP11CloudControlsBeforeFunding](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/protocol_cloud_test.go#L366)
- **P11.3　实现**　核对模型族、工具索引与事件流完整性。半帧、未完结和终态后异常独立检查。<br>
  [vertex.go](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/vertex.go) · [bedrock_frames.go](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/bedrock_frames.go) · [TestP11ConverseIndexedTools](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/bedrock_test.go#L288) · [TestP11BedrockTerminalIntegrity](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/bedrock_test.go#L232) · [TestP11BedrockChecksumBoundaries](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/bedrock_test.go#L308)
- **P11.4　边界**　可按配置撤销各类操作。真实账号、地域、配额和供应商服务尚缺外部证据。<br>
  [docs/relay-kernel/P11-cloud.md](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/docs/relay-kernel/P11-cloud.md) · [TestP11CloudKeyWire](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/cloud_keys_e2e_test.go#L147) · [TestP11CloudKeyAdmission](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/cloud_keys_e2e_test.go#L14)

## P12　流式、非流式和错误合同

固定清单通过的用例为 `server/TestP12TerminalMatrix`、`server/TestP12ErrorEnvelope`、`server/TestP12ContentDisabled`。

- **P12.1　用例**　覆盖 JSON 错误对象和截断、流式错帧、多行事件与无完成标志的 EOF。<br>
  [TestP12TerminalMatrix](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/protocol_terminal_test.go#L38) · [TestP12ErrorEnvelope](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/protocol_terminal_test.go#L101) · [TestP07BridgeEventFraming](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/protocol_bridge_test.go#L52)
- **P12.2　实现**　按完整事件进行语义判断。未知事件不作为成功依据，传输结束与业务完成分开。<br>
  [protocol_event.go](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/protocol_event.go) · [pumpLineBytes](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/stream_watch.go#L279) · [TestP07BridgeIdentityAndTerminal](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/protocol_bridge_stream_test.go#L32)
- **P12.3　用例**　核对整数错误、协议错误体与请求标识，正文禁用时避免保存上游原文。<br>
  [TestP12ErrorEnvelope](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/protocol_terminal_test.go#L101) · [TestP12ContentDisabled](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/protocol_terminal_test.go#L14) · [relay/classify.go](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/classify.go) · [TestUsageAlwaysVisibleInLogsAndTaskLogsWhenLogContentDisabled](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/channel_model_probe_test.go#L1388)
- **P12.4　用例**　缺失用量、上报零值、阻断或拒答和异常终止分别判定，检查输出不伪造成功。<br>
  [TestP12TerminalMatrix](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/protocol_terminal_test.go#L38) · [TestP07BridgeInvalidUsage](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/protocol_bridge_test.go#L80) · [TestP07PartialRefusalToChat](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/protocol_reverse_test.go#L199)

## P13　真实客户端回放与兼容性发布

固定清单通过的用例为 `server/TestP13CodexReplay`、`server/TestP13ClaudeCodeReplay`、`server/TestP13SDKReplay`。

- **P13.1　用例**　固定客户端版本和合成输入，核验实际工具参数与会话连续性。<br>
  [TestP13PinnedClientShapes](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/protocol_client_contract_test.go#L89) · [TestP13FixtureProof](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/protocol_client_contract_test.go#L13) · [TestP13FixtureInterleavedTools](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/protocol_client_contract_test.go#L40)
- **P13.2　实现**　在隔离目录记录版本、开关和运行结果，回环 mock 使用测试身份。<br>
  [scripts/relay-conformance/clients.sh](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/scripts/relay-conformance/clients.sh) · [scripts/relay-conformance/clients/README.md](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/scripts/relay-conformance/clients/README.md)
- **P13.3　试验**　合成服务下三方和直连共用 21 项样例。另测 Python SDK 两节点续接，结果见本轮验收索引。<br>
  [TestP13CodexReplay](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/protocol_clients_test.go#L163) · [TestP13ClaudeCodeReplay](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/protocol_clients_test.go#L259) · [TestP13SDKReplay](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/protocol_clients_test.go#L262) · [TestG4SDKJourney](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/g4_sdk_journey_test.go#L28)
- **P13.4　边界**　兼容性限于对应版本和已验条件。新版本或真实上游必须重新取得证据。<br>
  [TestP13ClientProvenProfiles](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/protocol_probe_features_test.go#L373) · [TestP01EndpointChangeBeforeCacheRefresh](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/protocol_catalog_test.go#L76)
