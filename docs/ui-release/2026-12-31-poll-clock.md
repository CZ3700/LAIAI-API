# 轮询时钟回拨与重复领取

[合并候选](https://github.com/CZ3700/LAIAI-API/pulls?q=is%3Apr+head%3Acodex%2Frelay-ui-clock)从 [#250 的 845c42c4](https://github.com/CZ3700/LAIAI-API/pull/250) 继续。目标为 main，包含 #244、#246、#247、#248、#249 和 #250 的改动。[按分支定位检查](https://github.com/CZ3700/LAIAI-API/actions/workflows/ci.yml?query=branch%3Acodex%2Frelay-ui-clock)，按最终提交号核对 PR 与手动全量任务。上游成功不能代替本次检查。

## 复现与修正

- 在隔离的 Linux arm64 虚拟机，PostgreSQL 16.16 使用同步落盘。对照实验发现系统时间相对单调时钟曾回拨约 3.36 秒。原先扫描开始时固定到期截止值，进度提交后新排定的下次轮询时间可能仍在该值之前。两次千任务对照分别领取 1,097 和 1,068 件。
- 在独立 PostgreSQL 测试 schema 中，用触发器把第一次写回的下次轮询时间设在一分钟前，用 520 件任务跨越两个完整页。基线的完整扫描与提前扫描都发起 1,032 次请求，只有末尾 8 件只推进一次。现在每轮只记住本轮成功领取过的任务 ID。只有后续页命中过去已领取的 ID，才在数据库重新排除这些 ID 并按租户轮转补齐。两条路径各连续两轮均每轮 520 次、每项恰好推进一次，租约全部释放，下一轮仍可继续。该集合在扫描结束时销毁，内存开销随单轮成功领取的数量增长。
- 另一工作进程可能已将任务推迟到当前时间以后。用测试回调模拟回拨前取得的截止值比现在晚一分钟，分别在取页前和取页后将任务推迟 30 秒。旧逻辑两组均多领取并请求一次。取页采用扫描上限与语句时间的较早值，锁内认领再与当前实时时间取较早值。修复后两组均无领取、无请求、无进度变化。显式单任务同步保留原有触发条件。
- 未修改系统时间、生产数据库或生产配置，未增加迁移。保留 16 槽、逐条归属复核、独立提交、租约续期及原始两秒 P95 门槛。

## 专项验证

macOS arm64，Go 1.26.10，隔离 PostgreSQL 16.14。向 `LAIAI_PG_TEST_DSN` 指定可丢弃的本地数据库。测试独立建表并清理。

```sh
go test -race -tags=sonic,integration -count=1 -run '^Test(TaskLoop|PollDueHint|PollBoundDue|PollProgressIsolation|PollScanClockStep|PollPeerBackoff|PollReferenceOwnership|M03)' -v ./core/cmd/core ./core/internal/server
go test -race -tags=sonic -count=1 ./core/cmd/core ./core/internal/task
go vet -tags=sonic,integration ./core/cmd/core ./core/internal/task ./core/internal/server
make relay-evidence-test
```

定向竞态回归通过 91 项（含子用例），无跳过。千件同时到期、直接触发的一轮首次 HTTP P95 为 409 毫秒，最慢 426 毫秒。整理测试后再次执行五组真实数据库用例，25 项（含子用例）通过。任务包与工作进程竞态、相关包静态检查和验收工具自测通过。

## 判定边界

[空扫描后到期试验](../../scripts/relay-conformance/soak/README.md)分别记录直接触发、提前探测、一秒兜底以及普通和竞态构建。额外压测中，把工作进程、模拟上游以及数据库全部绑到同一 Linux 虚拟核，开发中间版普通构建提前探测三轮 P95 为 1.421 到 1.455 秒，竞态构建三轮为 2.518 到 3.422 秒。竞态检测本身在此次 CPU 采样中占显著开销。该组未满足两秒要求，不能作为单核容量承诺。前述数字仅为排查时钟故障时的实测，最终候选的独立复测另行记录。

沿用[发布与恢复方案](2026-12-31-rollout.md)。生产环境的转写绑定、对象存储、供应商付费调用、真机 Safari 和长稳观察分别列明。没有使用未通过、跳过或模拟的项目替代对应的实测。
