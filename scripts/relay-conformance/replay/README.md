# R14 三组网关回放

`build.py` 在各自源码目录使用 Go 测试 overlay 装配两个 LAIAI 版本和 New API 的真实路由、鉴权、存储及出站客户端。外层观察器记录入口、第一次提交和 HTTP 传输。客户端与四个模拟上游各自从同一份负载文件读入任务。流量从独立 Caddy 进入网关，客户端关闭自动重试与重定向，择路权留给每个产品。

两个 LAIAI 版本共享测试装配。`core/internal/relay/testdata/routing` 提供按种子及外部序号产生的合成请求标识，供 `TestR14ReplayMatrix` 和驱动复用。`routing-matrix.json` 导出 6 个故障案例 × 5 个种子。六例含原生续接和异步受理语义，单独在候选执行。三组对照只测下面的五个共同操作。

## 本地准备

- 在已提交、源码干净的候选工作树运行。`BASE` 指向本地 `be8e3184b598534195252407383a43fe6a77b6ef` 归档，`NEW_API` 指向本地 `0143253591179419b6a1a374ee8e350018dd6c66` 工作树（v1.0.0-rc.53）。两处源码仅供读。测试夹具和构建摘要随本仓库维护。
- 准备 Go 1.26.12、已缓存的全部 Go 模块、Python 3.9+、Caddy、Redis、PostgreSQL。本项目常规 vet 和 PG 测试仍用仓库要求的 Go 版本。三组实测统一用 1.26.12、`sonic`、关闭 race。依赖缺失时离线构建会停止。
- `PG_BIN` 指向本机含 `postgres` 与 `initdb` 的目录，使用普通用户。每臂单独启动临时 PG 与 Redis，只监听私有目录的 Unix 套接字。双节点共享本臂的数据和合成身份。服务从最小环境启动，不继承个人配置、密钥或业务 DSN。
- macOS 通过 `sandbox-exec` 限制网关、驱动、代理与上游只访问回环网络及本臂套接字。Linux 要求事先进入仅有 `lo` 的私有网络命名空间。工具不安装软件，不请求真实厂商。构建和证据使用工作树外的新目录，运行前保留足够磁盘空间。

在仓库根目录执行以下命令，`ARTIFACTS` 为本地证据根目录。

```bash
export GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local GOMAXPROCS=2
R="$PWD/scripts/relay-conformance/replay"
B="$ARTIFACTS/build"
python3 -B -m unittest discover -s "$R" -p 'test_*.py'
python3 -B "$R/build.py" --base "$BASE" --new-api "$NEW_API" --out "$B"
python3 -B "$R/run.py" --build "$B" --pg-bin "$PG_BIN" \
  --mode smoke --profile default --nodes 1 --out "$ARTIFACTS/smoke"
python3 -B "$R/run.py" --out "$ARTIFACTS/smoke" --verify
```

`smoke` 默认每组每场景仅 2 次请求。退出 0 要求所有稳态请求正确交付、保护项无异常且证据完整。样本量小，离线性能门禁仍会返回 `insufficient`。

## 先锁定实验条件

单节点、双节点各做 `default` 和 `tuned`，分别使用新目录。一次只在本机启动一个实验。机器、编译器、依赖、二进制、原始产品配置、数据库版本、代理模板、预热规则、到达率、故障和时钟都进入证据。构建后若候选 HEAD、源码或 Go 夹具变化，重新构建。

| 组合 | 候选 | 原 LAIAI | New API |
| --- | --- | --- | --- |
| `default` | 默认 shadow，合成 Key 用 order | order | 原生配置，默认不重试 |
| `tuned` | 仅测试进程使用 active 和 latency-v2 | latency | 原生重试数 2，响应头超时 120 秒 |

调优组的单节点 SQL 连接上限、空闲数、寿命分别为 128、64、300 秒，上游空闲连接总数与单目标上限为 4096 和 512。实测配置逐节点复核。每组总 `--cpu` 默认为 2，总 `--memory-mib` 默认为 2048，双节点均分。它们分别约束 Go 调度并行度与运行时内存软上限。驱动、上游、存储及受测服务同机分进程，资源仍有争用。这里没有独占物理机或硬 CPU、RSS 配额的证据。

### 试探共同可持续速率

用 `--mode pilot` 在各场景逐级试探。下面的参数只演示一次固定速率。根据预先约定的交付错误率、P95 和负载端偏差判断每组能持续的档位，保存全部试探结果。三组都能持续的上限才可用于计算正式到达率。短试探无法证明长稳容量。

```bash
python3 -B "$R/run.py" --build "$B" --pg-bin "$PG_BIN" \
  --mode pilot --profile default --nodes 1 --scenes json --phases steady \
  --warmup-s 1 --rps 100 --requests 100 --out "$ARTIFACTS/pilot-json-100"
```

正式 `--rates` 是 UTF-8 JSON 对象，必须含 `json`、`sse`、`tools`、`long`、`embeddings` 五键。数值表示该场景的公共容量，取其 60% 为稳态、110% 为拥塞。也可为每个场景显式写入已预登记的一对速率，例如 `{"steady":120,"congested":220}`。显式速率的容量依据需另存。不得按正式结果挑选参数或剔除失败轮次。

