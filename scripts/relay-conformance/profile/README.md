# E10 本地热路径对照

从仓库根目录运行。需要项目指定的 Go 工具链、Python 3.9+ 标准库和本机可用的 adapter-worker 系统隔离。脚本在新目录中保留测试二进制、原始数据、剖析及摘要，拒绝覆盖已有目录。只使用合成输入和临时签名材料，不发 HTTP 请求，不连接数据库。

```sh
p=scripts/relay-conformance/profile
out=$(mktemp -d)
python3 -B -m unittest discover -s "$p"
python3 -B "$p/run.py" "$out/check" --smoke --profiles
```

轻测跑 1 轮、64 对逐调用样本，结果永远标为 `SMOKE`。`--profiles` 开启短剖析。正式测量需独占机器，默认跑 10 轮并另采集四组剖析。使用同一份 `-tags=sonic` 测试二进制，固定 `GOMAXPROCS=2`，在 `run.json` 中记录 Go 版本、提交和工作区状态。

```sh
python3 -B "$p/run.py" "$out/formal"
python3 -B "$p/e10.py" "$out/formal" > "$out/recomputed.json"
cmp "$out/formal/summary.json" "$out/recomputed.json"
go tool pprof -top -sample_index=alloc_space "$out/formal/relay.test" "$out/formal/proxy-mem.pprof"
```

## 计量范围

`bench.txt` 保留既有 SSE、并行快照缓存和 32K Raw / Marshal 四项，以及下表 12 项和构造对照两项。表内每组交付 200 个相同文本增量、128 / 200 令牌用量及一个终止帧，32 KiB 请求使用同一份精确长度的 UTF-8 输入。缓存项在预热的 `snapCache` 上并发读取并检查路由资格。

| 组 | SSE | 缓存 | 32 KiB 构造 |
| --- | --- | --- | --- |
| proxy | OpenAI 原生解析和写出 | 原生渠道 | 原生字节路径 |
| convert | Responses 转 Chat | Responses 适配器选择 | Chat 转 Responses |
| observe | 真实帧时间、交付状态和直方图 | 入口计数 | 挂载 httptrace 并释放尝试 |
| plugin | JS 逐事件转换，校验有序状态 | 版本、签名者、有效期和 worker 摘要 | 映射、JS 编码、校验和端点构造 |

插件在本机编译，通过签名清单和独立进程隔离检查。编码和 SSE 各自计入 worker 的创建、运行和关闭，路由读取不启动进程。隔离不可用或超时会失败。每组另跑一次，输出 `*-cpu.pprof`、`*-mem.pprof` 和 CPU、占用内存、分配字节、分配对象四份 top。pprof 和 `-benchmem` 只覆盖宿主进程，耗时含子进程等待。观测组无持久化记录器。以上为分段微基准，不能据此判断整条调用链、生产吞吐或与其他网关的性能差距。

## 验收口径

- `tests.txt` 需通过所有 E10 测试。对照使用 `a3e0578^` 的连续切片拼接，与当前代码共享模式、回退和鉴权处理。比较字节、头、长度、重读、错误类型和请求所有权，覆盖不同大小、多字节分片、工具参数和大整数。
- 原分配剖析的热点为拼接时分配的字节。`BenchmarkE10Allocation` 比较同进程内同一 32 KiB 流式请求补入 `include_usage` 时构造和关闭的 10 轮 `B/op` 中位数，要求下降至少 20%。`allocs/op` 为分配次数，单列降幅，不与字节混算。
- `BenchmarkE10Paired` 每轮交替先后顺序采集 4096 对延迟，计入构造、上传引用、完整读取、关闭和缓冲区释放。原始 `pairs-*.json` 每份两个纳秒数组，依次为旧拼接、当前实现。脚本核对每轮 Go 报告的 P95，再分别合并 40960 个原始样本，取升序第 `ceil(0.95 × N)` 个，当前值不得高于旧值。
- 缺组、缺轮、跳过、错误、原始值不符均不能通过。`FAIL` 或证据异常返回非零。正式结果以 `summary.json` 和退出状态共同为准，采集期间不要并发运行其他基准。

