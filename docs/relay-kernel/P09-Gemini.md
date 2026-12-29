# P09　生成、工具与跨节点续接

## 目标选择

按路径区分 v1、v1beta 和操作。普通文本可以使用已存在的兼容路径。需要保留多候选、签名、资源引用、结构化请求或原生配置的请求留在对应的原生协议里。计数需要独立的目标和验证结果。Interactions 的新操作可以用 `LAIAI_PROTOCOL_DISABLED=interactions` 停止，保留既有 GenerateContent。已绑定的会话受原组织、密钥、协议版本、模型、渠道、子配置、实际账户、授权修订和保留时限共同约束。

[GenerateContent 生成参数](https://ai.google.dev/api/generate-content) 在各自作用域内只接受一种拼写。`thinking_config.thinking_budget` 等价于 `thinkingConfig.thinkingBudget`，两者同传会被拒绝。用户声明的 JSON Schema 属性名保持原样。Interactions 兼容旧顶层输出限制和原生 `generation_config.max_output_tokens`，每次只能指定一处，不允许不同层的值覆盖实际发送上限。

## 可交付的终态

- GenerateContent 和它的 Chat 投影共用一个解析器。每个候选必须分别结束，重复索引、重复工具号、对象中重复字段、缺尾和错误终态均失败。带函数调用的候选仅在 `STOP` 下可执行。拒绝把安全拦截、长度截断与损坏工具转换成正常调用。未携带工具的安全阻断保留原生原因，Chat 映射到 `content_filter`。以 [Google 函数调用](https://ai.google.dev/gemini-api/docs/function-calling)与[签名规则](https://ai.google.dev/gemini-api/docs/thought-signatures)为对照。
- 原生输入保留调用顺序、返回关联、[签名所在的 Part](https://ai.google.dev/gemini-api/docs/thought-signatures) 与原始整数。文本末尾的独立签名允许原样回填。签名不能单独作为可计费的模型内容。
- [Interactions 流式协议](https://ai.google.dev/gemini-api/docs/streaming) 的调用在 `step.start` 确认 ID 和名称，按步骤编号拼接 `arguments_delta`，到 `step.stop` 校验唯一完整 JSON 对象。兼容供应商直接返回完整参数对象的情形。模型给出 `requires_action` 时必须有可执行工具。可接受紧随完成事件的单个 `done` 帧。对照终态中重复提供的工具快照，不能静默更换名称、参数或 ID。
- 第一个工具帧到流尾暂存并共用事件大缓冲预算，单份缓冲上限约 2 MiB，超过 256 KiB 申请进程级名额，最多 32 份。容量不足会结束这次请求，不丢弃片段后拼出可用工具。只在尾部也已验证后提交工具及会话绑定。无模型输出却失败的流释放冻结。已有文本交付的失败流仍进入统一部分交付结算。

## 用量校准

[Interactions 事件规范](https://ai.google.dev/api/interactions-api) 中，`step.delta.total_usage`、`step.stop.usage` 和 `interaction.completed.interaction.usage` 可以分批上报。逐字段沿用最后一份累计值，拒绝同项倒退、负数、缓存超过输入和合计矛盾。即使末帧缺省用量，也保留前面已经确认的计数。`model_output` 内每个内容项都要校验，错误类型、非法签名和缺损媒体不能被邻近的有效文本覆盖。回归可跑 `TestP09InteractionStepAccounting` 和 `TestP09InteractionRejectMixedStep`。

累计快照按字段更新，有值为零和没有上报分开处理。输入含工具调用新增的提示，缓存命中是输入子集。输出通常为候选加思考。当供应商给出的合计证明思考已经包含在候选中时，只加一次。缓存单独补报不能改变之前确定的口径。以下为本地构造的同一次响应，四个入口组合均须一致。

|供应商输入|候选|思考|工具输入|合计|记录输入|记录输出|
|---:|---:|---:|---:|---:|---:|---:|
|23|7|4|0|34|23|11|
|23|7|4|0|30|23|7|
|23|7|4|5|39|28|11|

## 复验

```sh
go test -tags=sonic -race -count=2 -timeout=12m ./core/internal/{relay,server} -run '^Test(P09|Gemini|Vertex|R05|P12|P10Gemini)'
```

重点回归为 `TestP09GoogleMeterParity`、`TestP09GooglePartialUsageLayout`、`TestP09GoogleToolCommit`、`TestP09InteractionToolCommit` 和 `TestP09InteractionObjectTerminal`。在独立本地 PostgreSQL 和 Redis 上检查两节点续接，不申请真实凭证。以上是本地合同测试范围，真实供应商上线前仍需按实际模型、账户和版本单独核验。

## OpenAI 兼容接口上的工具签名

按 [Google 官方并行工具示例](https://docs.cloud.google.com/gemini/platform/models/capabilities/thinking/thought-signatures?hl=en) 传递 `tool_calls[i].extra_content.google.thought_signature`。在 JSON 和 SSE 中都只把签名带回它所属的那次调用。下一轮恢复为相同 `functionCall` 所在 Part 的 `thoughtSignature`，不解码、不改写、不复制到并行的其他调用中。多次调用同名工具的返回按调用 ID 对应。原生透传保留原本的字节路径。无法传递该字段的跨协议转换在发送前失败。

`TestP09SignedGeminiChat` 和 `TestP09SignedCallRouting` 以本地模拟网关核对跨轮映射、同名工具逆序返回、整数精度、冲突字段和不可转换的目标。原生 GenerateContent 保留独立 Part 及非工具签名。需要这些原生字段的调用应保留原生协议。

## 流式函数参数

依据 [Google 的分片参数说明](https://docs.cloud.google.com/gemini/platform/models/tools/function-calling?hl=en) 处理原生 SSE 的 `partialArgs` 和两层 `willContinue`。按候选分别维护当前调用。支持一个候选顺序返回多个工具、不同候选交错、对象字段、连续数组下标、字符串续写和仅有路径的空结尾。数值保留原始十进制精度。原生出口按原始分片结构交付，Chat 出口按调用合并参数。最后一帧工具完成并且整个响应正常结束后才交付。

- 只支持具体字段和从 0 起连续数组下标，不执行 JSONPath 表达式。路径最多 1024 字节、32 层。整个响应最多 8192 次路径节点处理。参数重复、类型冲突、函数 ID 或名称变化、未结束的字符串都终止交付。只支持规范驼峰分片字段。
- 参与重组的帧共用 2 MiB 输入预算，超过 256 KiB 时借用大帧名额。出站待交付帧仍独立受同一进程级池限制。非流式入口不接受分片参数，也不占用拼接名额。
- `TestP09GoogleStreamedArguments`、`TestP09GoogleStreamedBudget`、`TestP09GoogleStreamedIsolation` 与 `TestP09StreamedArgumentGateway` 覆盖工具顺序、不同候选、超限、断流、迟到错误、真实网关路径、费用与用量。都是隔离合成请求。
