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

## 宿主逐帧开销

```sh
GOMAXPROCS=1 go test -tags=sonic -run '^$' -bench '^BenchmarkE02EventHost$' \
  -benchtime=4000x -count=8 -benchmem ./core/internal/adapterhost
```

分别使用 64 和 2,048 个 ASCII 字符作为文本。保留输入和回包校验、帧写入时限、监控和状态确认。输入交给内存写入器，重复读取相同的有效事件。此处不执行 JS 或实际管道传输。跨版本比较时将同一份基准通过测试覆盖文件加入旧提交，交替次序运行。独立进程的 1,000 轮结论保持分开。
