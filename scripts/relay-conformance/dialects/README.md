# 旧版渠道协议的补充对照

同一个厂商的接口会随代际变更。把 [New API 固定版本](https://github.com/QuantumNous/new-api/tree/0143253591179419b6a1a374ee8e350018dd6c66/relay/channel) 的三个旧编号单列。仅使用合成输入、测试程序的空库和本机模拟上游。没有云端可用性、申请资格或真实授权的结论。主表中的现行接口保留原结果。

| 参考编号 | 模拟旧协议 | 请求检查 | 当前接口另验 |
| --- | --- | --- | --- |
| 11 | PaLM 2 `generateMessage` | `chat-bison-001` 路径，`prompt.messages` 内容及发言人轮次。流式入口要求网关将单个回复转换成完整 SSE。 | 24 Gemini |
| 15 | 文心旧 RPC | `ERNIE-3.5-8K` 映射到 `chat/completions`，逐条角色、流开关及测试票据。测试传输层仅在参考端拦截固定的合成换票请求。 | 46 千帆 v2 |
| 16 | 智谱 v3 | `chatglm_std` 的 `invoke` 和 `sse-invoke`，`prompt` 历史与头字段形状。未验证签名或凭据有效性。 | 26 智谱 v4 |

## 迁移时逐项核对

1. 从既有调用里确认公开模型、实际供应商模型、所用接口版本、工具、历史和流式终态。仅建同名渠道无法替换旧协议。已在途的任务和有状态交互保持原绑定。
2. 仅在另行授权的隔离环境验证替代目标。Google 的 [Gemini 内容生成接口](https://ai.google.dev/api/generate-content) 按模型调用 `generateContent` 或 `streamGenerateContent`。使用原生请求样本复查发言人、内容块、结束原因及流式结果，不能直接复用 PaLM 请求体。
3. 参考[百度千帆对话接口](https://cloud.baidu.com/doc/qianfan-api/s/xmwbl447z)与[智谱 API 说明](https://docs.bigmodel.cn/cn/api/introduction)分别核对 `/v2/chat/completions` 和 `/api/paas/v4/chat/completions`。目标账号、模型可见性、请求参数和计量口径分别验证。旧版 RPC 换票与 v3 的请求头不能直接搬用。
4. 用具体客户端重放同一组脱敏输入，核对角色、最终正文、用量、流式结束和异常结果。验证失败保持旧选择。当前接口有文档不能证明旧接口已经关闭，也不能证明当前账号可用。

## 跨清单复核

先按[渠道迁移前复核](../workflows/README.md#渠道迁移前复核)生成 `migration-$TAG`。再在同一证据目录的 `dialects-$TAG` 完成下节的默认和显式对照。以下参数中的 `CANDIDATE`、`BASE`、`NEW_API` 都是对应源码的路径，`A` 为证据根目录。使用 Bash 执行。

```bash
D=scripts/relay-conformance/dialects
options=(--evidence "$A" --tag "$TAG" --candidate "$CANDIDATE" --laiai-base "$BASE" --new-api "$NEW_API")
python3 -I -B "$D/bindings.py" "${options[@]}"
python3 -I -B "$D/bindings.py" "${options[@]}" --verify
```

复算会拒绝版本错配、已有配对的旧编号、与现行协议混用，以及不完整的对照。另存 `migration-legacy-$TAG/bindings.tsv` 和 `report.json`。候选默认、候选显式、原版和固定参考版分列。每个编号的三项交付与四项拒绝或异常分开计数。`paired_labels` 是至少有一个操作参与双方观测的编号数，含未通过的观测。不得据此直接选择渠道。原始迁移表与 489 条主样本均保留。

## 专用转换器的补充复验

先运行本目录的 `run.py`，用同一版本、同一输出目录、同样的三个源码路径执行 `explicit.py`。仅增加[专用渠道配置](explicit/laiai_test.go.txt)。保留原有三个网关的 `results.json`、`逐项对照.md`。追加 `explicit.json` 和 `显式配置对照.md`，不覆盖默认行为。两个脚本各自支持 `--verify`。不要将两个版本的结果合并。

第二次测试只把候选的建渠输入改成明确配置。请求生成、模拟上游、终态解析、错误判定和用例集合与默认测试共用一份文件。百度换票的结果使用等值的合成预颁票据，网关真实表单换票和中途停用由[独立用例](../../../core/internal/server/legacy_text_test.go)覆盖。智谱头字段、签名和时间单位由[适配器用例](../../../core/internal/relay/legacy_text_test.go)另验。虚拟服务能接收旧格式不代表厂商现网支持。

## 复跑

候选与参考须为干净的 Git 工作树。原版可使用由 `be8e3184` 导出的完整归档。与[渠道对照](../drivers/README.md)使用相同离线 Go 1.26.12 依赖与本机隔离规则。macOS 只允许本机回环。Linux 须使用仅有回环网络的独立命名空间。测试进程使用全新的临时目录，不读取业务配置。

```sh
D=scripts/relay-conformance/dialects
args=(--candidate "$CANDIDATE" --laiai-base "$BASE" --new-api "$NEW" --out "$OUT")
python3 -I -B "$D/run.py" "${args[@]}"
python3 -I -B "$D/run.py" "${args[@]}" --verify
python3 -B -m unittest discover -s "$D"
```

`OUT` 指向尚不存在的目录。新建采集先核对源文件，再由 Go overlay 叠加相同的测试。没有给缺功能的网关添加协议转换。出站只能进入本机夹具。匿名请求必须在网关被拒绝。未路由模型单独定价，没有任何渠道能接它。上游拒绝与错误 JSON 只有命中正确路径、请求和凭据形状时才评价。请求误入旧协议路径或新协议路径均据实保留。

每个编号包含单轮、多轮、流式、无身份、有价格但无路由、上游拒绝和破损 JSON 七项。三种正例均必须满足只派发一次、HTTP 200、正确媒体类型、索引为零的单个选择、正文及停止原因一致。流式还要按序收到一次最终标记。另以直接构造的请求校验模拟上游，缺失终态和重复终态不得通过。

`results.json` 只包含提交、工具、摘要、状态码、派发次数和布尔结果。`逐项对照.md` 给出逐条判定。`--verify` 复核版本与摘要，并从逐条记录重新生成判定。程序退出成功表示采集和复算完成，不能据此宣称三方能力相同或完成迁移。