## 两版 Chat 的 PostgreSQL 调用

`statements.py` 用同一份[查询观察代码](statements_test.go.txt)逐一构建原版与候选。它启动两个独立的临时数据库，按版本执行迁移并复核临时 schema。Go 1.26.10 使用离线缓存。只允许回环测试与临时 PostgreSQL Unix 套接字。macOS 用测试沙箱，Linux 必须在只有回环网络的命名空间执行。输出文件须尚未创建。

```sh
P=scripts/relay-conformance/profile
args=(--candidate "$CANDIDATE" --laiai-base "$BASE" --out "$OUTPUT_JSON")
python3 -I -B "$P/statements.py" "${args[@]}" --pg-bin "$PG_BIN"
python3 -I -B "$P/statements.py" "${args[@]}" --verify
python3 -B -m unittest discover -s "$P"
```

请求按 JSON 和 SSE 交替执行。两版各预热四次、测量 32 对，每次标准用量 1,000 输入和 500 输出。检查模拟上游只收到一次、内容完整、每个请求只有一次捕获、账本和日志相等、无残留冻结、记录无丢弃。使用真实 Gin 处理器与本机 HTTP 模拟上游，不包含 Caddy、Redis、生产连接池流量和客户端网络时间。

`synchronous` 给出每次请求的 pgx 查询事件数，三个数依次为最小值、中位数和最大值。以模拟上游读到请求、准备回写为分界。`before` 是此前的同步调用，`after` 是此后至处理器结束的同步调用。`detached` 是调用栈不在处理器内的事件，可能包括并发辅助工作、日志写入、预热和排空，不能全算进用户等待。提交和回滚按实际 pgx 查询事件计入。`sites` 只记录代码位置、固定操作类别、计数和耗时，不保留 SQL、绑定参数、请求内容和错误原文。

本项统计驱动查询事件，不含连接建立、隐式准备和所有网络包。记录调用栈本身也有成本。用它定位额外读取和事务，不能拿两组微秒数比较产品速度。

## PostgreSQL 拒绝新连接时的结算

[capacity.py](capacity.py) 只支持创建全新的临时集群，自动限制为本机 Unix 套接字及 16 个连接槽。运行的是[临时测试覆盖层](capacity_test.go.txt)。它先核对目录、端口、集群配置和独占目录，再于本地模型收到请求后释放被测池的空闲连接，用测试连接填满剩余槽位。确认数据库实际返回 `53300`，模型返回有效内容后 175 ms 再释放。独立观察连接核对冻结、扣款、流水、密钥用量和两类记录。只保留汇总，测试断言不会检查真实业务库。

```sh
python3 -I -B scripts/relay-conformance/profile/capacity.py \
  --candidate "$CHECKOUT" --pg-bin "$PG_BIN" --out "$RESULT"
python3 -I -B scripts/relay-conformance/profile/capacity.py \
  --candidate "$CHECKOUT" --out "$RESULT" --verify
```

三轮均要求同一个回复只派发一次，累计消费 0.005、冻结归零，扣款流水、调用记录、尝试各恰好一条，两种丢弃计数均为零。复核已知故障版时可额外传 `--diagnose` 保存失败快照，该选项下的退出码不能用于判定通过。该实验既不能归因历史压测，也没有覆盖超过重试预算的持续故障。

### 对照预留连接

对同一提交分别以普通和预留模式运行 175、700、1,400、2,200 毫秒四档。每档两种配置各三次，轮换先后。主库池上限均为 4，开启时从中占用一个名额。测试用本机临时库的连接填满其他槽，模型响应后继续保持指定时间。记录实际等待下限和预留连接使用数。未取得真实 `53300`、没有确认实际使用预留连接、窗口缺项或重复交付均拒绝出具完整结论。仅在显式启用组的 12 项均符合账本、密钥用量、调用日志、尝试及交付条件时通过该组。普通模式的异常保留在同一张表，不能拿启用组替代。原来的三项短测仍然独立。

