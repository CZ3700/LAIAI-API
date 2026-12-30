# Ollama 原生 Chat

适用于 E05 的自建推理出站和 P02 的 Chat 转换。只在平台渠道明确设置 `converter=openai_chat_to_ollama_chat` 时生效。已有 `ollama` 渠道的空值和 `none` 保留 OpenAI 兼容路径，客户端继续调用 `POST /v1/chat/completions`。

## 配置与回退

1. 在隔离测试环境复制一条平台渠道，选择 `ollama` 或 `advanced_custom`。使用服务根地址，例如 `https://models.example.net/tenant/v1`。请求发往同前缀的 `/tenant/api/chat`。不得携带自定义出站路径、请求转发规则或额外查询参数。转换器继续受高级渠道地址及拨号策略约束。
2. 模型映射应填写服务实际返回的模型全名，包括可能存在的标签。外部响应只使用调用方的公开模型名。兼容模型列表可用于发现模型，不为原生 Chat、Responses 或其他协议签发能力证明。
3. 用一条普通请求和一条流式请求验证选路、内容、用量与账本，再验证失败样本。使用测试密钥和独立上游，勿复用业务数据。代码入口见 [出站投影](../../core/internal/relay/ollama_request.go) 与 [响应转换](../../core/internal/relay/ollama_result.go)。
4. 回退时停止把新请求分配给该渠道，等待已派发流结束。恢复原转换器、地址和配置版本，再核对兼容路径。不会改变数据库结构。若上游仅提供原生协议，回退时保留渠道禁用状态。

## 已实现范围

| 输入与结果 | 处理 |
| --- | --- |
| 生成参数 | 支持单选择、采样温度、核采样、非负种子、停止串和单个最大输出参数。输出上限映射为 `options.num_predict`。 |
| 消息 | system、user、assistant、tool。保留单段文本、用户内联 PNG、JPEG、WebP 和助理的独立思考内容。不读取远程图像。 |
| 工具 | 允许自动选择、对象参数和有序工具历史。按调用 ID 配对，通过名称与顺序承载。只接受声明过的函数，参数保留整数精度。网关不执行工具。 |
| 响应 | 同步单个 JSON，流式逐行 NDJSON，原始单条最多 1 MiB。核对模型、角色、结束原因和用量。输出 OpenAI 形态，思考与普通文本分开。 |
| 失败 | 不支持的请求在选路或派发前拦截。上游错误、格式错误、空结束和提前断开不生成成功终止。提交后失败只发统一错误，保留已交付事实。 |
| 统计 | 区分未报告、只报告一侧和显式零。两侧齐全才提供总数。关闭流式对外用量不取消内部核算。复用现有缺量估算、结算与交付状态。 |

严格结构化输出、强制工具选择、多选择、混排文本与图像、远程图片、带状态的 Responses 和未经投影的字段均超出本转换器范围。真实模型是否遵循工具选择和采样参数仍需在独立的实际模型环境抽检。

## 验证

在一次性 PostgreSQL 实例和测试 Caddy 可用的情况下，从仓库根目录执行以下命令，检查新分支和既有高级渠道回归。若没有独立测试实例，不要用开发库或生产库补位。

```sh
LAIAI_TEST_CADDY=1 go test -tags=sonic -race -count=1 \
  -run '^Test(E05Ollama|AdvancedCustom)' ./core/internal/relay ./core/internal/server
```

三方同输入回放见 [驱动对照说明](../../scripts/relay-conformance/drivers/README.md)。区分原生路径与兼容路径，合计厂商时去重。

## 上游合同

请求和响应夹具取自 [Chat](https://docs.ollama.com/api/chat)。适配范围参照 [流式传输](https://docs.ollama.com/api/streaming)、[错误行为](https://docs.ollama.com/api/errors)、[流式思考和工具](https://docs.ollama.com/capabilities/streaming)、[工具历史](https://docs.ollama.com/capabilities/tool-calling)、[视觉输入](https://docs.ollama.com/capabilities/vision) 和 [生成参数](https://docs.ollama.com/modelfile)。
