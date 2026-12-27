# G2 渠道出站对照

## 按参考标签合并

七个目录分别由下文的 `chat`、`retrieval`、`ollama`、`cloud`、`apps`、`scoped` 和 `spark` 采集。使用同一干净提交和同一套夹具。`catalog.py` 按完整提交复核构建身份、原始观测、清单及直连结果。输出 `channels.tsv` 和 `summary.json`。候选有差异仍可查看分类和分母，命令返回非零。

```bash
d=scripts/relay-conformance/drivers
args=(--chat "$CHAT" --retrieval "$RETRIEVAL" --ollama "$OLLAMA" --cloud "$CLOUD" --apps "$APPS" --scoped "$SCOPED" --spark "$SPARK" --commit "$CANDIDATE" --out "$REPORT")
python3 -B "$d/catalog.py" "${args[@]}"
python3 -B "$d/catalog.py" "${args[@]}" --verify
```

60 个登记标签中，本组三方对照选取 44 个，合计 48 种操作与配置。4 号同时测兼容路径及原生路径，38 号同时测向量和重排，37 与 49 号同时测匿名和显式用户，每种都只计一个标签。一个标签内所有登记样本都符合才计为该组满足。表中同一行的多组分数按操作列的顺序对应。其余 16 个逐项注明原因或待核验范围。该表不推断其他协议、插件、真实账户或生产可用性。同一参考驱动对应多个厂商品牌时，未独立验证的参数仍未覆盖。旧清单须用生成它的提交复核。

## 星火原生 WebSocket

运行 `python3 -B "$d/run.py" --matrix spark --out "$SPARK" --base "$BASE" --new-api "$NEW" --inventory "$INVENTORY"`。标签 18 限定为 SparkDesk v3.5 文本，使用 TLS 回环模拟。比较普通响应、带正确 HTTP 类型和结束语义的流、拒绝、无授权和无路由。三个直连场景也验证握手、请求域、内容与结果。未访问讯飞服务。

