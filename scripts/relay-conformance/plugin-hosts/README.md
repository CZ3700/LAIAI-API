# E05 / G2 插件宿主协议对照

这组对照回答某个插件指定的模型能否通过标准入口提交到对应厂商、产生正确任务并让客户端取回结果。固定 11 个插件、66 个方法级操作。按 JSON、multipart、同步、流式、后台模式展开为 100 个样本。每个样本先发一次无鉴权请求，再发一次携带测试凭证的请求。

## 运行和复算

在仓库根目录运行。使用预先建好的独立 PostgreSQL 测试实例与本地 Git 参考库。只接受 `LAIAI_PG_TEST_DSN` 形如 `postgres://tester@/postgres?host=/tmp/laiai-relay-test.ABC123&port=5432&sslmode=disable` 的无密码本地套接字。采集会创建、清理测试 schema。禁止传生产连接、真实密钥或外部厂商地址。测试使用已缓存的 Go 依赖、Node、Python 3、支持 mpeg4 的 ffmpeg 及仓库的 testredis 夹具。编译器按项目要求配置，Go 包并行度为 1。

```sh
P=scripts/relay-conformance/plugin-hosts
# NEW_API 指向本地参考库，OUT 是工作树外尚不存在的目录
(cd "$P" && python3 -B -m unittest -v test_run.py)
GOMAXPROCS=2 GOPROXY=off go test -p 1 -race -tags=sonic -count=1 \
  -run '^TestPluginHostContractControls$' ./core/internal/server
python3 -B "$P/run.py" --new-api "$NEW_API" --out "$OUT"
python3 -B "$P/run.py" --new-api "$NEW_API" --out "$OUT" --verify

# ENABLED_OUT 指向另一个全新目录
python3 -B "$P/run.py" --profile enabled --new-api "$NEW_API" --out "$ENABLED_OUT"
python3 -B "$P/run.py" --profile enabled --new-api "$NEW_API" --out "$ENABLED_OUT" --verify
```

`run.py` 自行启动限范围的 `TestE05PluginHostContracts`。直接运行此 Go 测试且未提供夹具时会跳过，采集器拒绝跳过或缺项。用 `--ffmpeg` 指定版本相同的本地二进制可避免编码器差异。复算只读归档和本地参考库，无需数据库或网关。

## 两端边界

- `host-protocols.tsv` 来自 E05 合并清单，按整文件 SHA-256 锁定，改行、删行、重复和改序均拒判。参考端从 Git 提交 `0143253591179419b6a1a374ee8e350018dd6c66` 读取 11 份 `plugins/tasks/*/plugin.js`，仅在 Node 内执行固定模块。59 个提交样本运行 `decodeRequest` 与 `buildSubmitRequest`。Responses 另查成功任务的 `renderFinal`、`renderEvents`，图片查 `render`。视频公开对象对照该提交的 `controller/relay_task_plugin_test.go` 与 `relay/channel/task/jsplugin/adaptor.go`。未启动完整 New API，未验证它的实际 HTTP、计费、调度和事件传输。
- 候选端经回环 HTTP 进入真实 Gin 网关。每个插件独立建立 PostgreSQL schema、渠道和模型授权，沿用媒体测试的组织、工作流、独立数据库连接与 Redis。Google 与 Vertex 同名模型分别测。额外启用 xAI 视频授权及 Sora 无文件 multipart 能力。图片设定厂商转发规则，两个入口都指向插件指定的提交路径。即梦使用参考插件的 New API 上游兼容模式，仅验证该模式。所有私网放行仅存在于临时测试库。
- 具体模型见 `run.py` 中的 `MODELS` 与 `IMAGE`。文本是 `a sunset`，视频 multipart 只含 model 和 prompt。编辑增加同一张 1×1 PNG，JSON 用数据 URI，multipart 用文件。Responses 使用 input 和相应的 stream 或 background 标志。每个插件只覆盖固定模型和最小正例，未覆盖该插件的所有输入或动作。
- 回环上游检查厂商路径、方法、凭证、模型与提示词结构，按厂商格式返回合成任务或图片。视频还核对轮询、归属、唯一终态、受理步骤、产物与账本。默认组的图片成功样本由测试客户端跟随夹具 URL 取回 PNG。授权组改查服务端取件与客户端收到的内联图片。标准视频 GET 必须取回与本地生成且已解码的 MP4 逐字节一致的内容，HEAD 要求媒体头和空正文。未调用外网，不能据此断言生产厂商会接受同样的请求。
- 仅归档受限测试事件及合成向量。提交 JSON 去除动态 safety_identifier 再做规范化摘要。复算从插件提交体和已核实的候选默认值重建完整摘要。Sora 纯字段 multipart 独立校验字段。动作里的 `@id` 代替本地模拟任务号。未知请求差异或无法解释的状态会中止复算。

