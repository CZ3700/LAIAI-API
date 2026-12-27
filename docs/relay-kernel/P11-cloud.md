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
