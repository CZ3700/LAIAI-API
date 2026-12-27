# E05 的 MJ 与 Suno 兼容入口

本地实现以 `0143253` 的主机路由和 `sunoapi` 任务插件为协议参照。只移植字段与身份语义。没有真实厂商验收、真实媒体内容或生产开通。

## 准入和回退

- `LAIAI_VENDOR_INGRESS` 中的 `midjourney`、`sunoapi` 分别开放新增路径，默认关闭。网关和一体实例可以注册，管理实例不注册。原有无前缀 MJ 的六个动作和查询保留。
- 新动作使用 `media.workflow` 已开通的组织和模型、已授权的同厂商渠道及既有按次价格。多结果、文本、动作按钮和投递地址按 v2 任务产物加密保存。缺少工作流、渠道、凭据、价格或操作能力时拒绝，不试发。
- 兼容请求绑定平台任务号和原始接入路径。查询走组织、密钥及模型范围。派生操作只允许原密钥引用成功任务，沿用原渠道、子配置、凭据与模式。平台任务号以外的用户输入不能决定上游任务地址。
- 回退时撤下相应开关并重启网关。已提交任务仍由原 worker 按持久化信息完成轮询和结算。查询可回到 `/v1/tasks/:id` 与现有产物接口。

## SunoAPI

- `POST /suno/submit/:action` 接受 MUSIC 或 LYRICS，大小写不敏感。自动选择 `suno_music` 或 `suno_lyrics`，固定大写出站。两者都接受 `prompt` 和布尔 `make_instrumental`，未指定时取 false。MUSIC 也接受 `gpt_description_prompt`、`title`、`tags`、`negative_tags`、`mv`，缺省版本为 `chirp-v3-0`。必须提供非空文本。拒绝客户指定模型、远端引用、回调地址和未知字段。
- `GET /suno/fetch/:task_id` 和 `POST /suno/fetch` 使用平台任务号。批查的 `ids` 最多 30 项，忽略不可见项。查询只读本地任务与产物。文本与标题来自加密产物。音频与封面只呈现平台路径，保留主副顺序，普通响应没有上游任务号或片段 ID。
- 使用 `suno` 渠道，沿用原任务的功能权限和按次估价。每个成功任务只计一次，沿用原有 `per_call_usd`、Suno 约定的每百万输出单价折算或 requests 规则。没有按片段新设价格。提交消息只回显明确的成功短语，重放可能为空。无法证明接收的 POST 返回 202 和平台任务号，不重发。

## Midjourney-proxy

仅支持 `/mj`、`/fast/mj`、`/relax/mj`、`/turbo/mj`。以下均为后缀。带速度的路径提交、后台查询和取种子时向原渠道发送相同前缀。幂等键不能跨速度复用。撤下 `midjourney` 后仅保留旧的无速度入口，旧的未知动作仍按原方言返回业务错误。

| 方法和后缀 | 模型或读取范围 |
| --- | --- |
| POST `/submit/imagine`、`/submit/blend`、`/submit/describe`、`/submit/shorten` | 原 `mj_imagine`、`mj_blend`、`mj_describe`、`mj_shorten`。描述和缩写读取文本产物 |
| POST `/submit/change`、`/submit/modal` | 原 `mj_change`、`mj_modal`。只接受本地成功图片任务的 `taskId` |
| POST `/submit/simple-change` | `content` 为平台任务号、空格和命令。U1 至 U4、V1 至 V4、R 分别用 `mj_upscale`、`mj_variation`、`mj_reroll` |
| POST `/submit/action` | `taskId` 和本地查询返回的 `customId` 必须匹配。上述三种模型外还支持 `mj_low_variation`、`mj_high_variation`、`mj_pan`、`mj_zoom`、`mj_custom_zoom`、`mj_inpaint`。只回送父任务授权的唯一原始按钮 |
| POST `/submit/edits` | `mj_edits` 需要 `prompt` 及 `base64` 或 `taskId` 之一，可带 `maskBase64` |
| POST `/submit/video` | `mj_video` 需要成功图片的 `taskId` 和视频权限。可带 `motion`、`index`、`loop`、`prompt`。只用视频产物确认成功 |
| POST `/insight-face/swap` | `swap_face` 需要 `sourceBase64` 和 `targetBase64` |
| POST `/submit/upload-discord-images` | `mj_upload` 收到 `base64Array`。仅接收同步返回且数量与输入一致的 URL 数组。返回平台 `taskId` 和本平台受鉴权保护的产物路径 |
| GET `/task/:id/fetch`、POST `/task/list-by-condition` | 单查和批查平台任务号。批查最多 30 个。v2 读取本地产物，不为列表发起上游请求 |
| GET `/task/:id/image-seed`、GET `/image/:id` | 读取原任务数字种子、图片。种子使用原任务渠道凭据。图片走受控下载客户端，拒绝过大响应，不将客户或渠道凭据交给文件服务 |

仅使用 `midjourney` 渠道。新动作沿用 `per_call_usd` 或按请求的计费规则。每个成功任务计一次，不按输出个数新增收费，也不根据模式自动改价。批查、单查、种子和下载不新建付费任务。原始按钮只存于加密产物。无原始按钮、非成功父任务、跨组织、跨密钥、跨模式和凭据变更均不能派生。暂不支持用等待交互中的任务作为 modal 来源。

新增入口拒绝自定义取址、未支持字段、与前缀冲突的速度参数和跨厂商转发。通用任务入口同样不能用调用者填写的厂商号续接任务。请求体上限为 10 MiB，新动作上传字段按严格 Base64 验证，单项解码后最多 4 MiB。数组最多 5 项，blend 至少 2 项。同步上传及种子响应最多 64 KiB。图片和封面下载最多 16 MiB，新增音频和视频产物下载分别最多 64 MiB、256 MiB。音视频必须有明确长度，范围请求以完整文件大小为准。同步上传没有厂商任务号，确认、加密产物、扣款和终态在同一事务提交。部分回执、不可判定的失败和不合规地址保持待确认，绝不重投。明确的参数拒绝释放冻结。待确认任务仍占渠道并发。相同幂等键只重放已有平台结果。

## 逐操作回退与异常处理

在现有 `media.workflow.disabled_adapters` 中追加 `midjourney/<action>/mjproxy-v1` 或 `suno/<ACTION>/sunoapi-v1` 即可拒绝相应的新创建。MJ 的动作名为末段小写，换脸使用 `swap`。Suno 的动作名为 `MUSIC` 或 `LYRICS`。关闭扩展操作不改变原有六个无模式动作的开关。回执含冲突的任务号、状态或重复字段时保持待确认。同步上传的第二条产物写入失败也不会部分扣款。检索任务号核对 `task_runs.phase`、`task_steps.confirmation` 和 `ledger_holds`，不得凭未知回执再次投递。

## 本地复验

使用项目测试专用 PostgreSQL 及本机 Caddy。测试只用回环 HTTP 夹具、占位文本、合成标识和无效域名，不生成或下载真实媒体。

```sh
LAIAI_TEST_CADDY=1 go test -tags=sonic -count=1 -race ./core/internal/task ./core/internal/server -run '^Test(E05Creative|E05MJ|E05Suno|MJ|MediaMJ|Suno|M06|TaskSucceededEmptyURLRetries)'
make vet
```