## 默认基线判读

`matrix.tsv` 保留 66 项与各模式结论，`variants.tsv` 展开 100 项，列出驱动、模型、参考提交路径、候选实际动作、HTTP、扣款与判据。一个模式可交付时该操作最多评为「条件支持」，每个失败模式仍单列。已明确观察到误投、错误转换或前置拒绝时记「未支持」。缺少有效前置回执只能记「未测」。

以 `67a6964` 上的业务实现和本组显式测试配置为基线，39 项条件支持、16 项未支持、11 项未测。100 个样本依次为 40、49、11。此结果不代表通过完整宿主兼容验收。

| 入口 | 实际结果和限制 |
| --- | --- |
| Responses 创建 | 11 个后台请求和 Vertex 的同步、流式请求均在派发前返回 400。其余 20 个同步或流式请求误投 Chat，模拟上游拒收。 |
| Responses 查询 | 没有创建回执，11 次未知 ID 返回 404，只能说明负例成立。 |
| 视频创建 | 8 家 JSON 完成，Sora 另通过纯字段 multipart。客户端拿到 video.generation 与 task_id，参考要求 video 且无 task_id。其他厂商的 multipart 未派发，参见 `core/internal/task/video_actions.go` 的 prepareVideoAction。 |
| xAI 和 Vertex 视频 | 标准创建返回 422 和 502，均无厂商提交。参见 `core/internal/task/xai_video.go` 的 planXAI 与 `google_video.go` 的 googleVideoAdapter 对原生入口的校验。各另走一次原生创建作查询、下载的前置，绝不回填标准创建成绩。 |
| 视频查询与内容 | 10 家均可用既有任务查询和取件。xAI 返回厂商 done 结构，其他返回旧视频对象。Vertex 按流取件且未声明长度。 |
| 图片 | 豆包生成可取回图片。阿里生成请求匹配，厂商返回 output.choices 后网关报 502。两种编辑编码均未通过，阿里缺少 input.messages 图文块，豆包被重写为 edits 路径，见 `core/internal/relay/images_edit.go`。 |

`events.jsonl` 含 Go 测试边界事件、100 个正向观测、100 个无鉴权控制和 2 个原生前置。其余归档为 `vectors.json`、`reference.json`、清单副本和 `summary.json`。复算重跑固定插件钩子、生成视频、检查事件顺序和归属、重建两张表及各文件摘要，并在内存中注入 11 次破坏以验证拒判。随包摘要能发现内容不一致，无法证明采集主机身份，候选提交与工作树状态取自采集时的记录。正式留证应选干净工作树并另外登记提交和归档摘要。

## 显式授权组

`--profile enabled` 与基线逐字复用同一份 `vectors.json`。独立生成 `bindings.json`，按插件拆为 11 套 `LAIAI_MEDIA_HOSTS` 规则。测试通过服务器现有 `enableHostMedia` 调用 `task.ParseMediaHosts`，将结果注入该插件网关实例。Suno 只分配 responses，其他十家同时分配 responses 和 video。阿里、豆包另按图片模型独立分配 image_generate 和 image_edit。Google 与 Vertex 使用各自的配置和物理渠道。仅校验解析和网关行为，未运行生产进程或修改系统环境。

