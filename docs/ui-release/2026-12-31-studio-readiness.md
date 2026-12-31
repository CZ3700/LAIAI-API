# 创作中心上线前核对（2026-12-31）

候选分支 `codex/relay-ui-supplier` 依赖 [#246](https://github.com/CZ3700/LAIAI-API/pull/246) 的 `88ce1f5a` 和 [#244](https://github.com/CZ3700/LAIAI-API/pull/244)。最终目标为 `main`，基线 `9daf21e7`。按[候选 CI 记录](https://github.com/CZ3700/LAIAI-API/actions/workflows/ci.yml?query=branch%3Acodex%2Frelay-ui-supplier)核对实际提交号和运行步骤。以下记录区分现场配置、隔离回放和真实供应商调用。

## 现场只读结论

核对当日网关和管理服务健康入口均返回 200。主库为 PostgreSQL 16，已记录 11 次迁移，最高 0011。未发现 0028 的 12 张创作表，未保存创作方案、导航或模型覆盖配置。界面预览的工作室、工作流与作品为示例数据。不能将预览、仓库主线或仅能打开网页作为这个环境已上线的证据。

| 项目 | 观察值 | 还需确认 |
| --- | --- | --- |
| 模型与路由 | 公开模型 21 个，逐一对应公开目录，均有启用的平台渠道、凭据配置、分组条件及价格记录 | 凭据能否实际使用、指定组织的授权范围与上游逐模型许可 |
| 可用性 | 截至核对时，近 7 天最近 2000 条以内的汇总中有 2 个公开模型出现过 2xx | 仅代表样本，其他模型缺少成功证据。未提交供应商任务 |
| 转写 | 有效预设 79321 为 `requests/standard`，单价 0.10000000，但未检出转写模型绑定。唯一音频生成模型按时长计费 | 先确定实际转写模型、单位和合同价。不得直接套用预设或朗读费率 |
| 存储 | 应用默认对象存储为关闭状态 | 不能据此判定云端是否有桶。启用持久化前确认权限、跨域、读写和保留策略。连接测试会写对象，本次未执行 |

[固定清单](../../scripts/relay-conformance/upgrade/pg-studio-readiness.sql)由获准的只读通道执行。使用 `psql -XqAtw`，输入该文件原文。事务限制为只读、可重复读，设置查询及锁等待时限，在末尾回滚。固定入口按文件摘要校验。脚本修改后需要另行审核。清单不返回密钥、连接信息、账号、提示词或原始请求记录。不要提交现场输出。

## 修复与回归

- 公开价格源出现负厂商 ID 时，旧版反序列化失败。新实现以十进制标识关联两侧，保留正整数原有范围，避免正负 ID 冲突或让缺失 ID 误用零号厂商。未修改本地厂商主键。
- 公开价目中的 `tier("standard", fixed(0.08))` 曾回落至占位倍率。现按次处理，只有显式 `* image_count` 才按张计费。无法表达的混合或条件固定价阻止该批导入，保留旧目录，避免静默改价。
- 转写误绑 Token 规则曾返回 500，误绑时长规则会上传给模拟上游。现按各渠道的有效计费规则筛选，包括重试。按字符、Token、时长的误配样本均返回 400，未发出上游请求，未冻结资金。可用正按次规则成功结算一次。无规则绑定的旧模型仍需有效的 `TranscriptionPerCall`。
- 对公开目录在本地调用 `BuildModelViewWithOverride`（内置方案、无覆盖）与 `pricing.ComputeCost`（倍率 1）。12 个文本模型按输入 1000、输出 100，6 个视频模型按 720p、5 秒、输出 10000，2 个图像模型按 2048×2048 单张，1 个音频生成模型按 60 秒。全部匹配到预期接口，试算为正。试算没有调用上游，不代表线上实际结算。

### 验证入口

macOS arm64、Go 1.26.10、独立 PostgreSQL 16.14。`LAIAI_PG_TEST_DSN` 仅指向可销毁的本地库。以下测试覆盖目录关联、固定价语义、规则推荐、转写和存储。外部检查仅显式运行公开价目读取，写入临时测试库。该次读取 143 个模型、31 个分档、1 个按次固定价、92 条不同规则、0 个旧倍率回退。数量会随源数据变化。未同步到生产。

```sh
go test -count=1 -race -tags=sonic,integration ./core/internal/{server,pricing,relay} \
  -run '^Test(Playground2026SchemeRelayPG|TranscriptionRuleSuggestion|Audio.*|NewAPI.*|ParseTieredBillingExpr|SyncMarketplace.*|MarketplaceGroupsAggregationAndZeroLeakage|DocsAPI.*|SeedAudio15MigrationProbeGatewayAndBackfill|.*Storage.*|.*Transcription.*)$'
go vet -tags=sonic,integration ./core/internal/{server,pricing,relay}
LAIAI_LIVE_MUX_TEST=1 go test -tags=sonic -count=1 -timeout=2m -v ./core/internal/server -run '^TestLiveMuxLaPricingSync$'
```

Linux arm64 PostgreSQL 16.16 开启 fsync。隔离库执行 [升级与恢复用例](../../scripts/relay-conformance/upgrade/test-pg-volume.sh) 规模 1，通过 0011、0027、0028、0029 四种布局的只读检查、分段与直接升级、两轮备份恢复和六个反例。现场数据库未迁移。

## 更新轮询依赖后的组合复验

首版 `73f09cd5` 的[完整 CI](https://github.com/CZ3700/LAIAI-API/actions/runs/52882794666) 通过了 5 个作业，但同一轮询实现所在的[上游竞态作业](https://github.com/CZ3700/LAIAI-API/actions/runs/52881194071/job/163710179775)首次请求 P95 达到 2.014 秒。保留这次失败，改用 `88ce1f5a`。该版本合并原生任务的初次查询，在准入之后复核任务归属和凭据。没有修改 16 槽、无唤醒和 2 秒门槛。详见[第二轮调整](2026-12-31-poll.md#复测后的第二轮调整)。

依赖版本在 Linux arm64 上将 PG 和测试进程限制在同两核，保留 fsync。原千任务用例普通和竞态交替各 8 轮，全部达标。两组最慢一轮 P95 分别为 0.388 秒、0.742 秒。合并后在 macOS arm64 的隔离库执行下列命令，147 个通过项（含子项），无跳过，千任务 P95 为 0.356 秒，最大 0.370 秒。核对新组合和 CI 时须以 [#247](https://github.com/CZ3700/LAIAI-API/pull/247) 当前提交为准。以上均为本地回环测试。

```sh
go test -race -tags=sonic,integration -count=1 -v ./core/internal/{task,pricing,relay,server} -run '^Test(M03|PollProgressIsolation|PollReferenceOwnership|PGVerifyStartup|DirectSlot|LegacyCredentialContinuation|Playground2026SchemeRelayPG|TranscriptionRuleSuggestion|Audio.*|NewAPI.*|ParseTieredBillingExpr|SyncMarketplace.*|MarketplaceGroupsAggregationAndZeroLeakage|DocsAPI.*|SeedAudio15MigrationProbeGatewayAndBackfill|.*Storage.*|.*Transcription.*)'
go vet -tags=sonic,integration ./core/internal/{task,server,pricing,relay}
```

## 放行条件

按[组合验收](2026-12-30-creation.md)与[轮询切换说明](2026-12-31-poll.md)安排。当前环境不能直接切换候选。由负责人确认最终提交和完整 CI，取得变更批准后，先排空并验证可恢复备份，再升级到 0029。核对真实授权和费率、存储及媒体访问，缺少条件的能力保持关闭。禁止在新库直接启动只接受旧版本的镜像。出现误扣、越权、持久化失败或租约异常时停止切流并按恢复手册处置。

本批未执行收费请求、真机 Safari、真实存储写入、生产发布或上线观察。
