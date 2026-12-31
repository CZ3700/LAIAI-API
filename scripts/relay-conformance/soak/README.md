# G4 长稳验收

在独立开发机复跑。要求 Go 1.26.10、Python 3.9+、redis-server 和可丢弃的本地 PostgreSQL 16。使用 [生命周期试验](../lifecycle/README.md) 的 PG16 私有 Unix 套接字约束及 `LAIAI_PG_TEST_DSN`。每次运行新建独立 schema、顺序迁移和私有 Redis，正常退出清理。所有 HTTP 和 WebSocket 地址都在环回接口，访问凭据为现场生成的合成数据，子进程通过 stdin 取用。不要指定业务实例。长档需关掉休眠并为 PG 数据和证据预留磁盘。

## M03 关闭唤醒后的空扫与首次轮询

手动触发 `ci.yml` 并选择 `full_pg` 后，`pg-migrate` 在同一提交的 Linux 检查中使用该作业的 PostgreSQL 16 测试服务，执行普通和竞态构建的 `--probe` 试验，各四轮。沿用下方本地试验的计数、实际首次 HTTP 时延、完整推进与无跳过要求。任一模式未通过都会使步骤失败。`--ci-postgres` 只接受该工作流的临时服务，本地继续使用独立的 `--pg-bin`。

[独立试验](idle.py)使用指定干净候选的 `runTaskLoop` 和原千任务测试，保留原始用量、到期、首次 HTTP 观察和 2 秒 P95 断言。用临时 Go overlay 只替换触发段并加入纳秒记录，候选文件不修改。需要 Go 1.26.10、已缓存依赖及 PostgreSQL 16 工具目录。程序自行建立仅 Unix 套接字可达的临时库，不读取项目连接设置。

```sh
suite=scripts/relay-conformance/soak
out=$(mktemp -d)
python3 -I -B "$suite/idle.py" --pg-bin "$PG_BIN" --candidate "$CANDIDATE" --out "$out/idle.json"
python3 -I -B "$suite/idle.py" --pg-bin "$PG_BIN" --candidate "$CANDIDATE" --out "$out/idle-race.json" --race
python3 -I -B "$suite/idle.py" --pg-bin "$PG_BIN" --candidate "$CANDIDATE" --out "$out/probe.json" --probe
python3 -I -B "$suite/idle.py" --pg-bin "$PG_BIN" --candidate "$CANDIDATE" --out "$out/probe-race.json" --race --probe
```

先把任务推迟，工作进程空扫后立刻令 1,000 件任务同时到期。关闭唤醒，保持 16 个执行槽，从发起到期更新前开始计时，直到本地模拟上游第一次收到各任务的查询。记录空扫、下一轮入口、首个、P95 及最晚 HTTP 时延。四轮各自验收，普通构建与竞态检测分开。跳过、缺轮、未全部推进、等待不足和超时都会非零退出。原有直接触发测试和 24 小时长稳各自独立判定。

默认禁用提前探测，保留原一秒兜底场景，实际等待不足 950 毫秒判为观测不足。加 `--probe` 时执行生产 PostgreSQL 的 `PollBoundDue`，同时核对恰好 1,000 次 HTTP 请求和每项进度恰好加一，要求等满第一个四分之一秒节拍，实际等待至少 200 毫秒，且必须在第二个节拍前进入本轮。两种场景都从空扫结束计到首次 HTTP，P95 上限均为 2 秒。报告按 `probe` 和 `race` 分开记录。

## 执行

从独立、干净的 Git 工作树根目录启动。测试在开始前和退出前检查 HEAD 和工作树状态。复用 `g4restart` 构建标签下的私有 PG 校验助手。务必保留精确的测试选择器，普通测试与未指定模式时都不启动负载。输出目录必须是工作树外尚未创建的绝对路径。

```sh
set -eu
suite=scripts/relay-conformance/soak
expected_commit="$(git rev-parse HEAD)"
runs="$(mktemp -d)"
echo "$expected_commit $runs"
export GOMAXPROCS=2 GIN_MODE=release
python3 -B -m unittest discover -s "$suite"
go vet -tags=sonic,g4restart ./core/internal/server
go test -tags=sonic,g4restart -count=1 -run '^TestG4(Origin(Classifications|AcrossCycles)|Soak(Settings|Stream|TaskRequestID))$' ./core/internal/server

run_soak_profile() {
  G4_SOAK_MODE="$1" G4_SOAK_MINUTES="${3:-}" G4_SOAK_OUT="$runs/$1" \
    go test -tags=sonic,g4restart -count=1 -timeout="$2" -v -run '^TestG4Soak$' ./core/internal/server
  python3 -I -B "$suite/verify.py" "$runs/$1" --expected-commit "$expected_commit"
}

run_soak_profile smoke 5m
```

