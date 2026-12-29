# 使用原始断言对照旧版业务

## 四条任务入口的重复提交

用相同[观察代码](task_headers_test.go.txt)比较带与不带 `Idempotency-Key` 的同体提交。使用两份隔离测试库，按场景另建 schema。每次上游创建给独立编号。新版本增加显式启用模型与组织的对照。每组仅计创建及一次重放，不包括故障恢复、终态、实际扣款与成片交付。

```sh
H=scripts/relay-conformance/history/task_headers.py
args=(--base "$BASE" --candidate "$CANDIDATE" --pg-bin "$PG_BIN" --out "$OUT")
python3 -B "$H" "${args[@]}"
python3 -B "$H" "${args[@]}" --verify
python3 -B -m unittest discover -s scripts/relay-conformance/history
```

原始归档、干净的候选工作树、原生 PostgreSQL 16 程序目录和未占用的输出目录分别传入。验证脚本只启动临时本地库，复算时检查版本、程序和原始记录摘要。报告不保留原文、凭据或订单编号。对照结果要求原版带相同键仍发起两次，新版默认带键被拒、显式启用只创建一次。将这些断言当成版本差异检查，不能计为两版功能没有变化。

## 对照注册表和平台渠道

使用与下文历史回放相同的旧版归档 `BASE`、Go 1.26.10 和干净的候选工作树。`PROFILES` 指向尚不存在的输出目录。采集器只给两个版本叠加相同的测试，读编译后的注册表和真实适配器类型。管理接口只在候选版的隔离内存库中运行，内置验证导出两页共 215 条合成平台渠道，其中 7 条与新增的固定协议或任务渠道同名。

```sh
P=scripts/relay-conformance/history/providers.py
python3 -B "$P" --base "$BASE" --out "$PROFILES"
python3 -B "$P" --base "$BASE" --out "$PROFILES" --verify
python3 -B "$P" --base "$BASE" --out "$PROFILES" --verify --inventory "$PROFILES/synthetic.json"
```

第三条是预期退出 1 的反例。`synthetic.json` 是合成数据。若另有经授权的隔离副本，使用与证据一致的候选构建，在配置静止时从 `GET /api/admin/extensions/compatibility?after=0` 开始，将各页完整返回对象依次放进一个本地 JSON 数组。按 `next_after` 取下一页，直到值为 0。每页最多 200 条。使用 `--inventory` 指定该文件，不要填管理令牌、原始渠道表、连接地址或密钥。不会访问任何服务器。该输入只允许 `channels` 与 `next_after`，行字段限 `id`、`provider`、`converter`、`resolution`。不得把真实清单提交进仓库。仅在本地输出编号、分类和计数。

| 处理建议 | 判断范围 |
| --- | --- |
| `registered`、`explicit`、`compatible_alias` | 在两版注册档案与共同合法转换器的检查中保留原选择。仍需核对模型、转发规则、权限、计费与实际投递。 |
| `declare_protocol` | 无明确内置协议。先核实上游，确认是 OpenAI Chat 兼容时才可显式声明 `none`，其他协议按实际转换器或已审核的签名版本处理。不得批量默认为兼容。 |
| `name_collision` | 新内置名称可能和旧自定义渠道重名。先核实凭据形态、所属平台、地址和原业务协议。即使已填转换器仍复核。 |
| `new_converter`、`invalid_converter` | 原版不认识该转换器，或候选也不支持。重新声明并用独立样本验证，不能带入原池。 |

退出 0 只表示该层检查通过。清单仍有待确认项、版本漂移、缺页、重复 ID、来源不符或数据异常都返回非零。按原版和候选分开保留证据。编号可以有缺口，离线工具无法证明导出者没有删掉行、起始游标正确或导出期间没有修改。对照隔离副本中的平台总数和构建标识后再复核。组织自有渠道不在此接口内。

### 升级副本中的平台与组织渠道

