# 内核验收入口

仅在本地可丢弃环境使用，测试自建数据与临时账号。不要填生产库或真实上游凭据。默认从仓库根目录运行，需 Go 1.26.10 及 Python 3.9 以上。查阅 [路由盘点](inventory/README.md) 可复验参考仓库注册表。

`make relay-evidence-test` 单独运行离线反例和统计门禁自测。`make relay-conformance` 在此前提下执行 113 项清单，要求 `LAIAI_PG_TEST_DSN` 指向可丢弃的独立 PostgreSQL。现有 CI 的 PostgreSQL 16 迁移冒烟完成后运行同一目标。清单固定原 24 项与计划 89 项的组别、包名和测试名称，改名要同步复核原断言及清单摘要。Go 事件必须出现且先运行后通过，任何包失败、提前结束、子项跳过或重复执行均不接受。这个目标不接真实厂商，SDK、代理、长稳和三方性能试验分开运行。

`make relay-pg-regressions` 在同一个可丢弃的 PostgreSQL 服务上单独运行用量保留、并发重算、汇总写入失败恢复、迁移锁、只读启动和空闲调度回归。该目标启用 Go 竞态检测。缺失、跳过、重复、未完成或包失败都会让检查失败。它的范围与清单摘要单列，保留原 113 项的比较口径。

这批回归还覆盖[行锁等待后的任务归属](../../docs/relay-kernel/锁等待与任务归属.md)。四个用例分别检查准入、轮询、续期与回调。在释放阻塞行之前必须从数据库中观察到对应的等待关系。

追加清单的前 15 个顶层测试还包括 5 个场景，分别检查[后台响应、素材派发](../../docs/relay-kernel/异步响应与素材等待.md)、[回调发送前的归属](../../docs/relay-kernel/客户回调派发.md)、[同批任务的独立认领](../../docs/relay-kernel/轮询并发认领.md)和[不足整批的任务补位](../../docs/relay-kernel/轮询批量与查询开销.md)。原固定清单仍为 113 项。等锁断言共用同一套数据库时间与实际阻塞关系检查。另见[排空时的逐笔核对](../../docs/relay-kernel/排空时的逐笔核对.md)和[失败位置诊断](../../docs/relay-kernel/排空与失败定位.md)。

第 16 至 22 项覆盖[轮询进度提交](../../docs/relay-kernel/轮询进度提交.md)、[结算回执](../../docs/relay-kernel/实时扣款与流水回执.md)、[补差与流水](../../docs/relay-kernel/补差与流水确认.md)以及[冻结、边界、竞争和中止](../../docs/relay-kernel/预留语句边界.md)。[组合验收记录](../../docs/relay-kernel/组合验收与放行.md)列出这批测试名称。

第 23 至 25 项覆盖[直接派发与接管时序](../../docs/relay-kernel/直接派发与接管时序.md)。[双连接池续期选举](../../core/internal/relay/credential_pg_test.go)、[主库派发权限](../../core/internal/relay/dispatch_authority_test.go)和[授权复查时接管并暂停](../../core/internal/relay/dispatch_enrollment_pg_test.go)分别验证租约归属、即时撤销和交错操作。追加清单现有 server 包 22 项、relay 包 3 项。按[独立回归清单](gate.py)中的包名和顶层测试名逐项比对，保留原 113 项的独立结果。

```sh
python3 -B scripts/relay-conformance/gate.py --pg-regressions --race --out /tmp/relay-pg-regressions.json
python3 -B scripts/relay-conformance/gate.py --items G1 R01 R02 --out /tmp/relay-smoke.json
python3 -B scripts/relay-conformance/gate.py --items E05 E06 E07 E08 E09 E10 --race
python3 -B scripts/relay-conformance/gate.py --out /tmp/relay-kernel.json
python3 -B scripts/relay-conformance/gate.py --workspace --race --out /tmp/relay-workspace.json
(cd scripts/relay-conformance && python3 -B -m unittest test_gate.py)
python3 -B scripts/relay-conformance/benchmark_gate.py --self-test
```

`cases.tsv` 固定列出 24 个既有基线和 89 个计划测试，覆盖 P01–P13、R01–R14、M01–M14、E01–E10。全量验收需 `LAIAI_PG_TEST_DSN` 指向可创建临时 schema 的隔离库。可选分组只表示所选范围。进程非零、未执行、重复、跳过子项、包未结束都会失败。客户端记录与性能结果单独保存。

