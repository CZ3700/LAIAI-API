# G2 媒体网关补充对照

目标是让插件的静态声明、模拟源实收、实际网关、客户端交付可以分开核验。使用 [原 31 项媒体对照](README.md) 的两套构建、系统过载监测、临时 PostgreSQL 与 Redis、真实 Gin 中间件和进程隔离。本组不改原 31 项的分母，不重复计入聊天渠道清单。参考版本为 [New API rc.53](https://github.com/QuantumNous/new-api/tree/0143253591179419b6a1a374ee8e350018dd6c66)。

## 复跑

先按原说明准备已缓存的工具和两个干净仓库。两个输出目录须不存在。回环源不读取产品名称，客户端不自动重试，不跟随重定向。测试过程只使用合成密钥和内容，禁用真实服务。

```sh
M=scripts/relay-conformance/media-comparison
export GOMAXPROCS=2 GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local
python3 -B -m unittest discover -s "$M"
for run in video_compare replicate_compare
do
  python3 -B "$M/$run.py" "$OUT/$run" --new-api "$NEW_API" --pg-bin "$PG_BIN" \
    --redis "$REDIS_SERVER" --ffmpeg "$FFMPEG"
  python3 -B "$M/$run.py" "$OUT/$run" --verify
done
```

`observations.json` 保留输入版本、硬件环境摘要、计划摘要、文件指纹、脱敏步骤和结果。`summary.json` 和 `matrix.tsv` 可离线复算。默认退出 0 表示证据格式与复算通过。附加 `--fail-on-difference` 时，任一产品存在差异或缺失观测即退出 2。未知受理另列。复核须使用生成证据的测试工具版本。

## 视频任务

本组从 [插件宿主登记表](../plugin-hosts/host-protocols.tsv) 中选择下列八个支持 `POST /v1/videos` 的插件。每种插件使用一个明确的渠道类型、一个模型和一个授权调用方。测试申请的是纯文本单产物生成。两端都启用 Redis，使用原有重试上限。候选为测试组织启用 v2，模型精确绑定 `video`，Sora 另授权无引用表单生成，xAI 另授权 JSON 无引用生成。参考端执行内置插件注册和实际轮询。每个产品、每个渠道使用独立数据库，交替安排哪个产品先跑。

| 参考编号 | 插件 | 模型 | 特别核对 |
| --- | --- | --- | --- |
| 17 | Alibaba | `wan2.6-t2v` | 输入对象与任务查询路径 |
| 35 | Hailuo | `MiniMax-Hailuo-2.3` | 文件号的额外解析请求 |
| 48 | xAI | `grok-imagine-video` | 请求号与视频取件 |
| 50 | Kling | `kling-v2-6` | 文生视频路径与模型名 |
| 51 | Jimeng | `jimeng_vgfm_t2v_l20` | POST 查询中的请求键和任务号 |
| 52 | Vidu | `viduq2` | 提交与查询的 Token 认证 |
| 54 | Doubao | `doubao-seedance-1-0-pro-250528` | 文本内容块和方舟查询路径 |
| 55 | Sora | `sora-2` | 原渠道认证下载 |

每种插件直连 6 个上游场景，每端各测 8 个工作流。测试只核对约定文本、模型、目标、授权、任务归属、顺序和交付语义。不同厂商的可选默认值及全部原始参数是否相同，另见[插件宿主差异](../plugin-hosts/README.md)。

| 工作流 | 判据 |
| --- | --- |
| 无凭据、未配置模型 | 分别验证授权和无能力。不能发往上游或新增任务。 |
| 明确拒绝 | 模拟源收到一次合法建单后拒绝，不能留下已交付或待执行的任务。 |
| JSON、表单成功 | 只创建一次。客户任务号、数据库归属、物理渠道和上游号一致，轮询和查询得到完成状态。GET 取件逐字节校验已由 FFmpeg 离线解码的四帧无声测试视频。JSON 另测 HEAD、无密钥和另一组织访问。 |
| 上游异步失败 | 正常受理，再由轮询得到失败，客户查询不可报完成，文件不可取。 |
| 文件过期 | 生成已经完成，模拟存储每次均返回 410。允许直接向客户端报错，也允许按原任务再查询一次产物后重读一次并报错。不得记为已下载。 |
| 受理后断线 | 模拟源已收下建单但没有返回任务号。只准派发一次。要求 202、五秒后的重试提示、`confirming`、`acceptance_unknown` 和有归属的本地待确认记录，计为 `unconfirmed`，不计作交付完成。 |

任务号按两端原有存储格式分别校验。可灵在候选库中必须是 `text2video:上游号`，即梦必须是 `jimeng_vgfm_t2v_l20:上游号`，其余比对完整上游号；模拟源独立校验线上的裸号。过期重取必须逐项重现直连的同任务查询和必要的文件解析（海螺），两次 410 之间禁止重新建单、跨任务访问或多轮刷新。取件客户端若未经过通用 Transport，则比对整个请求的实际写出次数和所有查询的返回码。`file_reads` 单列模拟源文件读取次数，包含 HEAD。

每个步骤核对请求摘要、网关入口、出站尝试、模拟源记录与数据库快照。非 Sora 存储读取不允许携带渠道认证。HEAD 可使用同一产物的 GET 取元数据，不能标为已下载。v2 的终态事件、产物和已读字节是候选自身要额外满足的断言。缺少链路观察、过载或前序任务发生意外改变单列 `unverified`。不补造远端号，不改用原生入口代替标准提交。

海螺轮询成功时已同时保存原 `file_id`，所以过期时也允许按这个文件号直接执行一次 `resolve` 并重读。对应实现见 `core/internal/task/artifacts.go` 的 `refreshArtifact`。`refresh` 一列区分 `poll`、`poll,resolve` 和 `resolve`。前一版 `22948a71` 只认同时查询任务和文件的顺序，对这一个分支报差异，原结果保留。新口径仍要求同一文件号、响应摘要、读写次数和最终失败全部吻合。

## Replicate 单图地址

采用 [Replicate 创建预测说明](https://replicate.com/docs/topics/predictions/create-a-prediction)、[FLUX 1.1 Pro 输入定义](https://replicate.com/black-forest-labs/flux-1.1-pro/api/schema)和[参考适配器](https://github.com/QuantumNous/new-api/blob/0143253591179419b6a1a374ee8e350018dd6c66/relay/channel/replicate/adaptor.go)。参考渠道 56，候选渠道 `replicate`。锁定 `black-forest-labs/flux-1.1-pro`，`response_format=url`，一个输出。允许模拟源把显式默认 `num_outputs=1` 视作一张，不代表真实模型会接收此字段。

- 九个直连控制覆盖平铺、`input`、`extra_fields`、混合、同值重复、仅内层有提示词、处理中返回后轮询、明确拒绝和异步失败。每次核对真实出站路径、认证、等待标志与实际单层输入。处理中须轮询已有预测，不能重建。
- 每端另测无授权、模型未登记、随机种子冲突、内层要求超额张数、扩展字段形状错误和提示词冲突。歧义或未授权不得派发。共计每端 15 个用例。
- 客户端只接受约定 JSON 中唯一的合成 URL。使用 `.invalid` 地址，绝不访问该地址。此处仅证明 URL 的交付，图片内容、编辑、外部地址下载和真实厂商可用性另验。