```bash
for mode in single limited coalesced
do
  args=(--candidate "$CANDIDATE" --out "$OUT/reserve-$mode.json" --reserve-study "$mode")
  python3 -B scripts/relay-conformance/profile/capacity.py "${args[@]}" --pg-bin "$PG_BIN" || exit 1
  python3 -B scripts/relay-conformance/profile/capacity.py "${args[@]}" --verify || exit 1
done
```

`single` 测不限额密钥直接写入，`limited` 加入总额及日、周、月限额，`coalesced` 使用网关的 200 毫秒聚合窗口，在压力解除后排空。聚合队列沿用自己的提交与失败处理，不用预留槽。统计包含用量排空后的最终状态，不能推算连接池繁忙期间的可用吞吐量。

网关配置 `LAIAI_DB_COMPLETION_RESERVE=1` 只适用于 PostgreSQL 主库和至少四个名额的连接池，默认关闭。正常写入走原池，明确拒绝新连接后才能在后续尝试中独占空闲的预留槽。指标 `completion_reserve` 只在开启时返回。查看 `ready`、`used`、`busy` 时同时核对超时、活动冻结和丢弃计数。连接失效时定时复查，繁忙时不排队。停用时恢复默认配置后有序重启，保留在途工作和原有核对记录。

### 多个请求一起收到模型响应

用同一个组织、同一个密钥、四个主库名额，分别让 4、8、16 个请求全部抵达本机模型后再一起返回。每个并发档位均含空闲对照和占满连接 2,200 毫秒两种情况。每种情况分别关闭和开启预留，各做三次，交替先后。单种密钥共 36 批、336 笔请求。模拟上游回显每笔不同的内容，检查响应与请求逐笔对应。发生额外派发、少交付、缺失编号、未触达连接上限或没有真正借用预留槽均无法形成有效的压力对照。

```bash
for mode in limited single coalesced
do
  args=(--candidate "$CANDIDATE" --out "$OUT/burst-$mode.json" --reserve-burst "$mode")
  python3 -I -B scripts/relay-conformance/profile/capacity.py "${args[@]}" --pg-bin "$PG_BIN" --diagnose || exit 1
  python3 -I -B scripts/relay-conformance/profile/capacity.py "${args[@]}" --verify || exit 1
done
```

每批同时查余额、活动冻结、实扣、流水、总量、日周月用量、日志、尝试和丢弃数。按请求标识串联实扣、正确金额的流水及两类记录，再检查各表总数，避免不同请求之间一缺一重相抵。只有同组 18 批预留试验全部满足条件才通过。默认组按相同规则单列。诊断模式只保存结果，最终复核不得带 `--diagnose`。批耗时从放行响应到恢复连接并排空记录和用量为止，包含人为阻塞时间，不是模型的服务延迟。

### 双进程共用一个组织和密钥

[协调器](shared_pool_test.go.txt) 启动两个独立进程，各自打开最多 4 条连接，共用同一测试库、组织、密钥和本机回显模型。两进程在各自的 HTTP 处理器内发送请求。协调器逐阶段核对完整响应、请求标识、模型派发次数、各自池上限和用量写入状态。预留启用时，从各自的 4 个名额里保留 1 个，两边必须都实际使用过。限额、同步无限额、合并无限额分别跑三组开关对照，组间交替顺序。

```bash
for mode in limited single coalesced
do
  args=(--candidate "$CANDIDATE" --out "$OUT/pair-$mode.json" --gateway-pair "$mode")
  python3 -I -B scripts/relay-conformance/profile/capacity.py "${args[@]}" --pg-bin "$PG_BIN" --diagnose || exit 1
  python3 -I -B scripts/relay-conformance/profile/capacity.py "${args[@]}" --verify || exit 1
done
```

每组每侧依次处理预热 16 笔、无注入 128 笔、连接耗尽 16 笔、恢复 16 笔。压力阶段先让 16 笔全部到达模型，再填满连接、放行模型响应并维持 2,200 毫秒。各阶段之间不强制刷盘。日志和尝试按批异步提交，因此较早成功的请求可能在压力阶段才写库。`matched` 按请求所属阶段统计最终能以同一标识关联日志、尝试、冻结、正确金额流水的笔数。结束后还要核对余额、冻结、总日周月用量、丢弃计数以及合并模式的两个独立写入游标。瞬时失败次数与最终未确认的密钥数分列。