- 不再借用原生任务。每个插件按图片、Responses、视频顺序运行，每类先提交再查询和下载。后台回执先于独立视频任务完成查询。所有 100 个样本都有无密钥控制，另用 11 枚同组织其他密钥验证真实后台回执不可读取。成功提交恰好结算一次，所有查询、下载和拒绝样本不得新增扣款。
- 同步请求在独立连接观察到已受理的持久任务后启动 worker。流式请求必须先从回环套接字读完 created、in_progress 两个事件才启动 worker。校验事件名、连续序号、消息与内容索引、文本增量、结束内容及终态一致。后台 POST 必须先返回排队或处理中状态，再由 worker 推到终态，用原密钥和原回执 GET。所有模式都核对 `resp_media_` 与本地任务、厂商、组织、模型及产物归属。
- 对实际文本里的每个受控路径，先验证无密钥拒绝，再用原密钥下载，逐字节核验 MP4。Vidu 夹具含两个主视频。第二份增加 ISO BMFF 的 free box，解码帧不变，文件摘要不同，交换两个产物将拒判。Suno 逐字核验测试文本。视频 JSON 和纯字段表单分别核验提交与终态，标准 GET、HEAD 使用最后一次表单回执。Google 原生任务使用同源 REST 文件下载，Google 与 Vertex 的流式取件可无长度，HEAD 仍需正确媒体头和空正文。
- 参考端额外执行 `buildQueryRequest`，将厂商任务号替换为 `@id` 后校验提交及轮询方法、路径。媒体取件和必要的补充请求另按固定厂商夹具检查。Google 与 Vertex 的长操作号只在内存通过 UTF-8 base64url 助手传递。图片 multipart 的 `__fileRef` 仅接受本样本的 upload、dataUrl、PNG、足够的字节上限，物化为实际文件后比较。豆包单图数组与单个字符串只有在精确指向同一张 PNG 时才视为语义匹配，形状差异仍保留。
- 回环图片来源属于私网。授权组必须先向正确厂商提交一次，再由网关无凭证 GET 一次 `/frame.png`。取件请求只允许标准 HTTP 传输头，归档 `image_fetch` 中保留头名称、实际写出字节数和内容摘要。测试客户端不得自行下载。响应顶层只含 created 和 data，唯一图片项只能含 `b64_json`，即使 URL 字段为 null 也拒绝。客户端严格解码标准 Base64 和 PNG，校验尺寸、完整字节与上游摘要。生成输出为 67 字节，编辑输出为另一张 68 字节的 1×1 PNG，不能回显上传图充当编辑结果。参考插件渲染为 URL，这一交付形式差异单独列出。未覆盖公网直返地址。
- `variants.tsv` 分别列出提交值差异、JSON 结构、原始请求体摘要、响应字段差异、输出呈现与交付。候选原始字节与物化后的参考规范 JSON 比较。该参考是固定插件描述符按键排序、无额外空格序列化后的字节，不能代表完整 New API 进程发送的原始报文。规范提交摘要还会去除候选动态 safety_identifier。只记录受限标量、夹具占位及摘要，不归档原始网关报文。响应仅比较参考钩子实际提供的层级，视频使用参考宿主保证的公开字段集合。额外字段可能由不同宿主补充。
- 授权组仅在每项派发、结果形状、实取和结算都通过后出表。未知变化拒判。不将 200、排队状态或相同路由单独计作成功。全部通过的 66 个操作仍评为「条件支持」，条件包括上述精确授权、模型、输入、受控上游及运行边界。缺少完整参考网关和真实厂商双端实测，不能由此推导生产等价或全量兼容。配置组对真实记录做 25 次内存破坏，覆盖其他密钥、流式终态、厂商、文本、媒体数量与次序、图片提交与取件授权、缺失下载、私网 URL、字节篡改及上传图回显。

### 2baed08 业务实现的配置组对照

59 份上游提交中，26 份原始字节与物化后的规范参考 JSON 一致，31 份 JSON 结构一致。下表仅描述固定请求的实际差异，不能推断其他模型和参数的行为。

| 厂商与样本 | 参考插件和候选网关之间的差异 |
| --- | --- |
| 海螺、即梦、可灵、Suno、xAI 和阿里图片，共 26 份 | 规范提交体一致。阿里图片客户端结果省略插件 metadata，图片交付按上文处理。 |
| Vidu，5 份 | 结构相同，时长均为 5 秒，分辨率从参考的 720p 变为 540p。 |
| 阿里 Wan，5 份 | 时长均为 5 秒。参考带有 size=1920*1080 和 prompt_extend=true，候选发送 resolution=720P。 |
| 豆包视频，5 份 | 候选额外指定过期秒数 3600 和分辨率 720p。 |
| 豆包图片，3 份 | 候选额外指定 size=2k。表单编辑另有单图数组与字符串的形状差异。 |
| Google、Vertex，各 5 份 | 候选均额外指定时长 8 秒。Google 还把生成数量字段从 numberOfVideos 改为 sampleCount。 |
| Sora，5 份 | 候选额外指定 4 秒和 720x1280。 |

Responses 参考钩子常用 video 标签，Vertex 给出原生取件提示，Vidu 仅展示第一个视频。候选在 message 增加平台 id 并返回一条或多条可鉴权取件的路径。Suno 返回授权文本。各项差异以当前采集生成的表为准。