以下入口在需要对应时长时单独调用。运行失败或需复跑时重新选择空的父目录，保留原始证据。

| 命令 | 时长 | 判定 |
|---|---|---|
| `run_soak_profile smoke 5m` | 90 秒 | 只验证工具 |
| `run_soak_profile drill 70m 30` | 15–60 分钟整数，示例为 30 分钟 | 演练 |
| `run_soak_profile 24h 25h` | 24 小时 | 标准长稳 |
| `run_soak_profile 72h 73h` | 72 小时 | 关键版本长稳 |

短档固定输出 `SHORT_ONLY` 和 `long_soak_passed=false`。长档的资源异常输出 `REVIEW_AND_RERUN` 并非零退出，需分析和复跑。其他失败、中断、证据缺失或摘要不一致均拒判。独立复核时用 `python3 -I -B "$suite/verify.py" /绝对路径/某次运行 --expected-commit "$expected_commit"`。使用在运行前独立留存的完整 40 位 Git SHA。省略该参数时采用核验脚本所在工作树的 HEAD。不要从待验材料中读取预期版本。

核验器要求干净提交、Go 1.26.10、GOMAXPROCS=2、Linux 或 macOS（amd64 或 arm64）、固定采样范围及完整容量策略。服务启动时间需与负载开始时间相符，间隔小于一个 5 秒周期。墙钟与单调时钟各自达到规定时长，超出部分均须少于 5 秒。摘要记录提交号及其余八份原始文件的逐字节 SHA-256。它能发现意外漂移，不提供数字签名，不能证明原始文件与摘要未被同步改写。请单独留存摘要。旧证据缺少原始任务请求号、文件摘要或全程异常记录时无法用新规则验收，保留原件并另起目录重跑。

## 负载和证据

- Linux 或 macOS 单机运行一个测试服务进程，包含真实 HTTP 网关、每秒一次的媒体 PollOnce、记录器、测试框架和采样器。独立子进程运行客户端和模拟厂商。PG 与 Redis 各自独立。检查服务和负载进程号不同，并核对负载单调时钟、墙钟和服务侧计时。进程指标包含测试框架和 worker，不含压测端、模拟厂商及数据库。
- 每 5 秒并发发出短 JSON、三片正文的 SSE 和一轮 Realtime WebSocket。长连接每 120 轮正常换接。每 10 秒交替用两个组织的令牌提交一个合成 Ark 任务，通过 HTTP 查询状态，确认另一组织取件被拒，凭原组织下载校验字节摘要。无真实媒体或外部厂商。
- 模拟厂商的聊天并发槽在总周期的 20%–30%、45%–55%、70%–80% 三段从 2 降至 1，其他时段保持 2。固定请求节奏，降容段须实际排队，恢复段须重新观测到并发 2。长档首尾一小时均为相同的完整容量和负载。覆盖本机上游降容，不代表主机缩容、多节点故障、吞吐上限或全协议结论。
- 长档每 30 秒在同一负载相位执行一次 GC，采集 Go `/gc/heap/live:bytes`、协程数、真实打开的 FD 和 Redis 活动租约。比较首尾一小时各 120 点均值。阈值判断使用等长窗口的整数总量，避免恰好增长 10% 时的舍入误差。任一增长超过 10%，或逐小时均值全程非递减且终值高于初值，需分析复跑。短档每 5 秒采样并分六个等长窗口，仅作诊断。
- 停压后正常关闭 WebSocket，校验就绪，调用 BeginDrain，等待轮询、请求、记录器退出。核对 Redis 共享租约、PG 任务与投递租约、预留冻结、密钥用量与日志、实收流水、任务归属和最终产物。无清账或改时钟步骤。
- 产物包含 `manifest.json`、`load.json`、`samples.jsonl`、`client.jsonl`、`upstream.jsonl`、`attempts.jsonl`、`unexpected.json`、`drain.json` 及 `summary.json`。客户端逐轮校验帧、终态、响应身份，保留请求号、任务号及文件摘要。模拟厂商按周期记录实际动作次数、槽位和等待。离线核验器独立关联数据库尝试、调用日志、组织、任务和上游编号。

