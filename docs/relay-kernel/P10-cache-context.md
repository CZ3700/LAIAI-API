# P10　提示缓存、模型映射与上下文窗口

## 三套语义

|入口|转发约束|验收|
|---|---|---|
|[Claude 消息缓存](https://platform.claude.com/docs/en/build-with-claude/prompt-caching)|原生请求保留缓存块。Chat 经 Anthropic 适配器转换时，保留根级、系统、工具及可表达的文本与图像断点。工具定义与 `tool_choice=none` 冲突时拒绝。无法表达断点的候选退出。|`TestP10CacheBoundaries`、`TestP10StreamingCacheUsage`、`TestP10CacheRollback`|
|[OpenAI 提示缓存](https://developers.openai.com/api/docs/guides/prompt-caching/)|用户显式 `prompt_cache_key` 在每个上游尝试中按组织、公开模型和映射后的模型派生。无缓存键时不注入。渠道覆盖不得加入键或留存参数，含键的请求禁用原文日志。原生 Responses 须单独验证，未验证的跨协议转换拒绝。|`TestP10ScopedKey`、`TestP10ResponsesScope`、`TestP10OverridesDoNotInjectCache`|
|[Gemini 显式缓存](https://ai.google.dev/api/caching)|`cachedContent` 仅接受 `cachedContents/{id}`。`gemini.generate_content` 配置要求同版本、同一物理目标和单一有效账号。管理员逐条授权组织、密钥和资源摘要。流式另需验证 `stream`。计数操作不继承。|`TestP10GeminiCacheGrant`|

Gemini 资源授权的 `type` 为 `gemini.cachedContent`。`digest` 调用 `relay.ProtocolObjectDigest("gemini.cachedContent", name)`，其中 `name` 是完整资源名。授权放入该协议声明的 `object_grants` 后走现有探测发布接口。合成探测只校验目标和协议，绝不读取客户缓存，资源的归属及有效期仍需管理员在上游确认。未授权、凭据变化、模型重映射、版本不一致时不尝试其他账号。API 不返回资源清单。

## 观测与结算

输入合计为非缓存输入、读取和写入之和。两档写入与未知写入合计一次。仅有旧版总量或明细超过总量时，观测标为 `unknown_input_tokens`，计费沿用低档。部分明细存在缺口时，缺口归未知且沿用原结算，不猜测高价档。`TestP10CacheUsageReconciliation` 冻结这两种口径。显式键不代表厂商保证命中。

## 窗口声明

渠道 `config_json` 可按物理模型声明上限和计数器。

```json
{"context_windows":{"physical-A":{"limit":128000,"tokenizer":"cl100k_base"}}}
```

- 公开别名决定权限和计价，物理模型决定请求及窗口。若 `model_meta.context_length` 在物理模型名下也有正值，取两个上限中较小者。启用前先校正展示目录里的过时数值。迁移 `0023_context_revision_pg` 将其纳入配置版本，第二节点照常按通知或定时轮询更新，非同步广播。
- 仅在管理员声明对应编码时使用完整单段文本的保守下界。附件、模板、长串、跨轮历史均由上游最终计算。窗口有约束时返回 `X-LAIAI-Context-Check: estimated`。无可靠计数时，显式输出本身已超窗仍能直接判定。超过平台硬限的请求不会静默截断，余额检查沿用旧顺序。
- `LAIAI_PROTOCOL_DISABLED=cache_mapping` 单独停止新断点转换。已有原生消息、用量分类及跨组织隔离继续生效。撤销 Gemini 授权需重新发布该目标的声明。窗口可通过修正配置或删除错误值恢复。

## 本地复验

在独立测试库设置 `LAIAI_PG_TEST_DSN`，测试会使用临时 schema。不要指向生产。

```sh
go test -tags=sonic -race -count=2 -timeout=10m ./core/internal/relay ./core/internal/server -run '^Test(P10|MaxCompletion|UsageCache|P09CountOnly)'
```

`TestP10AliasWindow` 验证高优先级短窗口候选被跳过。`TestP10WindowRevision` 使用两个独立数据库连接池，等待真实路由版本发布，检查缩窗、扩窗、删除和冻结释放。上述结果均来自合成上游。

## 复核补充

- 检查窗口时采用目标适配器的实际输出值。Claude 与 Bedrock 未附上限时会使用 4096。Claude 的思考预算或模型推理后缀不能把显式上限扩大。原生请求保留原始约束，不套用 Chat 转换器的默认值。兼容的备选不受影响。拒绝时应当没有外发和冻结。
- GenerateContent 把 `generation_config` 与 `max_output_tokens` 等常用别名统一后再验上限。一个对象同时出现两种拼写时拒绝。只按协议所在位置判断控制字段，函数参数和 schema 内的同名属性保留。
- 已声明档案中的 Chat 缓存键、缓存时长与 Gemini 流式能力须和目录一致。Responses 不接收消息和内容块上的 Claude 缓存断点。计数不接收生成专属的路由与缓存键。资源授权按所属密钥验证，有 PostgreSQL 版本依据的环境使用当前授权版本，本地无版本环境下厂商入口直接读权。
- 回归用 `TestP10AdapterOutputWindow`、`TestP10NoImplicitIncrease`、`TestP09GenerationAliasesAndControls`、`TestP10DeclaredFeatureEnforcement`、`TestP10ResponseCacheControlLocation`。
