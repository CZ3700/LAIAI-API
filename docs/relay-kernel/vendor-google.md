# E05 Google 与 Vertex AI 长任务

`LAIAI_VENDOR_INGRESS` 中的 `google` 与 `vertex-ai` 独立启用，默认关闭。网关按实际渠道匹配。只有服务端持有的渠道身份可以访问上游。本次只验证本地协议及费用，不宣称线上模型可用。Google 已[公告 Gemini API 下线 Veo 3.1 Preview](https://aistudio.google.com/docs/video)。此处保留历史协议供已授权的兼容端点使用。Vertex 的[视频任务示例](https://docs.cloud.google.com/gemini/platform/models/video/generate-videos-from-references)列出提交和查询的资源格式。

| 开关 | 可选前缀 | 入口 | 实际渠道 |
|---|---|---|---|
| `google` | `/google` | `POST /v1beta/models/{model}:predictLongRunning` 和 `GET /v1beta/models/{model}/operations/{task}` | `veo` |
| `vertex-ai` | `/vertex-ai` | `POST /{version}/projects/{project}/locations/{location}/publishers/google/models/{model}:predictLongRunning` 和同路径的 `:fetchPredictOperation` | `vertex` |

Vertex 接受 `v1` 和 `v1beta1`。客户项目（含网关占位符 `-`）和地区只标识客户侧操作，不选择服务账号。服务端从选定渠道的 `region|<service-account-json>` 解析实际项目和区域，使用 OAuth 访问 v1。项目、区域、模型、组织、密钥和厂商都必须与创建的一致。Google 使用渠道的 `X-Goog-Api-Key`。明文密钥、上游操作名、服务账号、带签名的文件地址与上游错误正文不向客户返回。

参阅 [E05 开关与回退](vendor-ingress.md)。关闭创建入口前先让客户切回平台任务查询。独立 worker 按原账户和已固定的任务协议收尾。
