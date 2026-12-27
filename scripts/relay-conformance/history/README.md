# 使用原始断言对照旧版业务

使用 `be8e318` 的整个测试清单，对照旧版与当前内核。在本地普通用户、干净的候选工作树中运行。需要 Go 1.26.10、已有模块缓存、Git 对象和 PostgreSQL 16 工具。macOS 使用本机回环沙盒，Linux 需预先进入只有回环设备的独立网络命名空间。不要传入生产环境变量或真实密钥。

```sh
set -eu
BASE=$(mktemp -d)
git archive be8e318 core relay migrations go.work go.work.sum | tar -x -C "$BASE"
OUT=$(mktemp -d)/history
H=scripts/relay-conformance/history/history.py
python3 -B "$H" --base "$BASE" --pg-bin "$PG_BIN" --out "$OUT"
python3 -B "$H" --base "$BASE" --out "$OUT" --verify
(cd scripts/relay-conformance/history && python3 -B -m unittest discover)
```

- 对照版本为 `be8e3184b598534195252407383a43fe6a77b6ef`，按 Git 树逐项核验旧版代码、迁移和模块文件。两次运行分别创建空库，本机 Unix 套接字连接，过程结束后删除。真实供应商相关的跳过单独保留。
- 旧版运行 208 个文件的 798 个顶层测试。候选使用 Go `-overlay` 屏蔽新增测试，按旧版文件完整替换现行测试。所有旧断言保持原样。外部模型实测以外还存在两类特殊情况。
- `old-warmup` 包含 `bench_perf_test.go` 的 7 项。只在测试覆盖层中重放旧源码中的 `const sseWatchdogShards = 8` 供预热循环引用。不会恢复旧版实现。这些用例另列。
- `retired-api` 对应 5 个文件中的 16 个顶层测试。旧缓存、熔断及限流实现或测试替身已删除，在候选列标记为 `not-built`。新实现的测试不能替代原断言的结果。
- `manifest.json` 锁定版本、清单、采集程序和两份事件记录。事件只保存包名、用例名与状态，舍弃标准输出。`--verify` 使用相同的源版本及旧档复算。缺项、包提前结束、重复开始或退出状态冲突会报错。
- `summary.json` 按文件和测试列出两侧结果、子用例增减和未通过项。父测试即使通过，只要子用例跳过也记为 `skip`。两侧均通过时仍需核对动态子用例是否变化。顶层测试配对计数不代表包或完整产品通过。
- 默认退出 0 表示成功采集或复算。增加 `--require-unchanged` 才要求每项在两边均通过并拥有相同子用例。跳过、无法编译、历史失败和行为变化均会阻断这一判定。差异分类和核对顺序见[兼容性复核](../../../docs/relay-kernel/旧版兼容性复核.md)。