管理员接口只列平台渠道。需要覆盖组织渠道时，使用隔离 PostgreSQL 副本和只读事务执行[清单投影](channel_snapshot.sql)。该 SQL 在一条语句内分开计数，按渠道编号排序，包括停用行。只读 `id`、`owner_org_id`、`provider`、`converter` 四列。导出时将归属转换为平台或组织，不包含组织编号、地址、凭据、显示名称和配置。若渠道自定义名称仍含敏感信息，按受限文件保管。以下占位符只适用于一次性隔离副本。将 `COPY_SOCKET` 和 `COPY_PORT` 绑定到临时 Unix 套接字和该副本端口，`COPY_USER` 仅能读取上述四列。不要连接业务数据库。

```sh
set -eu
umask 077
snapdir=$(mktemp -d)
psql -X -Atq -v ON_ERROR_STOP=1 -h "$COPY_SOCKET" -p "$COPY_PORT" -U "$COPY_USER" -d "$COPY_DB" \
  -c 'BEGIN READ ONLY' -f scripts/relay-conformance/history/channel_snapshot.sql -c 'COMMIT' \
  > "$snapdir/channels.json"
python3 -B "$P" --base "$BASE" --out "$PROFILES" --verify --snapshot "$snapdir/channels.json"
```

离线工具拒绝不完整的分组计数、缺失或多余字段、顺序异常和大于 8 MiB 的输入。不能截断后复核。仅输出渠道号、归属类型、判断与计数。`--snapshot` 与 `--inventory` 分别核对数据库配置与候选接口的判定，两者独立运行。快照并非签名，需另核原始摘要和来源。升级前后分别导出同一批数据。出现任何待确认项都不得据此批准放量。`TestPGChannelUpgradeProjection` 在临时库里对同一批 201 个平台渠道和 6 个停用的组织渠道执行两次投影，要求升级前后逐字节一致。

### 旧任务和账本

[账本投影](ledger_snapshot.sql)只使用迁移 0015 已有的列。仅在明确授权的静止隔离副本执行。本地临时测试库与真实副本分开。连接变量指向隔离 Unix 套接字。只读角色需能读取完整的四张表 `ledger_accounts`、`ledger_journal`、`ledger_holds` 和 `tasks` 中本查询涉及的列。若启用了行级筛选，需先确认完整性。查询涉及全表聚合和关联，在同一条语句里核对所有组织，不写入任何数据。非只读事务拿不到报告。

在副本升级前执行以下导出。保持业务进程停写且不切换数据库和搜索路径，完成独立的迁移演练后再导出第二份。变量在同一个 shell 下使用。脚本本身不连接数据库。

```sh
set -eu
umask 077
snapdir=$(mktemp -d)
D=scripts/relay-conformance/history
export_ledger_counts() {
  psql -X -Atq -v ON_ERROR_STOP=1 -h "$COPY_SOCKET" -p "$COPY_PORT" -U "$COPY_READER" -d "$COPY_DB" \
    -c 'BEGIN READ ONLY' -f "$D/ledger_snapshot.sql" -c 'COMMIT' > "$1"
  test -s "$1"
}
export_ledger_counts "$snapdir/before.json"
```

副本迁移完成后，业务进程保持停写。

```sh
export_ledger_counts "$snapdir/after.json"
python3 -I -B "$D/ledger_snapshot.py" --before "$snapdir/before.json" --after "$snapdir/after.json"
```

| 退出码 | 结果 | 处理 |
| --- | --- | --- |
| 0 | `consistent` | 两份报告计数相同，本次未发现列出的异常和在途项目。仍要核对备份、旧列摘要和受理凭据。 |
| 1 | `in_flight` | 两侧相同且没有列出的异常，但仍有活动冻结或排队、运行中的任务。保留兼容进程，独立验证收尾和排空。 |
| 1 | `review` | 发现计数变化、异常或四张表全部为空。即便升级后某个异常消失也要追溯。 |
| 2 | `invalid` | 两份是同一文件、缺文件、字段或计数不合法等。确认文件来自规定的两个时点，重新导出。 |

