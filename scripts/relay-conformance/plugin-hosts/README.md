# E05 / G2 插件宿主协议基线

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
```

`run.py` 自行启动限范围的 `TestE05PluginHostContracts`。直接运行此 Go 测试且未提供夹具时会跳过，采集器拒绝跳过或缺项。用 `--ffmpeg` 指定版本相同的本地二进制可避免编码器差异。复算只读归档和本地参考库，无需数据库或网关。

## 两端边界

- `host-protocols.tsv` 来自 E05 合并清单，按整文件 SHA-256 锁定，改行、删行、重复和改序均拒判。参考端从 Git 提交 `0143253591179419b6a1a374ee8e350018dd6c66` 读取 11 份 `plugins/tasks/*/plugin.js`，仅在 Node 内执行固定模块。59 个提交样本运行 `decodeRequest` 与 `buildSubmitRequest`。Responses 另查成功任务的 `renderFinal`、`renderEvents`，图片查 `render`。视频公开对象对照该提交的 `controller/relay_task_plugin_test.go` 与 `relay/channel/task/jsplugin/adaptor.go`。未启动完整 New API，未验证它的实际 HTTP、计费、调度和事件传输。
- 候选端经回环 HTTP 进入真实 Gin 网关。每个插件独立建立 PostgreSQL schema、渠道和模型授权，沿用媒体测试的组织、工作流、独立数据库连接与 Redis。Google 与 Vertex 同名模型分别测。额外启用 xAI 视频授权及 Sora 无文件 multipart 能力。图片设定厂商转发规则，两个入口都指向插件指定的提交路径。即梦使用参考插件的 New API 上游兼容模式，仅验证该模式。所有私网放行仅存在于临时测试库。
- 具体模型见 `run.py` 中的 `MODELS` 与 `IMAGE`。文本是 `a sunset`，视频 multipart 只含 model 和 prompt。编辑增加同一张 1×1 PNG，JSON 用数据 URI，multipart 用文件。Responses 使用 input 和相应的 stream 或 background 标志。每个插件只覆盖固定模型和最小正例，未覆盖该插件的所有输入或动作。
- 回环上游检查厂商路径、方法、凭证、模型与提示词结构，按厂商格式返回合成任务或图片。视频还核对轮询、归属、唯一终态、受理步骤、产物与账本。客户端检查真实返回的图片 URL 并解码 PNG，通过标准视频 GET 取回与本地生成且已解码的 MP4 逐字节一致的内容，HEAD 要求媒体头和空正文。未调用外网，不能据此断言生产厂商会接受同样的请求。
- 仅归档受限测试事件及合成向量。提交 JSON 去除动态 safety_identifier 再做规范化摘要。复算从插件提交体和已核实的候选默认值重建完整摘要。Sora 纯字段 multipart 独立校验字段。动作里的 `@id` 代替本地模拟任务号。未知请求差异或无法解释的状态会中止复算。

## 判读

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

## 追加配置组

基线不设置媒体宿主桥。新配置应保持同一清单和输入，在 `pluginHostSetup` 为测试网关注入独立配置，单独采集。按配置组另列预期派发、公开对象、轮询和事件序列。标准创建成功后应持其回执查询，不再补原生前置。新成功路径需新增对应结果和账本断言，禁止直接把通用 200 放行。基线对未知变化一律拒判。