`steady_rps` 是协调器发出命令至收齐两进程 128 笔报告的短窗口速率。`steady_p95_us` 取各处理器调用耗时的第 122 个有序样本。`recover_us` 是恢复 16 笔的总墙钟时间。上述窗口未经过真实客户端网络，不用于 G3 性能判定。

### 同时要求两种配置完整

以上三个对照原本用于评估显式预留，单文件普通复核以预留组为门槛。验收默认连接恢复时必须另做以下三次检查。[双侧复核](check_recovery.py) 在每次检查中读同一前缀的三种密钥文件，逐个调用原校验器核对干净提交、输入、原始计数和汇总。任一配置的任一组存在缺口，或缺少任一密钥模式，都以非零退出。

```bash
for trial in study burst pair
do
  name="$trial"
  if [[ "$trial" == study ]]; then name=reserve; fi
  python3 -I -B scripts/relay-conformance/profile/check_recovery.py \
    --candidate "$CANDIDATE" --trial "$trial" --prefix "$OUT/$name" || exit 1
done
```

分别核对单笔四种阻塞时长的 72 笔、同网关同步回包的 1,008 笔、双进程恢复的 3,168 笔。保留原测试、失败样本和两侧结果。试验不允许把回执不明的请求再发给模型。

## 从封存的四档试探核对未结清项目

`python3 -B scripts/relay-conformance/profile/settlement.py --folder "$STUDY"` 读取已复制的 `ladder` 和 `ladder.sha256`，校验全量清单后生成 `settlement.json`。加 `--verify` 可复算。每组核对五个连续窗口，预先登记且未触发的复测单列。调用日志和尝试记录按请求 ID 连接，客户端、入口、发送和模拟上游用同一 `ref` 连接，包含预热。没有发送的错误只统计客户端与入口都能看到 HTTP 错误且另外两层都没有对应请求的情况。

同组两台网关读取共用库，必须看到相同的账户快照。余额与冻结取每组最后一个窗口一次，各进程的丢弃计数先相加再取组末值。逐窗口缺失的观测按事件求和。金额单位为 0.00000001 美元。多组使用独立的测试库，合计只为诊断实验，不能据此判定生产损失或改变任何原门槛。

## R14 单次派发分段诊断

已完成的 [三方对照](../replay/README.md) 窗口可以离线拆分。传入有 `registration.json` 和 `gate.json` 的目录。对分档实验逐个子目录运行，首轮与预登记复测分别保留。

```sh
python3 -B scripts/relay-conformance/profile/segments.py "$capture" --out "$out/segments.json"
```

先用 `replay/run.py --verify` 核对注册、原始记录、配对摘要和原门禁。逐窗口按 `ref` 关联客户端及所有节点，要求计划数量匹配且引用唯一。`offers` 与 `population` 记录全部样本去向。只拆分客户端在窗内成功校验、恰好一次写请求、同一节点恰好一次成功入口和一次成功上游派发、时间单调的样本。失败、零次或多次派发、跨节点和时间异常单列，空分布记为 `null`。

| 字段 | 边界 |
| --- | --- |
| `before_transport` | 网关进入处理器至开始上游 HTTP 传输 |
| `until_headers` | 开始传输至上游返回响应头，含模拟源站等待 |
| `headers_to_commit` | 收到上游响应头至网关首次提交响应，可能含读取、转换、结算 |
| `after_commit` | 首次提交至处理器结束，流式输出的大部分工作通常在此段 |
| `handler` | 同一个处理器总耗时 |
| `client_first` | 压测端独立观测的首结果耗时 |

网关各端点均用单个进程相对时间。客户端耗时单列，禁止跨进程相减或相加各段分位数。输出保留 `missing`、原始门禁摘要和版本。即便能计算分布，发压迟到、健康检查失败等窗口的原结论仍有效，分段结果不可用于补交门禁或归因到某一条 SQL。
