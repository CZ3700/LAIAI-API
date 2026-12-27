# E05 阿里百炼原生入口

本清单按 New API `0143253` 的原生任务入口核对。仅在本地用模拟上游验证协议和账本。未接入真实百炼项目，模型名出现在清单中不代表该账号已获授权。

## 开关与路径

在 `gateway` 或 `all` 上显式配置 `LAIAI_VENDOR_INGRESS=alibaba`。允许的渠道为 `dashscope`、`ali`、`wan`。维持已有组织、模型、密钥、渠道、凭证和价格权限。新增异步创建要求组织和模型已启用 `media.workflow` v2。控制面不提供这些接口。

以下 7 项都接受空前缀、`/ali`、`/alibaba` 三种地址，共 21 条。创建路径以 `POST /api/v1/services/aigc/` 开头，查询为 `GET /api/v1/tasks/{平台任务号}`。

| 路径后缀 | 请求和响应 |
| --- | --- |
| `video-generation/video-synthesis` | 异步视频，接受 `input.prompt`、`input.media` 和 `parameters` |
| `image2video/video-synthesis` | 原生图生视频，保持该上游服务路径 |
| `image-generation/generation` | 异步生图，查询返回 `output.choices` |
| `text2image/image-synthesis` | 经典文生图，查询返回 `output.results` |
| `image2image/image-synthesis` | 编辑请求支持 `input.images` 及 `input.function`、`input.base_image_url`、`input.mask_image_url` 两种形式 |
| `multimodal-generation/generation` | 默认同步。开启兼容入口且明确传入单个 `X-DashScope-Async: enable` 时，才转到 `image-generation/generation` 异步提交 |
| `GET /api/v1/tasks/{平台任务号}` | 查询已入库的状态，使用平台任务号和当前调用方权限 |

关闭开关时保留无前缀的视频创建、任务查询和原同步图片处理器。开启后，原来的无前缀同步入口仍按已有配置选路，旧 OpenAI 图片格式继续有效。若需要无前缀原生同步和 SSE，须将对应百炼渠道的 `dashscope_image` 规则显式指向 `/api/v1/services/aigc/multimodal-generation/generation`。带前缀的同步入口在没有转发规则时可直接使用原生路径。客户端查询参数不改变目标，渠道模型映射只替换模型名。原生请求保留嵌套内容、顺序和大整数，客户回调由平台处理。

原生服务会去除渠道地址尾部的 `/compatible-mode/v1`，保留反向代理前缀。异步上游创建使用 `X-DashScope-Async: enable`，查询不带该请求头。图文混排在 `parameters.enable_interleave=true` 和 `X-DashScope-Sse: enable` 同时存在时使用 SSE。仅设置请求体的 `stream` 不会自动添加请求头。收到上游 JSON 回退时仍按同步图片处理。流式结果以 `finish_reason=stop` 作为完成标记，提前断流或超出张数会发出脱敏错误事件，保留已交付图片的计费。

## 回执与结算

- 幂等请求按模型、操作和请求内容区分。相同原生操作的前缀可以互换。原视频入口切换开关后仍能重放同一请求。受理不明确时返回 HTTP 202 和 `phase=confirming`，保留预留款。已确定的参数拒绝返回 400 并退还预留。
- 带前缀的查询只允许本组织、当前密钥或已明确授权的共享读取者、获准模型及匹配原始厂商。无权读取的任务返回 404。原有无前缀查询仍为多协议共享入口。开启入口后创建的 v1 视频，通过旧版 OpenAI、Ark、Vidu 或原生协议查询均仅返回 `/v1/videos/{平台任务号}/content` 鉴权地址。
- 异步任务固定提交时的渠道和计价快照。图文顺序和私有产物引用加密保存，查询、重放和平台回调使用 `/v1/tasks/{平台任务号}/artifacts/{序号}/content`。关闭产物 API 时按原有回退策略仅给首个产物的鉴权下载地址。同步结果保留公开 HTTP(S) 图片地址，带查询串或片段的地址经受控客户端读取、校验后转换为内联图片。不会转发客户或渠道凭证。单张下载上限 32 MiB，单个 JSON 结果上限 64 MiB。
- 图片只接受对应按次或按图规则及 `image_usd` 静态价。按 `parameters.n`、混排的 `max_images` 或组图上限预留，再按实际返回的图片数结算。过滤失败项和文字不计张数。未传张数时，混排预留 5 张，组图预留 12 张，映射后的 Wan 2.7 Image、Qwen Image、Z-Image 普通模式预留 1 张，其余普通模式保守预留 4 张。上游计数和交付张数冲突时以成功交付为准。
- 视频沿用原有 token、按次、按时长规则及静态价。原生分辨率或文生视频的标准像素尺寸用于判档，不向上游添加推导字段。显式启用后创建的原生视频若绑定时长规则，采用供应商回报的可信秒数，缺失时回退请求估算，最终捕获金额仍受预留上限约束。
- 模型和原生路径的可用性最终取决于实际授权及上游能力。只交付视频及有可验证图片的图像结果。文本专用结果、任意自定义回调字段和未列明的供应商扩展响应不在本地验收范围内。

## 本地复验与回退

使用隔离的本地 PostgreSQL 测试库，通过 `LAIAI_PG_TEST_DSN` 传入测试连接，并确保本机可执行 Caddy。测试按用例新建 schema，经正式迁移建表。以下命令在仓库根目录运行。

```sh
LAIAI_TEST_CADDY=1 go test -tags=sonic -count=1 -race -timeout=20m \
  -run '^Test(E05Vendor|Ali|M01Admission|M04Transitions|M05BillingSnapshot|M06Artifacts|M10Native|Images|ImageEdit|E06MediaDelivery|Replicate)' \
  ./core/internal/server ./core/internal/task ./core/internal/relay
```

`TestE05VendorAlibabaImageInventory` 使用清单中的 32 个图像模型名、36 组模型与服务组合，覆盖万相、千问及 Z-Image 的本地协议路由。独立用例核对三种前缀、直连与真实 Caddy、鉴权失败、无能力时零外发、上游错误、跨密钥隔离、签名回调和账本。此验证没有调用真实厂商。

回退时先把存量客户端的查询地址切到无前缀 `GET /api/v1/tasks/{平台任务号}`，再移除 `alibaba` 开关。保留能识别新图片任务的 worker、原始渠道、凭证与解密配置，直至已受理任务和回调完成。关闭入口不会撤销既有任务。

协议参考[万相视频](https://help.aliyun.com/zh/model-studio/wan3-video-generation-api-reference)、[文生视频尺寸](https://help.aliyun.com/zh/model-studio/legacy-wan-text-to-video-api-reference)、[万相 2.6 图文混排](https://help.aliyun.com/zh/model-studio/wan-image-generation-api-reference)、[万相 2.7 组图](https://help.aliyun.com/zh/model-studio/wan-image-generation-and-editing-api-reference)和[千问图片](https://help.aliyun.com/en/model-studio/qwen-image-generation-and-editing-api-reference)。
