# 0029 之后的网页预检

2027-01-02 UTC，基线为已依次快进的 [#253](https://github.com/CZ3700/LAIAI-API/pull/253) 和 [#254](https://github.com/CZ3700/LAIAI-API/pull/254)，主线 `4b9ba027`。见[网页验收](2027-01-01-marketplace.md)、[原发布与恢复步骤](2027-01-01-web-release.md)、[网页 CI](https://github.com/CZ3700/LAIAI-API/actions/runs/53179724393)、[首次组合 CI](https://github.com/CZ3700/LAIAI-API/actions/runs/53180958119)。本批版本、CI、切换及观测结果记在[修正 PR](https://github.com/CZ3700/LAIAI-API/pulls?q=head%3Acodex%2Frelay-web-verify)。

## 复现与修正

02:01 UTC 对 4b9ba027 的生产 check 在比对服务配置时停止，未切换，仍运行 12f4ad19。前次空库演练采用 Compose 默认模式。0029 的 start_apps 以 verify 启动双网关、管理端和工作进程。缺少这一覆盖时，默认 auto 会让预期摘要与在役配置不同。

在独立 Linux arm64 Docker 29.2.1、Compose 5.1.3 的一次性测试栈初始化空库后，按 0029 的启动方式仅为应用指定 verify。用原脚本检查时复现配置不符，四个应用摘要不同，入口、PostgreSQL 和 Redis 摘要一致。改用同一覆盖计算只读 config 摘要后，隔离 check 通过。脚本还逐个确认实际应用模式，缺值、auto、其他配置差异都要停止。保留全部服务摘要、实例、就绪和恢复检查。未修改在役配置、Compose 定义、网页、费率、权限或业务数据。

## 验收与限制

- `cd scripts/relay-conformance/upgrade && python3 -B -m unittest test_production` 新增两项回归先失败，修正后 12 项通过。
- 仓库根目录 `make relay-evidence-test` 通过 34 组共 509 项和基准判定自检。
- 用同一隔离栈对完整候选执行 check、apply、重复 apply、recover、重复 recover、再次 apply、check。核对六个非入口实例的 ID、镜像、启动时间和重启数，确认切换及恢复均可读取新旧散列资产。结果随本批 PR 记录。
- 生产仍须核准最终提交并重新通过现场 check。只允许替换网页入口，异常按原步骤恢复。演练不覆盖真实供应商扣费、手机真机或独立的后端长稳判定。