[固定版本的参考驱动](https://github.com/QuantumNous/new-api/blob/0143253591179419b6a1a374ee8e350018dd6c66/relay/channel/xunfei/relay-xunfei.go)把目标地址写在内部。采集时核对源码摘要，通过 Go 测试 overlay 仅将 Dialer 的连接与测试证书信任指向本地 TLS 夹具。两种鉴权字段拼写在正确签名时都予记录并接受，不推断真实厂商兼容性。LAIAI 原版只提供 `spark` HTTP 兼容路径，候选使用显式配置的 `spark_ws`。本组比较原生接入，HTTP 兼容路径另测。详见[协议与范围](../../../docs/relay-kernel/vendor-spark.md)。

## 应用对话

运行 `python3 -B "$d/run.py" --matrix apps --out "$APPS" --base "$BASE" --new-api "$NEW" --inventory "$INVENTORY"`。比较标签 37 与 49 的单轮用户文本。

**Dify（37）**　应用由专用密钥选择，公开模型名为 `dify`。直接发送原文和参考实现的单个 `USER` 角色前缀都按语义匹配，引用既有会话、文件、工作流版本或额外参数则不匹配。两种网关均要求保留公开模型名、角色、文本、唯一结束原因和正确流式终态。直连核对消息号、任务号、会话号、分片与用量。使用与其他云渠道相同的传输隔离，只允许 `api.dify.ai` 的应用请求抵达模拟源。不计入多轮或工作流 API 的能力证明。见 [接入限制](../../../docs/relay-kernel/vendor-dify.md)。

**Coze（49）**　公开模型名为 `coze`，使用合成机器人与 `api.coze.com` 专用回环传输。三方只传相同的 Chat 用户消息和流式标志，不传外部用户或历史会话。检查目标、授权、绑定、用户标识非空、完整文本与请求数。每次只允许创建一次会话。直连及候选使用一次上游流，核对增量、快照、计数和终态。按[参考端提交与轮询流程](https://github.com/QuantumNous/new-api/blob/0143253591179419b6a1a374ee8e350018dd6c66/relay/channel/coze/adaptor.go)提供阻塞客户端的状态与消息读取路径，首次轮询即完成，逐项校验顺序、方法及所属会话。客户端普通输出仍须为 JSON。若网关在派发前返回错误，原样记录且不据此外推传入自有用户标识时的行为。见[接入限制](../../../docs/relay-kernel/vendor-coze.md)。

**显式应用用户（37、49）**　另运行 `python3 -B "$d/run.py" --matrix scoped --out "$SCOPED" --base "$BASE" --new-api "$NEW" --inventory "$INVENTORY"`。沿用上述单轮测试，三方都传入相同的合成 Chat `user`，候选启用 [scoped](../../../docs/relay-kernel/app-user.md)。对普通、流式与拒绝请求，夹具在内存中核对上游用户值非空且保持一致，不保存该值。新增样本和匿名样本分开计数。候选关于禁止原文透传和跨组织、密钥、渠道隔离的要求由内部测试单独核对。复核时按原矩阵传入 `--out`、`--verify` 与 `--commit`。

## 两种静态密钥云渠道

运行 `python3 -B "$d/run.py" --matrix cloud --out "$CLOUD" --base "$BASE" --new-api "$NEW" --inventory "$INVENTORY"`。分别将相同的 Chat 请求送到三端，另做不经过网关的本地直连。各端各 10 例，包含普通、流式、未授权、无渠道和上游拒绝。直连共 6 例，不含网关特有的鉴权与路由。原版按相同平台渠道类型尝试注册，未注册该适配器时不在夹具中补充实现。结果只涉及显式密钥模式。

- [Vertex Express](https://docs.cloud.google.com/gemini/platform/models/start/express-mode) 使用 `gemini-2.5-flash`。核对全球主机、无项目路径、单一密钥、`alt=sse`、64 个输出 token 上限和完整中文。候选与直连固定使用 `X-Goog-Api-Key`。参考端允许单个 `key` 查询参数，输出只存分类。多个身份、错误主机或额外参数一律失败。
- [Bedrock](https://docs.aws.amazon.com/bedrock/latest/userguide/api-keys-use.html) 使用 `us-east-1` 和 `us.amazon.nova-lite-v1:0`。候选与直连核对 Converse 及 [ConverseStream](https://docs.aws.amazon.com/bedrock/latest/APIReference/API_runtime_ConverseStream.html)。参考端按其默认 [Nova InvokeModel](https://docs.aws.amazon.com/nova/latest/userguide/using-invoke-api.html) 语义验证，允许不同的有效操作路径。请求须保留模型、消息、64 个输出 token 上限和对应流式选择。直连独立核对二进制事件长度、校验、分片顺序、终态及用量。模型来自请求路径。三端网关使用同一份 Chat 响应检查。
- 仅在测试进程的传输层把正确构造的 HTTPS 目标送到回环 HTTP，保留原目标主机，禁止代理，不构造渠道凭据。测试进程仍受操作系统网络隔离。没有真实 DNS、TLS、IAM、计费、云账户或限流结论。

## Chat

从 E05 固定的 60 个渠道标签选出 36 种可显式配置的 Chat 组合，用相同版本的 Go 和相同合成任务构建三个真实网关。测试 overlay 只新增夹具，调用项目自己的路由、账号和数据库代码。参考端复用随源码提供的本地 SQLite 测试环境，连接寿命设为 1800 秒。两个 LAIAI 版本通过管理接口配置独立渠道、显式 base URL 和单独计价的测试模型。每次只访问本机临时端口。

原有 29 种保留，另测 Azure 部署路径、版本参数 `2024-08-01-preview`、唯一的 `api-key` 头，以及 Ollama 的 OpenAI 兼容路径。参考端对后者显式设置 `ollama_openai_chat`。该样本不覆盖原生 `/api/chat` 或 NDJSON。发到上游的鉴权头只记录类型和匹配结果，多种头混用、重复头、错模型凭据和额外查询都不能计作通过。

### 标签 4 的原生路径

单独传 `--matrix ollama`，输出到独立目录，验证时使用相同参数。仍计作同一个渠道标签。候选在支持时配置 `openai_chat_to_ollama_chat`，LAIAI 原版没有此选项，沿用原版的 Ollama 档案。参考端使用默认原生行为。直连组独立构造 `POST /api/chat`、布尔流式标志、用户消息和 `options.num_predict=64`，核对 11 / 18 的原始计数、文本、模型和唯一正常终态。流为两条内容记录加一条 NDJSON 终态。上游拒绝使用 HTTP 400 和错误字符串，错误路径拒绝任何其他报文。

两套网关以相同 Chat 请求进入，验证用户实际接收的 JSON / SSE、完整中文、身份、路径、一次成功结束和唯一 DONE。原生组允许 SSE 分片多次声明相同的 `assistant`，切换角色或终止后再输出一律失败，原兼容组判定保持不变。三方都跑未授权、无渠道和上游拒绝。用量和预留释放由 LAIAI 自有的 `TestE05OllamaIngress` 额外核验，未计入三方对照。协议参见 [Chat](https://docs.ollama.com/api/chat)、[流式交付](https://docs.ollama.com/api/streaming)、[错误](https://docs.ollama.com/api/errors)。

```bash
d=scripts/relay-conformance/drivers
python3 -B -m unittest discover -s "$d"
python3 -B "$d/run.py" --base "$BASE" --new-api "$NEW_API" --inventory "$E05/inventory" --out "$ARTIFACTS/drivers"
python3 -B "$d/run.py" --out "$ARTIFACTS/drivers" --verify --commit "$(git rev-parse HEAD)"
```

需要 [E05 清单](../inventory/README.md)、Go 1.26.12 和[隔离回放环境](../replay/README.md)。控制组直连测试上游执行 JSON、SSE 与上游拒绝。每个网关再测无身份、已计价但未路由的模型。两种拒绝都必须零外发。正例要求只发一次、目标路径及模型正确、逐渠道鉴权、中文文本和角色一致、只出现一个停止标记。下游 Chat 流还要求单一 DONE。一个文本块和相同内容的字符串按等价处理。只保存受控摘要，见 `matrix.tsv` 与 `summary.json`。当前候选任一不通过时命令非零。

Anthropic 与 Gemini 两组在网关端使用相同的 Chat 请求。直连端独立构造原生报文，解析厂商原生响应。两种验证都要求输出文本、模型、流式标志和最大输出量 64 一致。Messages 使用独立密钥头和版本，核对文本块、消息结束与 `end_turn`。Gemini 使用路径模型、`x-goog-api-key` 和原生请求内容，核对流式动作、`alt=sse` 与 `STOP`。对应 [Anthropic 流式事件](https://platform.claude.com/docs/en/build-with-claude/streaming) 和 [Gemini 内容生成](https://ai.google.dev/api/generate-content)。直连端不要求厂商输出 OpenAI 结束哨兵。用例只覆盖一个用户文本块，另有多密钥头、错序号、内容缺失和截掉结束符的观测器自检。

多种参考标签共用 OpenAI 格式。LAIAI 使用 `openai` 或 `oneapi` 等兼容配置时，不代表新增了同名专有适配器。Cloudflare 的账号路径写入显式 base URL，BaiduV2 采用 `/v2`，ZhipuV4 采用 `/api/paas/v4`。暂不判定特殊授权、全部厂商字段、工具、所有地区、时延或真实厂商是否开通。其余标签保留为本组未测，各专用协议需结合独立案例判断。

另三项只判指定配置，包含每条路径的 JSON、SSE、上游拒绝和两种本地否决。

| 标签 | 比对设置 | 不涵盖 |
| --- | --- | --- |
| 23 | [腾讯 TokenHub](https://cloud.tencent.com/document/product/1823/131382) 单段测试凭据与显式地址，参考端按[分流配置](https://github.com/QuantumNous/new-api/blob/0143253591179419b6a1a374ee8e350018dd6c66/relay/channel/tencent/dispatch.go)选择 OpenAI 兼容路径 | 原生 TC3 |
| 35 | 参考端选 [MiniMax 的固定路径](https://github.com/QuantumNous/new-api/blob/0143253591179419b6a1a374ee8e350018dd6c66/relay/channel/minimax/relay-minimax.go)，LAIAI 通过自定义渠道显式指定 `/v1/text/chatcompletion_v2` | 真实服务是否仍支持这一历史路径、厂商全部专用字段 |
| 58 | 两端指定 `/g2/custom/chat`、无转换、Bearer 请求头 | 自定义响应转换及任意插件 |

仅在临时测试库允许回环自定义渠道。路径、请求体、模拟凭据和结束事件均由上游及客户端分别核对，不可据此给真实服务放开私有网络访问。

## 向量和重排

```bash
python3 -B "$d/run.py" --matrix retrieval --base "$BASE" --new-api "$NEW_API" --inventory "$E05/inventory" --out "$ARTIFACTS/retrieval"
python3 -B "$d/run.py" --matrix retrieval --out "$ARTIFACTS/retrieval" --verify --commit "$(git rev-parse HEAD)"
```

三种渠道标签，四种组合。重排按 [Cohere v1](https://docs.cohere.com/v1/reference/rerank) 和 [Jina Reranker](https://jina.ai/reranker/) 构造。向量覆盖 [Jina Embeddings](https://jina.ai/embeddings/) 和 [参考端 Moka 适配器](https://github.com/QuantumNous/new-api/blob/0143253591179419b6a1a374ee8e350018dd6c66/relay/channel/mokaai/adaptor.go) 的合成 m3e 路径，后者在 LAIAI 使用显式 OpenAI 兼容配置。只评估列出的输入、路径和输出，不推断真实厂商账号、模型或鉴权可用性。

重排刻意输入两条相同文本，要求按原索引返回正确的文档和分值。向量对照每个索引的所有分量。当上游逆序交付合法向量，按 LAIAI M14 的额外契约要求网关恢复输入顺序，此项与内容损坏分开计算。重复或越界索引、缺少向量、维度不一、超出 top_n、文档错配等损坏样本，直连组逐个核对实际损坏内容，网关应报 502 且没有结果。上游损坏后仍返回 2xx 单列为 `false_successes`。拒绝和未路由沿用 Chat 的零外发约束，上游主动拒绝单验 400。两套矩阵使用独立目录、清单和摘要，不能相互替代。
