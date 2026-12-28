# E02 · 双流进程对照

测试固定从源码编译一个隔离工作进程程序，核对摘要后为每个流新建一个进程。每轮等待两个进程均结束启动阶段，再同时发送两个相互独立的序列。每流 500 条变换，序号从 1 开始，输出内容必须逐字匹配流和轮次。超时或变换错误立即结束当前流，另一流独立完成。每组 1,000 轮，不续跑、不丢失首轮失败。

```sh
export LAIAI_E02_TRIAL="$OUT/worker.jsonl"   # 现有目录中的新绝对路径
go test -tags=sonic -count=1 -timeout=28m -v \
  -run '^Test(StreamTrialVerdicts|E02StreamTrial)$' ./core/internal/adapterhost
python3 -B scripts/relay-conformance/adapters/trial.py "$LAIAI_E02_TRIAL"
unset LAIAI_E02_TRIAL
```

仅在隔离实验环境运行。优先单独复核当前部署架构的二进制，再在并发压力下独立执行。普通回归只测汇总逻辑与功能，不启用本试验。Go 试验和离线复核都在有任一流失败时返回非零。遇到非零仍须复核已生成的完整记录。

- `event_ns` 是整个 `Session.Call` 的墙钟耗时，包含调用前后的校验，事件交换内部仍执行 10 毫秒硬限。长耗时不直接等同于脚本运行时间。记录启动时长和每次调用时长，不收集请求数据。仅调用过的事件进入耗时分位数，成功交付及中断单列。
- `open` 表示会话打开失败，包含可信程序检查、进程、隔离与首次 describe。其余中断包括交换超时、其他变换错误和结果不匹配。两条流在同一轮中都失败，只能证明轮次重叠，不能用来认定调度或外部负载是根因。
- 只测试固定脚本的进程交换和状态连续性。组织级权限、宿主拒绝、派发次数、异常脚本与常规驱动仍由 `TestE02AdapterBoundary` 等用例验证。

## 相同脚本和输入下的双流与四流

```sh
GOMAXPROCS=2 LAIAI_E02_PAIRED="$OUT/paired.jsonl" \
  go test -tags=sonic,relaypressure -count=1 -timeout=28m -v \
  -run '^TestE02PairedStreamTrial$' ./core/internal/adapterhost
python3 -I -B scripts/relay-conformance/adapters/paired.py "$OUT/paired.jsonl"
```

用新文件独立运行。一次构建脚本工作进程，每次打开仍核对其摘要。第 1、3 等奇数轮先双流后四流，偶数轮顺序相反，固定 1,000 轮。每组所有进程结束启动后一起开始，第一、二条流的输入和逐事件校验相同。四流还含第三、四条独立序列，原始序号保留，每组结束必须归还全部名额。一轮最多 3,000 个事件。任一流打开失败、变换错误、超时或结果不对应均令整次失败。发生中断时继续运行其余流和后续轮次，保留中断位置，复算所有原始行。不能把停发的剩余事件算作有效交付。

`paired_streams` 比较相同的两条主流，`four_extra` 单列另外两条流。`interruptions` 的 `step=0` 表示未能打开，否则为首个失败的事件序号。`wall_over_budget` 记录整个调用超过 10 毫秒的数量，包括交换前后校验、调度及超时后的清理。原有 10 毫秒交换时限单独在宿主强制执行。该组不替代原双流测试或真实业务链。

## 同一网关的签名流和普通对话

仅在临时 PostgreSQL 测试库设置 `LAIAI_PG_TEST_DSN`，不要传入任何业务凭据。下列两步分别跑 3 轮和 1,000 轮。短测不能替代完整试验。

```sh
test -n "$LAIAI_PG_TEST_DSN"
for mode in smoke full
do
  GOMAXPROCS=2 LAIAI_E02_GATEWAY="$mode" go test -tags=sonic,relaypressure -timeout=28m -count=1 -v \
    -run '^TestE02Mixed(FrameChecks|Gateway)$' ./core/internal/server || exit $?
done
```

在[混合流量测试](../../../core/internal/server/extension_pressure_test.go)中，用同一 HTTP 网关、两个组织、独立的签名脚本进程和本机模拟上游。每轮的两条流先到达模拟上游，再发一条内置驱动的普通 JSON 请求。当普通请求到达模拟上游时，两条流必须同时在途，此时释放事件。等待屏障只用于构造并发，不能把该实验解释为首帧速度对照。

