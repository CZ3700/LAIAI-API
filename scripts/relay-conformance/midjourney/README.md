# G2 · mj-proxy 创建与首次查询

在相同 17 组 HTTP 输入下，独立采集旧版、候选默认入口、候选启用 `midjourney` 的入口、New API rc.53 的 2 和 5 两种渠道。两个参考渠道属于同一个供应商族。每组只有一条可用上游路线。使用 [mj-proxy 的提交语义](https://github.com/novicezk/midjourney-proxy/blob/main/docs/api.md)，场景只覆盖 imagine 和首次查询，其他动作、真实服务、轮询到产物和持续可用性另验。

```sh
python3 -B scripts/relay-conformance/midjourney/mj.py "$OUT" \
  --candidate "$CANDIDATE" --base "$BASE_ARCHIVE" --new-api "$NEW_API" --pg-bin "$PG_BIN"
python3 -B scripts/relay-conformance/midjourney/mj.py "$OUT"
(cd scripts/relay-conformance/midjourney && python3 -B -m unittest discover)
```

- 使用 [固定三方源码](../replay/README.md)和离线 Go 1.26.12。候选工作树须干净。输出路径必须不存在。命令先固化用例与受测版本，测试 overlay 只新增测试文件。macOS 通过系统隔离器仅开放回环和测试套接字，Linux 要求当前网络空间只有回环。没有真实账号或外部调用。各版使用既有路由器测试工厂，按需使用 SQLite，候选开启新工作流时单独启动 PostgreSQL，适合检查 HTTP 行为，不用于比较延迟。
- 合成 LAIAI 渠道允许同时挂起 32 个任务，使排队收据不挤占后续样本的测试机会。用户与第二个测试用户可独立鉴权。每次发起带唯一模拟上游编号的请求，检查路径及速度前缀、渠道头、提示词、受理状态、提交次数；如收到可查询的编号，立即以两个身份各查一次。旧入口可以回源一次查询，工作流也可直接返回库内状态。不会调用图片生成服务。原始消息和身份不写入结果。
- `pass` 要求单次发送、当前身份能按原编号查到可识别的进行中状态、另一身份看不到任务，或匹配明确拒绝与零派发对照。两项队列满拒绝要求没有编号且返回 23。空身份和坏 JSON 要求不派发。首查返回同一编号但无状态单列为 `status_missing`，不宣称查不到该任务。用例间不执行后台轮询，不推断最终结果。
- `pending` 要求返回明确待确认、身份和首查有效，涵盖缺失任务号的成功回包、带编号的 23、与受理头冲突的 23。待确认与完整通过分开统计。带编号的 23 在部分方言中也可能表示拒绝，本实验将其列作需核对的冲突，不能据此推断厂商执行情况。`diff` 标记与本次约定不同。比较进程成功只表示记录完整且复核一致。
- 重算检查场景、版本、脚本指纹、记录类型、重复键、矩阵及汇总。证据摘要用于发现不一致，不能代替受信采集环境。涉及退款、同键重放及冲突预留的断言另见 [任务解析](../../../core/internal/task/mj_queue_test.go)与[双连接池测试](../../../core/internal/server/mj_queue_test.go)。
