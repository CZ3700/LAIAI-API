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
