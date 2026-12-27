# E05 厂商专用入口

额外入口由 `LAIAI_VENDOR_INGRESS` 显式配置，逗号分隔、大小写敏感、禁止通配符和空项。默认空集合。只在 gateway / all 注册。生产保持原配置。回退时移除对应名称并滚动重启网关，原任务由既有 worker 继续按原渠道处理。若仍有使用专有查询地址的客户，先切回规范查询地址再关闭别名。

| 开关 | 额外前缀 | 规范操作 | 允许的实际渠道 |
|---|---|---|---|
| `doubao` | `/doubao` | Ark 原生创建、查询和生成图片 | `volcengine`、`modelark`，视频另含 `atp_video` |
| `vidu` | `/vidu` | `/ent/v2` 四种创建和作品查询 | `vidu` |
| `hailuo` | `/hailuo` | v2 视频生成及按任务号查询 | `minimax_video` |
| `kling` | `/kling` | 带模型路径的三类创建及 `GET /tasks` | `kling_video` |
| `alibaba` | `/ali`、`/alibaba` | DashScope 视频合成、任务查询 | `dashscope`、`ali`、`wan` |

仅静态注册的路径会去掉表中前缀，不接受按客户参数任意重写。创建仍须有该组织和模型的可用渠道、凭据、价格和能力。带前缀的查询仅返回满足原有组织、密钥、模型权限且厂商匹配的任务。v2 使用首次实际派发的厂商，后续步骤切换供应商时不改变查询身份。错误的任务查询返回 404。厂商不同的幂等复用返回冲突，不重新生成。无前缀的原有入口不增加限制。

执行 `LAIAI_TEST_CADDY=1 go test -tags=sonic -count=1 -race ./core/internal/server -run '^TestE05Vendor'`。需要本地 PostgreSQL 测试库和 Caddy。独立管理服务仅允许健康检查通过，任何转发误入直接失败。全前缀未授权不出站、双入口创建和查询、跨服务商隐藏、复用及管理角色隔离分开断言。实际支持的参数及上游能力须分别验证，别名注册本身不能作为协议通过证据。

## 海螺与可灵 v1

- `hailuo` 同时开放有、无 `/hailuo` 前缀的 `POST /v1/video_generation`、`GET /v1/query/video_generation?task_id=…`、`GET /v1/files/retrieve?file_id=…`，以及 `GET /hailuo/v1/query/video_generation/:id`。要求 `hailuo` 渠道。文件号是平台任务号，成功后才可取件。查询只读本地快照。
- `kling` 同时开放有、无 `/kling` 前缀的 `POST /v1/videos/{text2video,image2video}` 与对应 `GET …/:id`。要求 `kling` 渠道。提交以最终模型覆盖 `model_name`，不重复写入 `model`，动作按路径锁定。查询动作必须匹配原任务。原有 `/v1/videos/:id` 和下载入口保持原状。
- 海螺时长与分辨率按最终模型决定，参考 [文生视频](https://platform.minimax.io/docs/api-reference/video-generation-t2v)、[图生视频](https://platform.minimax.io/docs/api-reference/video-generation-i2v) 和 [首尾帧](https://platform.minimax.io/docs/api-reference/video-generation-fl2v)。可灵 v1 仅支持 5 / 10 秒 std 或 pro 的静音任务。新入口不透传客户端回调、外部任务号、未计价音轨及未知选项。仍沿用配置的原有计量规则，没有重新定价。用户要使用平台托管下载，应为对应组织和模型启用 v2 工作流。旧流程沿用原下载地址。
- 新入口遇到明确拒绝时退回预留。相同幂等键重放仍返回 400。缺少可信回执时返回 HTTP 202、原任务号和 `phase=confirming`。应按原任务号查询，避免再次提交。v2 幂等键有效期与原通道一致。未开启的旧端点原始状态码不变。
- `TestE05VideoV1` 使用独立网关、轮询实例和本地合成上游，覆盖两种路径、可灵两种动作、海螺二跳文件获取、查询隐藏、错误、确认中重放和 PostgreSQL 核账。`TestE05VideoFields` 与 `TestE05VideoAck` 验证字段、模型映射后的默认值、矛盾回执和拒绝条件。没有向真实厂商发请求。

## 即梦视频

`jimeng` 开放 `POST /api/common/v3/submit_task_v2` 和 `POST /api/common/v3/get_result_v2`，也支持 `/jimeng` 前缀。前者走媒体创建配额，后者只读本地、走查询容量。原始 `req_key` 用于平台模型授权与幂等身份，客户端使用同一个模型和平台任务号查询。真正发出的 `req_key` 从渠道映射取值，随受理回执持久化，轮询不重新套用新映射。

- `jimeng_video` 沿用 CV 签名接口。`jimeng_gateway` 供另一个兼容网关使用，配置其根地址与独立 Bearer 凭据。两者不按请求参数切换，后者的查询不带 CV 专属的 `req_json`。
- v30 文生、图片首帧、首尾帧、Pro 与 vgfm l20 按物理产品校验。121 和 241 帧分别按 5 与 10 秒计入已有计量参数，l20 限 5 秒。1080 档与 720 档按实际映射选择。交给原生 API 的图片字段、种子、比例和帧数保留，平台补充的计量字段不写进原生请求。接口暂不代办客户指定水印、实时查询参数或回调。
- `TestE05JimengPinnedKey` 覆盖原有通用入口的非默认映射、禁止重读 POST 和独立 worker。`TestE05Jimeng` 同时验证直连和 Caddy、两套认证、创建和取回、请求错误及跨模型隔离。`TestE05JimengProducts` 按请求体逐项核对。全部使用合成凭据和本地上游。

## 别名与拒绝回执

`TestE05VendorVideoMatrix` 逐项对照 Ark 草稿、Vidu 四种动作、海螺 v2 和可灵三种动作。合成请求经直连与 Caddy，同时使用带前缀入口和原入口。服务商不符合时，带前缀入口不会降级到其他服务商。请求成功后由另一实例轮询，逐个比对平台任务号、受控产物和查询密钥。未开启开关时，原入口仍按已有渠道规则选路。

收到明确的上游参数拒绝时，任务服务保留 HTTP 400 和可程序化判断的 `invalid_input`，不向调用方或任务失败字段写入上游原始诊断。发出请求前发现的本地参数错误仍给出具体字段。拒绝凭据、冻结释放及唯一终态通过独立 PostgreSQL 断言核对。没有确认的受理状态仍走原有确认流程。

`TestE05VendorArkImage` 分别覆盖原生渠道地址含 `/api/v3` 及渠道配置 `volcengine_image` 转换的情形。带前缀入口只接受本厂商渠道。存在转发规则时，要求目标路径为 `/api/v3/images/generations`，只允许 Bearer 鉴权或沿用默认值，不允许级联。空交付按错误处理。开关、规则、授权需要分别检查。