- `missing_accounts` 包含只有历史流水或已关闭冻结的缺失账户。`posted_drift` 和 `held_drift` 只统计存在的账户，按账户核对入账、活动冻结差额，不能在不同账户间抵消。
- `invalid_holds` 统计状态、金额异常。`capture_mismatch` 按冻结核对实扣流水条数、金额、账户与引用。零消费不写实扣流水，超额补扣用独立的借记流水。`orphan_captures` 按流水统计没有对应冻结的实扣。
- `task_binding` 检查任务、冻结、账户类型、组织与引用。`task_state` 只核对已正确绑定的任务。`unbound_active_tasks` 反查未关联任务的活动任务冻结。不同计数有交集。历史导入、特殊过账或归档也可能需要复核，不能自动作坏账判断。
- 只出 15 个计数和格式版本。不能根据计数相同推断每一行、金额、凭据归属或外部受理状态完全相同。发现异常请按[旧版空账户核对](../../../docs/relay-kernel/验证与回退.md#旧版空账户和无法归属的冻结)逐笔处理，不自动重放或调整资金。

在一次性测试库中执行 `go test -tags=sonic -race -count=1 -run '^TestPG(Ledger|Channel)UpgradeProjection$' ./core/internal/server`。另在本目录执行 `python3 -B -m unittest test_ledger_snapshot`。

## 独立复核服务器检出与主线

见[版本和判定范围](../../../docs/relay-kernel/三份历史版本的独立回放.md)。`--snapshot` 省略时仍选原版 `be8e3184`。新增两份完整清单，每份均使用新目录、新库和本版的源码。复算时再次指定同一份清单。若需强制每项均过且子项一致，复算命令另加 `--require-unchanged`。选用这两份清单时不能传入只适用于原版输入的 `--valid-inputs`。

在下文的隔离环境中执行。Git 仓库须含三个完整提交及其树。命令不读取正式服务器。

```sh
set -eu
H=scripts/relay-conformance/history/history.py
for snapshot in checkout-0fa5bc7e main-d1d265d2; do
    base=$(mktemp -d)
    out=$(mktemp -d)/history
    git archive "${snapshot#*-}" core relay migrations go.work go.work.sum | tar -x -C "$base"
    python3 -B "$H" --snapshot "$snapshot" --base "$base" --out "$out" --pg-bin "$PG_BIN"
    python3 -B "$H" --snapshot "$snapshot" --base "$base" --out "$out" --verify
done
```

### 历史服务端提前退出时的逐项对照

`checkout-0fa5bc7e` 的旧服务端测试共享初始化逻辑。一个用例导致进程提前退出时，包内其余用例不会启动。整包回放仍按缺失处理。需要另外对照时，使用新的空目录。在两侧均预先选定逐项模式，保留原始测试、旧表定义和相同的环境隔离。此模式仅适用于该历史检出，不能与原版的有效输入对照混用。

```sh
H=scripts/relay-conformance/history/history.py
base=$(mktemp -d)
out=$(mktemp -d)/isolated
git archive 0fa5bc7e3863eb3070eed2dd1d0b2a0042d67cd2 core relay migrations go.work go.work.sum | tar -x -C "$base"
python3 -B "$H" --snapshot checkout-0fa5bc7e --base "$base" --out "$out" --isolate-server --pg-bin "$PG_BIN"
python3 -B "$H" --snapshot checkout-0fa5bc7e --base "$base" --out "$out" --isolate-server --verify
```

先单独编译该版本的服务端测试。除 `core/internal/server` 外，其余包仍用 `go test` 运行。服务端按已登记名称排序，每个顶层用例在新进程中执行一次。两侧各 355 次，不按照失败结果选择重试。每侧各使用自己的临时 PostgreSQL 实例，服务端用例内的 SQLite 仍按原测试初始化。记录各进程的退出状态和已保留的事件数，事件只含包名、测试名和状态。复核时需使用相同选项。任何漏项、位置不符、额外运行或退出状态冲突都会阻止出具结果。逐项模式改变了进程边界，不能证明所有用例在一个进程中按原顺序运行也会通过。

### 单独查看缺少包结束事件的记录

标准回放会拒绝缺少包结束事件的运行。仅针对 `checkout-0fa5bc7e` 的逐项模式，可用以下只读诊断。保留最初的清单及其独立记录的 SHA-256，结果文件置于归档目录之外。

```sh
D=scripts/relay-conformance/history/interrupted.py
args=(--base "$base" --candidate "$candidate" --archive "$out" --manifest-sha256 "$digest" --report "$report")
python3 -B "$D" "${args[@]}"
python3 -B "$D" "${args[@]}" --verify
```

`candidate` 是采集时的干净工作树。诊断工具和当时的 `history.py` 必须使用相同的采集器摘要。正常报告和复核均以 **3** 退出并写明 `INCOMPLETE`，不满足要求则拒绝生成结果。诊断只识别独立进程返回 1、包已启动、指定用例启动并报告失败、没有包结束事件的记录。可有一个同父且启动后失败的子用例。其他进程仍需通过完整的事件校验。诊断不生成缺失的包事件，不计算为普通失败或通过，不改变原严格命令的结果。

## 历史回放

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

## 另跑相同有效输入

对出现差异的用例另选 24 项，验证在两版都能表达、上游回包完整的条件下，调用链是否仍能完成。两版都在临时目录使用[同一份测试样本变更](fixtures.diff)，不写入任何业务代码或源工作树。输入、返回数据及依赖这些具体值的期望会一起对齐。比如两个输入对应两个向量，音频核对有效字节，建单拒绝包含明确未受理标志，工具样本只含函数。更换这些前提不能证明旧调用无需适配。

```sh
VALID=$(mktemp -d)/controls
python3 -B "$H" --base "$BASE" --pg-bin "$PG_BIN" --out "$VALID" --valid-inputs
python3 -B "$H" --base "$BASE" --out "$VALID" --valid-inputs --verify
```

该模式使用独立清单、修订摘要与 `controls_passed` 字段。两侧 24 项都通过且子用例一致才返回 0。与原始断言归档混用、样本变更、缺项或重复项会使复核失败。不能和 `--require-unchanged` 合用。

## 单独复核已更换的内部接口

需要可执行的 `redis-server`。每次只启一个不监听 TCP、没有持久化的测试实例，每个用例独占数据库编号。故障组先确认 Redis 可用，再关闭本用例的客户端。该场景只能代表计数器报错。不能替代网络抖动、提交回执丢失及恢复测试。

```sh
BOUND=$(mktemp -d)/bindings
B=scripts/relay-conformance/history/bindings.py
python3 -B "$B" --base "$BASE" --candidate "$CANDIDATE" --out "$BOUND"
python3 -B "$B" --base "$BASE" --candidate "$CANDIDATE" --out "$BOUND" --verify
```

`CANDIDATE` 指向待测的干净工作树。省略 `--candidate` 时使用脚本所在工作树。旧侧单独编译五个原始文件共 16 项。候选侧用测试覆盖层映射 15 项的入口，条件和失败断言保留，旧的零上限计数器空表检查改读独占库的键数。熔断改用真实的目标许可，TPM 按键、组织、模型和分钟窗口对齐最新有效票据。旧 picker 在全熔断时无条件重开，没有同义入口，单列未编译。两边执行 `-race`。

退出 0 表示采集和归因可复核。业务差异看 `summary.json` 的 `counts`、`rows` 和 `reasons`。绑定变更、断言清单、测试树、仓库版本、事件摘要、跳过、崩溃、竞态、私有实例故障和未归类失败均单独检查。日志只写测试名、终态和固定原因类别。这批结果不回填 798 项原样回放。