`--workspace` 把同一份 113 项断言应用到两个 Go 模块的完整测试事件流，与 `--items` 互斥。采用 `-count=1 -p=2 -timeout=85m`，竞态检查另加 `--race`。该模式只继承以 `LAIAI_` 开头的环境变量中的测试库连接与 `LAIAI_TEST_CADDY`。其他专用采集程序和厂商冒烟需独立执行。

报告分开统计包、顶层和子测试，额外标出没有失败用例却失败的包。遇到诊断标记只记录类别、仓库内竞态源码位置和退出状态。不会归档原始输出、子测试输入或测试账号。`packages_without_failed_test` 非空时仍按失败处理。缺少诊断标记时原因未定，不能据此排除竞态。

`benchmark_gate.py` 分析成对场景结果。自测仅验证统计程序。缺少相同配置、足够轮数、请求数、池预算或正确性数据时，不能据此宣布性能达标。功能测试也不能替代真实供应商、长时间稳定性和受控负载验收。

## 本地和 CI 的测试分组

`make test` 保留 `sonic`、单次执行和两个模块。先验证[分组器](ci/groups.go)，再由 `go list` 解析选择的包。仅 `core/internal/server` 编译一次测试二进制，在源包目录执行。普通构建 6 组，竞态构建 24 组，均按顶层名称排序后轮转分配，组内使用原测试二进制的执行顺序。每组单独保留 10 分钟超时。其他包继续直接运行 `go test`。固定测试清单、负载验收和单用例超时保持不变。

```sh
go run scripts/relay-conformance/ci/groups.go -race ./core/... ./relay/...
go run scripts/relay-conformance/ci/groups.go -race ./core/internal/server
```

每组依次执行，逐条核对顶层开始、通过或跳过，检查子测试失败和进程返回。每个顶层名称只能出现在一组。跳过单列，不能作为外部供应商验收。清单为空、无法解析、少跑、多跑、重复执行、缺少结束事件或进程失败都会阻断。分组进程不会输出原始测试正文，定位失败时在隔离环境直接按顶层名称单跑。组与组之间不共享进程缓存，另用 `gate.py --workspace --race` 验证整包长时间共存时的行为。两份结果分别保留。

## 厂商任务的独立对照

[mj-proxy 创建与首次查询](midjourney/README.md)包含 17 个场景。新旧入口、上游受理证据、首次查询和两种身份的结果分别记录。核对拒绝与待确认时保留上游实际派发次数。

[Suno 原生任务](native-tasks/README.md)对照两种动作的单查、批查、归属、终态绑定和回执丢失后的同键重放。未确认任务单独记账。

[同一提交的跨网关对照](workflows/README.md)复算七组渠道与各项任务的原始观测。区分同一编号下不同配置、默认与启用行为、部分交付和未确认结果。

[插件渠道的声明式文本响应](choice/README.md)单独对照参考编号 61 的转发声明。用连续及每项独立运行分别检查故障后的行为与单一响应的判定。

[旧版渠道独立对照](dialects/README.md)对 PaLM、旧版文心 RPC、智谱 v3 分别验证历史轮次、流式、鉴权和错误。后续的 Gemini、千帆 v2 及智谱 v4 另计。

## 进程扩展长尾

[双流进程对照](adapters/README.md)固定 1,000 轮，每轮两个独立进程各 500 次变换。保留超预算中断和启动失败。

## 历史行为

[原始断言对照](history/README.md)在两套独立临时库中使用旧版 798 项清单复核。按原断言、旧常量预热和已移除的内部接口分别报告。成功采集不等于兼容性通过。

## 本地摘流演练

安装 Caddy 并将命令置于 `PATH`。`LAIAI_TEST_CADDY=1 go test -tags=sonic -count=1 ./core/cmd/core ./core/internal/server -run '^Test(E09|E05|Shutdown)'` 会使用临时环回端口及私有管理套接字加载项目代理配置，只替换地址解析目标。覆盖存量 SSE、升级连接、提交回填、客户端取消、传输、热加载及不可重放请求。独立运行 `TestE09Drain` 只表示直连演练。

发布前先保证其他实例健康且有余量，在服务发现移除目标并核验流量已经切走。动态 DNS 的刷新与探针隔离。随后发退出信号，核对旧连接、在途任务和尝试记录。超过宽限期会报告剩余工作并取消，仍保留独立的收尾时间。恢复时先确认主库、必需协调器、已发布快照和工作进程就绪，再把流量加回。`/healthz` 仅检查进程，能否接流量使用 `/readyz`。
