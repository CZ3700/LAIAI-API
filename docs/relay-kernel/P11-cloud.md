# P11　四种云端适配

## 配置与回退

公开模型先由既有模型映射转换为物理模型。下例只表达单个渠道的 `config_json`，字段均为可选。Azure 部署名用于路径，不能覆盖公开模型、授权或物理模型的价格。接口版本按真实日历校验日期，允许 `-preview` 后缀。格式校验通过只说明可以组装请求，供应商可能已下线该版本。

```json
{
  "azure_api_version": "2024-10-21",
  "azure_deployments": {"physical": "east-prod-2"},
  "cloud_capabilities": {"physical": ["stream", "tools", "image"]}
}
```

`cloud_capabilities` 只会收窄指定物理模型的可用能力。未列出的模型沿用适配器及现有档案，显式空数组仅保留基础文本。新增一项声明不能使不支持的协议通过校验。若某个版本出现问题，先收窄受影响的模型或停用对应渠道，按相同入口回放，再恢复已验配置。删除 Azure 覆盖会回到物理模型同名部署与 `2024-08-01-preview` 兼容默认，恢复前确认上游仍支持。认证信息沿用渠道原有配置。

### 单独启用 API Key 的两个渠道

保持已有 `vertex` 的项目服务账号和 `bedrock` 的签名配置。需要密钥访问时，在隔离模型组新建平台渠道，只选择 Chat 和已经验证的物理模型。不得把新类型回填到旧记录。使用管理端的密钥字段或静态凭据租约登记单个值，禁止粘贴服务账号 JSON、签名组合串、带密钥的 URL 或 `Bearer ` 前缀。渠道目标拒绝自定义头、路径、转换器，禁止模型自动同步。运营配置不能把转换结果标成原生支持。

|类型|目标和请求|不包含的能力|
|---|---|---|
|`vertex_express`|[Express 模式](https://docs.cloud.google.com/gemini/platform/models/start/express-mode) 默认 `https://aiplatform.googleapis.com`，可有 `/v1`。通过 `X-Goog-Api-Key` 访问 `/v1/publishers/google/models/{model}:generateContent` 或 `:streamGenerateContent?alt=sse`|Claude、项目级资源、区域绑定、Veo|
|`bedrock_bearer`|[Bedrock API Key](https://docs.aws.amazon.com/bedrock/latest/userguide/api-keys-use.html)，必须指定[区域](https://docs.aws.amazon.com/general/latest/gr/bedrock.html)对应的 `https://bedrock-runtime.<region>.amazonaws.com`，复用 Converse 和 ConverseStream|任意代理域名、InvokeModel 原生透传、自动选择跨区推理配置|

在隔离环境先检查 `TestP11CloudStaticKeys`、`TestP11CloudNoImplicitKeyMode`、`TestP11CloudKeyAdmission`、`TestP11CloudKeyLease` 和 `TestP11CloudKeyWire`。确认新建、更新、轮换与停用均生效，流式和普通响应的文本、终态、用量正确，错误配置不外发。这些用例使用合成密钥和本地响应，不能证明真实项目有可用额度、区域权限或特定模型访问权。回退时先停止向新渠道分配请求，等在途请求结束后停用渠道并按需撤销新密钥，恢复原模型组。回退到不认识新类型的二进制前先从路由移除新渠道，禁止以旧类型解释新密钥。

## 协议与验收

|适配器|本地验证内容|主要测试|
|---|---|---|
|[Azure](https://learn.microsoft.com/en-us/azure/ai-foundry/openai/reference?view=foundry-classic)|部署路径、api-version、api-key、映射与无效配置零派发|`TestP11Azure`|
|[方舟](https://docs.volcengine.com/docs/ark/bot-api?lang=zh)|Chat、bot 前缀路由、Responses、入站别名、模型与凭据类型|`TestP11Ark`|
|[Vertex Claude](https://docs.cloud.google.com/gemini/platform/models/partner-models/claude/use-claude) 与 [Gemini](https://ai.google.dev/gemini-api/docs/function-calling)|项目和地域、物理模型族、不同发布方、原生请求与工具回填。使用临时签名密钥与本地令牌响应|`TestP11Vertex`、`TestP09GeminiFunctionHistory`|
|[Bedrock ConverseStream](https://docs.aws.amazon.com/bedrock/latest/APIReference/API_runtime_ConverseStream.html)|本地 SigV4、工具和图片、块序号、延后用量、异常、损坏与截断的[二进制事件](https://docs.aws.amazon.com/lexv2/latest/dg/event-stream-encoding.html)|`TestP11Bedrock`、`TestP11ConverseIndexedTools`、`TestP11BedrockTerminalIntegrity`、`TestP11BedrockChecksumBoundaries`、`TestP11IncompatibleBeforeFunding`|

Bedrock 文本按流式交付。工具仅在整条流通过校验后按块序号交付，以免损坏的参数被执行。保留旧文本流省略零序号与块停止事件的兼容路径，显式序号与工具仍须闭合。缺少 messageStop、校验和失败、帧截断或服务异常均不能补成功终态。用量允许两类缓存合计口径，合计不一致时拒绝。

```sh
go test -tags=sonic -race -count=2 -timeout=9m ./core/internal/{relay,server} -run '^Test(P11|P09GeminiFunctionHistory|FormatModeSpec|Vertex|Bedrock|DecodeAWS|R05|EmbeddingsAzure)'
```

这里只验证了模拟传输与真实本地代码路径。未使用生产凭据，未验证真实云端的地域可用性、账户权限、配额、计费或各模型的真实能力。
