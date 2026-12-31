# 跨轮询的重试间隔与回调

[候选分支](https://github.com/CZ3700/LAIAI-API/pulls?q=is%3Apr+head%3Acodex%2Frelay-ui-progress) 从 [#251 的 762602bf](https://github.com/CZ3700/LAIAI-API/pull/251) 继续，面向 main，依次包含 #244、#246、#247、#248、#249、#250、#251 的改动。按实际提交号分别核对 [PR 检查与手动全量检查](https://github.com/CZ3700/LAIAI-API/actions/workflows/ci.yml?query=branch%3Acodex%2Frelay-ui-progress)。本轮没有更改前端、模型、费率、存储或部署拓扑。

## 发现与复现

- 上一版已能[在单轮内去重](2026-12-31-poll-clock.md)。追加在 Linux arm64、PostgreSQL 16.16 同步落盘环境连续执行工作循环时，虚拟机墙上时钟相对单调时钟先回拨约 3.385 秒，再前进约 3.364 秒。第一轮领取 184 件，后续又领取 821 件。共 1,000 个不同任务，5 个被提前再次查询。这组未通过。
- 在隔离 PostgreSQL 16.14 的测试 schema 内，用触发器将原始授予时间偏移 12 秒，模拟授予租约后回拨，不调整系统时钟。原版本普通请求的下次执行点相对授予时间为 −10,940 毫秒，两条要求等待 60 秒的路径只有 48,007 和 48,016 毫秒。
- 修订期间发现两种旁路。慢请求续租可能缩短原租约，视频增强明确拒收后若使用派发阶段替换的租约推算授予时间，重试会被推迟到约 151 秒。另有真实签名流程的测试证实，收到 429 后的运行中或未知状态回调可让另一工作进程提前发出一次请求。

## 修正后的约束

- 以数据库扫描截止值加本地单调耗时作为时钟下界，授予时可提高该值。原始授予点只计算一次，避免重复计算领任务时的等待，或在续租和视频增强派发后误用新租期。
- 续租不会缩短现有租约。普通进度和带回调的事务路径在数据库当前时刻与上述下界之间取较晚者，叠加间隔并限制在任务期限内。继续校验持有人、租约代次、修订号与有效期。
- 已轮询任务收到排队、运行中或未知状态回调，保留后端安排的下次执行点。未知状态达到上限后收到明确状态可以恢复处理。成功结果仍可及时拉取素材。增强阶段明确拒收后只重试第二阶段。
- 本次只调整尚未发布的 0029。进度函数新增观测时间参数，启动校验和运维布局检查同步要求 11 个参数。生产核对基线为 0028。旧试验环境若已有 10 参数的 0029，不可直接沿用或覆写迁移，须另行处理。发布与恢复遵循[双网关切换方案](2026-12-31-rollout.md)。

## 复测

在 macOS arm64、Go 1.26.10 和隔离 PostgreSQL 16.14 下，使用可丢弃测试库设置 `LAIAI_PG_TEST_DSN`。以下组合保留正常计时和竞态检测。第三条已纳入数据库回归入口。

```sh
go test -count=2 -race -tags=sonic,integration -v ./core/internal/server -run '^Test(PollBackoffAcrossScans|PollPeerBackoff|M03Leases|M08Cascade)$/(retry_after|declined_enhancement_retries_on_poll_schedule|page|claim)$'
go test -count=1 -race -tags=sonic,integration -v ./core/internal/server -run '^Test(M03Leases|M08Cascade|M10Native|PollBackoffAcrossScans|PGVerifyStartupDoesNotMigrate)$/(retry_after|declined_enhancement_retries_on_poll_schedule|unrecognized_statuses_capped|missing-poll-function|poll-without-observation-time)$'
go test -count=1 -race -tags=sonic,integration -v ./core/internal/server -run '^TestPoll(DueHint|ProgressIsolation|ReferenceOwnership|ScanClockStep|PeerBackoff|BackoffAcrossScans)$'
```

定向两轮 8 组通过，追加 5 组边界测试通过，数据库轮询 6 组回归通过。三条命令共 52 项（含子用例），没有跳过。慢请求经历实际续租，60 秒等待没有缩短，短期限任务仍按期限收口，回调未引发提前请求，增强重试未重跑第一阶段，旧函数签名被拦截。跨轮用例使用测试触发器制造确定的偏移，未修改宿主或生产时间。

同机验收还通过了相关包静态检查、迁移 lint、验收工具自测和 16 项升级脚本测试。备份脚本用不同的 Linux UID 建立私有媒体样本，普通 macOS 用户不能执行属主变更。隔离 Linux 虚拟机以独立网络命名空间执行 Makefile 的 release-check 全部命令，使用当前版本完整 infra 目录。加密归档成功、拒绝重复执行、9 个失败用例、数据核对与 37 项脚本测试通过。

本地 `make ci` 通过，服务端 6 组共 984 项通过，26 项依赖外部环境或独立运行的用例条件跳过，跳过项不计为通过。同一份代码使用 PostgreSQL 16.14、16 槽且关闭唤醒，直接触发的首次 HTTP P95 在本地完整检查中为 306.4 毫秒，最大 314.7 毫秒。独立定向竞态运行的 P95 为 610.6 毫秒，最大 636.9 毫秒。以上计时含调度、主库校验、派发和请求到达，不代表真实供应商生成耗时。

服务端定向竞态测试覆盖 42 个顶层用例，共 189 项（含子用例），无跳过。任务、工作进程和迁移三个包的竞态检查均通过。

```sh
go test -count=1 -race -tags=sonic -timeout=12m ./core/internal/task ./core/cmd/core ./core/internal/migrate
go test -tags=sonic,integration -race -count=1 -timeout=30m -v -run '^Test(M03|M04|M05BillingSnapshot|M08|Poll|PGVerifyStartupDoesNotMigrate|MediaLegacy|M10Native)' ./core/internal/server
```

## Linux 限核复核

在隔离 Linux arm64 虚拟机使用 Go 1.26.10、PostgreSQL 16.16（fsync 和同步提交开启）及本地模拟上游。容器与工作树逐文件核对了 1,262 个 core 和迁移文件。两个虚拟核同时承担工作进程、数据库及模拟上游，宿主另有编译与集成测试。测试进程不调整系统时间。

- 回拨、跨进程延后、跨轮退避和进度提交隔离四组竞态回归各运行两次，8/8 通过。单轮探测与跨轮追踪是两种独立的测试。
- [原始空扫实验](../../scripts/relay-conformance/soak/README.md)中，双核普通构建提前探测 3/4 通过，另一次 2.495 秒。竞态构建提前探测及直接触发均 3/4 通过，存在单轮未全部领取的样本。停用探测的一秒兜底竞态对照四轮都超过两秒。同一虚拟核承载三者时，普通构建提前探测 4/4 通过，竞态版本 0/4 通过。
- 在临时测试覆盖层中，初始空扫后将千件任务同时设为到期，保持无进程内唤醒，让原工作循环继续执行至出现 1,000 个不同上游路径或超过九秒。保留原计数和两秒断言。双核普通构建 8 轮中 7 轮 P95 为 1.068～1.298 秒。另一次约 3.384 秒回拨后，任务分 247 和 753 两段执行，P95 为 2.017 秒。8 轮均恰好 1,000 次调用，每条进度只增加一次。竞态版本 5/8 通过。同一虚拟核的普通、竞态版本分别为 2/6、0/6。
- 当回拨打断一轮，恢复后前排短间隔任务可能已合法到期。在另一组追踪中按路径对比首次和后续 HTTP 的单调时间，并对所有间隔不足一秒的请求报错。普通构建 5/6、竞态 3/6 满足原断言。普通版本回拨后有 9 次后续查询，最短间隔为 1.727 秒。竞态版本一轮出现 480 次后续查询。两组均未观察到间隔不足一秒。对每个请求返回 `Retry-After: 60`，普通构建另跑 4 轮，每轮恰好 1,000 次，P95 在 1.218～1.454 秒之间。这组未发生时钟跳变，不替代回拨用例。

以上未满足断言的样本均按失败保留。双核普通版也不能据此外推在宿主争用或系统时钟跳变时稳定达到两秒。生产应单独观测到期等待、处理时延、重试间隔、数据库同步写入及资源余量。

停止本项目的并行编译和集成测试后，在相同双核虚拟机追加 6 轮。仅探测一次的普通、竞态构建各 5/6 通过，分别有一次只领取 458 件、0 件。独立连续工作循环 6/6 通过，每轮 1,000 件各一次，P95 为 0.762～1.441 秒。最后一轮捕捉到约 3.406 秒的回拨，先推进 174 件，时钟恢复后补齐，无重复。其他宿主任务没有中止。这些数字保留实验环境的限制。

手动执行 CI 并选择 `full_pg` 时，独立 Linux 作业使用其原有 PostgreSQL 16 临时服务运行 `idle.py --probe`，普通和竞态各四轮。任一模式失败或跳过都会拒判。增加了服务来源校验及测试，原有本地入口仍只使用显式的 `--pg-bin`。本地已复核工作流语法、两种模式的失败传播与拒绝误用。

## 验收边界

保留 16 个轮询槽位和原有的首查 P95 两秒门槛。不为任意幅度的时钟异常、CPU 饱和或真实供应商耗时作保证。直接触发、空扫后提前探测、关闭探测对照、连续循环和限核诊断分别报告，失败样本不得计入通过。未发起付费请求，不将模拟数据或静态兼容检查当作线上授权、对象写入或真机 Safari 验收。