完整试验应有 1,000 个并发轮次、2,000 条各 500 帧的完整流与结束标记、1,000 份正确的普通回答以及 3,000 次唯一派发。核对事件次序、内容与终态、客户端请求与组织、尝试、日志、冻结、实扣及补差，并检查结算漂移、活动槽与记录丢弃。`complete_stream_frames` 只计完整流的帧，部分流单列，不伪装成零交付。每轮都保留，异常不中途替换。使用合成内容和回环入口，不覆盖真实云供应商、跨机网络或生产吞吐。

## 宿主逐帧开销

```sh
GOMAXPROCS=1 go test -tags=sonic -run '^$' -bench '^BenchmarkE02EventHost$' \
  -benchtime=4000x -count=8 -benchmem ./core/internal/adapterhost
```

分别使用 64 和 2,048 个 ASCII 字符作为文本。保留输入和回包校验、帧写入时限、监控和状态确认。输入交给内存写入器，重复读取相同的有效事件。此处不执行 JS 或实际管道传输。跨版本比较时将同一份基准通过测试覆盖文件加入旧提交，交替次序运行。独立进程的 1,000 轮结论保持分开。

## 固定 CPU 分配与签名流中断

使用[四段对照](cpu_pair.py)判断共享计算资源时的交付情况。要求一次性 Linux 试验环境，网络空间内只有回环，普通用户可用逻辑 CPU 0 至 7，Go 依赖全部离线可用。`PG_BIN` 为 PostgreSQL 16 工具目录。指定空白的新输出路径，不能位于仓库内。

```sh
D=scripts/relay-conformance/adapters
python3 -I -B "$D/cpu_pair.py" "$OUT" --pg-bin "$PG_BIN"
python3 -I -B "$D/cpu_pair.py" "$OUT" --verify
```

网关、回环上游和继承设置的工作进程使用 4、5，PostgreSQL 使用 0、1。背景进程运行仓库的 `BenchmarkSnapCacheReadParallel`，使用 4、5 或 6、7。先共用、再分开、再分开、最后共用，每段 1,000 轮，预先固定顺序，共用同一对编译产物。每段重启网关和数据库。持续记录计时起止间背景进程消耗的 CPU 秒数。两组都限制在两个逻辑核，不承诺得到过量分配的宿主机物理核心。

每段读取两条签名流和一条普通请求的完成数、部分帧、派发、持有、实扣、日志和原始错误类别。报告以四段全过为通过条件。工作进程中断会使报告为失败并返回 1。缺样本、缺记账、不完整并发、背景进程早退或 CPU 时间异常会中止，不可当通过。原始事件只保留测试计数行和完整输出的摘要。`--verify` 复算时也须检查退出码和报告，保留失败样本。此实验不改变 10 毫秒事件时限、隔离策略或生产配置。

### 同时核对可用核心数

为网关和两个独立扩展工作进程增加可调度核心，核对是否仍会发生中断。使用新的 `WIDTH_OUT` 路径，在采集和复核时都指定 `--width`。

```sh
python3 -I -B "$D/cpu_pair.py" "$WIDTH_OUT" --pg-bin "$PG_BIN" --width
python3 -I -B "$D/cpu_pair.py" "$WIDTH_OUT" --verify --width
```

| 段序 | 网关允许的逻辑 CPU | 后台运算允许的逻辑 CPU |
| --- | --- | --- |
| 1、8 | 4、5 | 4、5 |
| 2、7 | 2、3、4、5 | 6、7 |
| 3、6 | 2、3、4、5 | 4、5 |
| 4、5 | 4、5 | 6、7 |

后台运算的核数不变，数据库仍只用 0、1。网关与后台进程的 `GOMAXPROCS` 均为 2，独立工作进程各为 1。这里改变的是 Linux 允许进程运行的 CPU 集合。实际可用算力仍受宿主调度影响。先固定八段顺序，八段均须完整交付。部分交付、变换超时、工作进程不可用、失败与无效结果分别保留，其中部分交付可能与错误类别重叠。按采集时的提交复算，不将不同版本或不同布局的结果合并。
