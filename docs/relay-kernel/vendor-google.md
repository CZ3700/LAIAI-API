# E05 Google 与 Vertex AI 视频长任务

`LAIAI_VENDOR_INGRESS` 中的 `google` 和 `vertex-ai` 独立启用，默认关闭。仅在 gateway 和 all 上生效。以下是本地协议与计量验证范围。Google 已[公告 Gemini API 下线 Veo 3.1 Preview](https://aistudio.google.com/docs/video)，保留历史协议供已授权的兼容端点使用。Vertex 的[视频任务示例](https://docs.cloud.google.com/gemini/platform/models/video/generate-videos-from-references)列出提交和查询资源。没有使用真实服务账号、厂商 API 或生产数据验收。

## 路径和请求

| 开关 | 可选前缀 | 方法与路径 | 实际渠道 |
|---|---|---|---|
| `google` | `/google` | `POST /v1beta/models/{model}:predictLongRunning` | `veo` |
| `google` | `/google` | `GET /v1beta/models/{model}/operations/{task}` | `veo` |
| `vertex-ai` | `/vertex-ai` | `POST /{version}/projects/{project}/locations/{location}/publishers/google/models/{model}:predictLongRunning` | `vertex` |
| `vertex-ai` | `/vertex-ai` | `POST /{version}/projects/{project}/locations/{location}/publishers/google/models/{model}:fetchPredictOperation` | `vertex` |

Vertex 接受 `v1` 和 `v1beta1`。迁移表的八行包含 Google 的两种路径各两个前缀选项，以及 Vertex 的两种版本各两个前缀选项。每条 Vertex 路径均按冒号后的方法分流。已存在的 Gemini POST 通配路由只有在显式启用 Google 且精确命中单段模型的创建方法时才转到视频任务。普通 Gemini 和关闭时的并发分类、追踪与处理器保持原行为。

凭据为平台密钥，可放在 `Authorization: Bearer …` 或 `X-Goog-Api-Key`。仍接受现有 `key` 查询参数，建议优先使用请求头。POST 使用 JSON，上限 10 MiB。文生视频示例使用单个实例。

```json
{
  "instances": [{"prompt": "湖面上移动的云影"}],
  "parameters": {
    "durationSeconds": 6,
    "resolution": "1080p",
    "aspectRatio": "16:9",
    "sampleCount": 1
  }
}
```

- `instances` 只接受一个对象。提供非空 `prompt`、首帧 `image` 或两者。Google 首帧使用 `image.inlineData.{mimeType,data}`，Vertex 使用 `image.{mimeType,bytesBase64Encoded}`。仅接受 JPEG 或 PNG 声明和标准 Base64。
- 时长为 4、6 或 8 秒，省略时按 8 秒发送并预留。产物数固定为 1。分辨率支持 `720p`、`1080p`、`4k`，宽高比支持 `16:9` 和 `9:16`。
- 可选参数包括布尔值 `generateAudio`、`enhancePrompt`，字符串 `negativePrompt`、`personGeneration`、`resizeMode` 和无符号 32 位整数 `seed`。具体组合仍受上游模型限制。不接受自选存储桶、外部文件地址、回调、额外样本、尾帧、参考图或未识别字段。

创建返回 `{"name":"models/{model}/operations/{task}"}` 或含客户项目及地区的 Vertex 名称。Google 使用该名称拼接 GET 路径。Vertex 查询体只传 `{"operationName":"<创建返回的完整 name>"}`。查询按原组织、创建密钥、公开模型、厂商、客户项目和地区读取本地任务，未匹配时返回 404。查询不触发上游轮询。未完成时只返回名称，终态包含 `done: true` 和 `response` 或脱敏的 `error`。

## 选路与交付

- 先按准入范围筛选实际子渠道及其物理 `veo-*` 映射，再应用优先级和权重。显式配置 `cloud_capabilities` 时，受限的物理模型须包含 `video`。不兼容的模型、转发覆盖或跨厂商候选不能代发。这两种任务只使用平台渠道，沿用现有 BYOK 白名单。禁止从请求取得上游地址。
- Google 使用渠道的 `X-Goog-Api-Key`。Vertex 由渠道的 `region|<service-account-json>` 确定实际项目和区域，使用 OAuth 和 `X-Goog-User-Project` 访问 v1，复用 [P11](P11-cloud.md) 的凭据校验。客户项目（可为 `-`）和地区仅标识客户侧操作。认证材料、客户请求头、上游操作名与错误正文均不会转给另一方。
- 后台轮询只使用已固定的账号、端点、物理模型和操作名，不跟随操作跳转。Google 从 `response.generateVideoResponse.generatedSamples[0].video.uri` 读取同源文件路径，丢弃上游查询凭据。Vertex 仅接受 `response.videos[0]` 内可解码的 MP4 或 WebM，单次 JSON 回包上限 64 MiB 和 4096 个值。单独的 MIME 声明或 GCS 引用无法触发成功结算。
- 结果 URI 指向平台 `GET /v1/video/generations/{task}/content`，需要再次鉴权。Google 文件流只接受视频类型。Vertex 保存操作名、媒体类型和摘要，下载时再次按原身份读取该操作，验证同一内容后流式解码。媒体字节不写入任务行。重新读取失败、内容变化或引用失效会使下载失败，已完成的计量保持不变。

## 计量、回退与复验

复用 Veo 现有计量。公开模型决定价格，物理模型决定 4K 倍率。夹具单价为每百万计量单位 10，6 秒 1080p 预留并结算 60，8 秒 4K 的 `veo-3.1-generate-001` 按 1.5 倍结算 120。同步参数拒绝、已确认的失败和超时释放预留。创建回包无法确认、操作名不匹配或状态矛盾时不会重复提交或提前结算。v2 的同请求幂等重试复用原任务，改变客户项目会发生冲突。

这两种原生操作没有已验证的上游取消回执。通过平台接口取消已派发的任务时，v2 保持待确认，旧工作流返回 409。两者均保留冻结，收到成功回执后仍按实际任务结算。

仅停用指定版本的新建操作时，在现有 `media.workflow.disabled_adapters` 列表中加入 `veo/predictLongRunning/google-v1beta` 或 `vertex/predictLongRunning/vertex-v1`。关闭整个厂商入口前，先让客户切回平台任务查询。独立 worker 仍按原账号和原协议收尾。通用开关见 [E05 入口与回退](vendor-ingress.md)。

在隔离的本地测试库和可执行的 Caddy 环境中运行。测试同时覆盖直连网关、实际反向代理、独立管理服务、模拟 OAuth、旧版与新版任务账本。

```sh
LAIAI_TEST_CADDY=1 go test -tags=sonic -race -count=1 \
  -run '^Test(E05VendorGoogle|Veo|P09GenerateContent|P09SharedInflight|P11Vertex|ManagedVertex|M06Artifacts|CredentialTaskContinuationRejectsTargetDrift)' \
  ./core/internal/server ./core/internal/task ./core/internal/relay
```
