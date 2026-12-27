# 使用原始断言对照旧版业务

## 对照注册表和平台渠道

使用与下文历史回放相同的旧版归档 `BASE`、Go 1.26.10 和干净的候选工作树。`PROFILES` 指向尚不存在的输出目录。采集器只给两个版本叠加相同的测试，读编译后的注册表和真实适配器类型。管理接口只在候选版的隔离内存库中运行，内置验证导出两页共 214 条合成平台渠道。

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