### 登记与运行

```bash
OUT="$ARTIFACTS/default-one"
args=(--build "$B" --pg-bin "$PG_BIN" --out "$OUT" --nodes 1 --profile default
      --mode short-study --rates "$RATES" --grace-ms 1000)
python3 -B "$R/run.py" "${args[@]}" --register-only
python3 -B "$R/run.py" "${args[@]}" --registered
python3 -B "$R/run.py" --out "$OUT" --verify
python3 -B "$R/../benchmark_gate.py" "$OUT/gate-input.json"
```

`--register-only` 只写清单。`--registered` 要求同一目录、相同条件和未启动的实验。直接运行也会在发流前写入清单及 SHA-256。每轮三组使用相同任务、计划时点和故障分布，按预先生成的顺序轮换。进程中断后保留现场，另建目录重测。

| 模式 | 预热与进程 | 注入与统计 |
| --- | --- | --- |
| `short-study` | 每臂常驻，每臂每场景首次流量前预热 60 秒，每次只给一臂发流 | 每阶段至少 20 轮，每轮每臂至少 1000 次。注入时长为请求量除以速率。固定宽限默认 1000 毫秒，可预先用 `--grace-ms` 设置 |
| `study` | 每轮每臂新进程及空数据库，逐臂预热 60 秒 | 同样的样本下限，至少 120 秒注入，固定 30 秒收尾 |

两模式均涵盖完整五场景和两阶段。`--inject-s` 指定最短注入秒数，维持锁定速率，按需向上增加请求数。时间窗口统一为注入时长加宽限，成功以在截止前完整交付且逐项语义正确为准。拒绝、超时、截断及迟到均留在总分母。另报迟到但正确、最终失败、实际排空、计划偏差及按实际耗时算的交付速率。最后一次计划注入之后，客户端最多排空到注入期结束后 30 秒。缩时组排空后即可切换，仍按原统计窗口复算。常驻组有跨轮状态，不能据此声称满足独立长窗 G3 或长稳 G4。

## 负载与证据

- 普通 JSON 输入 1 KiB、输出 4 KiB。文本 SSE 100 × 64 字节。工具 SSE 含两个并行调用，各分 30 片。长上下文输入 128 KiB、输出 64 × 64 字节。向量为 32 条各 256 维，核对每个索引和值。
- 驱动按绝对单调时点开环发流，`--limit` 默认 256，`--max-lag-ms` 默认 25。饱和、错过时点或写出次数异常会使该轮缺证。流式从首个合法内容或工具参数计时，非流式以完整正确内容为准。首字节、终帧和逐帧间隔单独记录。
- A/B/C/D 同权同优先级。所有请求基础延迟默认 5 毫秒。拥塞时外部序号的中间三分之一命中 A 会额外延迟 800 毫秒，其中固定抽取约 5% 返回 429。D 整段拥塞期并发超过 `--d-cap`（默认 4）返回 429。B、C 保持正常。重试继承原请求故障。目标正确率核对实际收到的路径、模型、内容、工具定义及合成上游身份。
- `registration.json` 记录条件、计划、轮换次序和版本。`blocks/NNNN/workload.json` 保存每次计划时间、摘要与故障，`pair.json` 保存逐组汇总和原始文件摘要。各臂目录内有客户端、上游及逐节点 JSONL，另有 `window.json`。正式模式在各臂停流后自动 gzip 压缩 JSONL，烟测用 `--compress` 可验证同一路径。
- `window.json` 记录真实子进程 PID 和控制器单调时钟起止。复算核对隔离、次序、持续性、余额和调度签名。每个进程的独立相对时钟只在进程内做差。资源按节点采样，CPU、分配量为窗口增量，RSS 用进程至今峰值，另有 FD、协程及在途峰值。
- 每个网关外发请求用传输层 GetConn 计尝试，用成功写出和上游接收交叉核对。连接失败计一次，重试归实际接收池。候选在服务初始时按产品惰性默认值建立一次每池 10 个令牌，预热前、注入前、排空后读取 Redis 的十分位余额和冷却。门禁使用开始时可用整令牌数。两条固定基线只有请求级重试限制，没有池级初始授信，明确记为 `no-pooled-budget` 和 0 初始池令牌。
- `gate-input.partial.json` 与 `progress.json` 每轮更新。最终 `gate-input.json` 交给原 `benchmark_gate.py`，判定存入 `gate.json`。关键证据缺失时保留原始故障和已知保护项下界，向门禁交付不完整记录以拒判。`--verify` 离线重算并逐项核对，只证明捕获与汇总一致。正式模式退出 2 表示不足，1 表示未达标或执行错误。
- 测试观察器、PG 与 Redis 都有开销。该工具没有覆盖 DNS 延迟、存储失联、全链路主动取消、异步长稳或跨机器硬资源隔离，这些需要分别验收。性能结果不能替代协议与安全验收，不能自动启用任何生产策略。