### 身份与交付复核

客户端检查每个 SSE 事件的空行边界，包含最后的 `[DONE]`。离线分别检查聊天、实时轮次、任务提交的日志模型 `test-model`、`gpt-realtime` 和 `seedance-test`。聊天与实时轮次的请求号等于日志号，实时轮次按日志号和尝试序号联合去重。任务提交保留 POST 响应头 `X-Request-Id` 为 `task_request_id`，对应 PG 的 `invocation_attempts.request_id`。响应体任务号 `task` 对应 `logs.request_id`。两类任务号均为独立的 `tsk_` 加小写 ULID，同一运行内不得交叉复用。

## 载荷进程中断

若驱动提前退出，先写入 `failed.json`，随后执行正常排空，尝试保留 `drain.json`、`attempts.jsonl` 和 `reconciliation.json`。最后一份汇总实时会话待核对的数量、阶段、超时或存储错误、已扣轮次和连接池等待。阶段统计依赖聚合记录已经写入。数据库不可读时可能只有中断标记。离线复核遇到中断标记必须拒绝，即使其他统计看起来完整。独立重新采集请使用新目录，保留中断样本。


中断排空后，`readbacks` 汇总未确认记录中的查账次数。`late_receipts` 只包括按组织、账户、会话、序号、金额、冻结幂等标识和唯一实扣流水都核对上的记录。`remaining_quota_mismatch` 单独比较密钥已用额与日志加这些实扣的合计，不能替代原始 `quota_mismatch`。释放数量和流水异常另记为 `released_holds`、`inconsistent_captures`，原始 `bad_captures` 仍会把未完成实扣的请求计为失败。所有字段都是计数，不改日志、密钥或账本。不将失败改判为通过。可在专用 PostgreSQL 上运行 `go test -tags=sonic,g4restart -count=1 -run '^TestG4SoakCommitDiagnostics$' ./core/internal/server` 测试迟到证明、回滚、恢复、错金额与错轮次。

## 跨周期异常核对

模拟厂商在第一个周期开始前、周期切换间隙和连接排空时也保留异常。每个动作先自增再检查当轮是否已经发布，发布后到来的有效格式重复动作单独计入。异常总数不截断，最多保留 64 份分类样本，只写固定方法、路径类别、正文及授权头是否存在、发生时间等。结束时先关闭客户端和模拟服务，等待升级连接结束，再写 `unexpected.json`。该文件缺失、计数非整数零、样本非空或任一周期出现意外调用均失败。保留失败目录，用原提交复核，不能补造旧版缺失的记录。持续验收优先使用独立的 Linux 网络命名空间，仅开启回环接口。

## 单轮迟到实扣的复核

[receipt.sql](receipt.sql) 在 PostgreSQL 16 的隔离副本检索一笔确定的实扣。先完成排空，确认日志、尝试和账本使用同一快照。使用只读、可重复读事务。依次绑定 `$1` 组织编号、`$2` 调用密钥的数字编号、`$3` 请求号、`$4` 结算序号。禁止输入密钥明文。结算序号取自调用记录的 `pending_settlement.sequence`。它和请求的 `turn` 分别匹配冻结键与尝试编号。某轮在产生结算前取消，两者就可能不同。

- 仅当有且只有一条符合条件的未完成尝试，且原账户下冻结、原始引用、幂等键、实扣金额和唯一实扣流水均匹配时，才返回一行。遇到相互冲突的交付记录直接停止认定。
- `visible_charge` 是本次查到的实扣。另三列分别为原会话记录费用、该密钥当前累计用量、原交付状态。后三项保持原值。累计用量可能包括其他请求，不能据此对整把密钥作出已平账结论。
- 查询无结果、只读事务外执行、超时或报错均不足以确认。检查调用数据留存及访问范围。不要据此重放、补扣或修正交付。此查询不写入数据，额外流水检查可能扫描大表。仅在隔离副本上设置有限的本地语句时限执行。

以下测试使用独立的 `LAIAI_PG_TEST_DSN`。故障样本只在一次性事务中构造，之后回滚。验证命令在仓库根目录执行。

```sh
go vet -tags=sonic,g4restart ./core/internal/server
go test -tags=sonic,g4restart -race -p=1 -count=3 -v \
  -run '^TestG4(ReadOnlyReceipt|SoakCommitDiagnostics)$' ./core/internal/server
```
