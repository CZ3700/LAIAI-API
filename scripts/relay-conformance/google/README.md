# E05 Google 与 Vertex AI 视频长任务的本地传输验证

从[离线路由盘点](../inventory/README.md)读取 New API 固定版本 `0143253` 的 8 条参考记录。Google 的 4 条记录覆盖创建、查询和两种前缀。Vertex AI 的 4 条记录覆盖 `v1`、`v1beta1` 和两种前缀，每条均执行 `predictLongRunning` 与 `fetchPredictOperation`。合计 12 条操作路径，分别经 Gin 和 Caddy 验证四类结果，主矩阵共 96 格。

## 复跑

在仓库根目录运行，需已缓存的 Go 依赖、本机 Caddy 和专用测试库。`LAIAI_PG_TEST_DSN` 仅接受本地回环或 Unix 套接字的 PostgreSQL URL。首次运行的输出目录须尚未创建。最后一条命令可在没有测试服务的环境下离线复算。

```sh
python3 -B -m unittest discover -s scripts/relay-conformance/google
python3 -B scripts/relay-conformance/google/run.py /path/to/inventory /path/to/new-results
python3 -B scripts/relay-conformance/google/run.py --verify /path/to/inventory /path/to/new-results
```

脚本只运行 `TestE05GoogleTransportMatrix`，启用 `LAIAI_TEST_GOOGLE_PROOF=1`、`LAIAI_TEST_CADDY=1` 和 `-race -count=1 -tags=sonic`。常规测试默认跳过。每个厂商独立创建一个 schema，经编号迁移初始化，使用两个连接池及已有的网关和 worker 夹具，结束后回收。Caddy 使用项目配置，将上游解析到本机测试服务，业务请求进入管理面即失败。

## 判定口径

| 场景 | 创建 | 查询 |
| --- | --- | --- |
| 成功 | HTTP 200 返回平台操作名。同键重放只提交一次。worker 轮询成功后核对唯一终态、一次扣款、一个加密视频引用，以及从响应 URI 取回的合成内容 | HTTP 200 返回同一操作、`done=true` 和正确的结果结构。只读已存任务 |
| 无权限 | 缺密钥返回 401，受限密钥返回 403 | 缺密钥返回 401，同组织其他密钥和异组织密钥均返回 404 |
| 无能力或资源不可用 | 物理模型仅允许文本时返回 400，不创建任务、不预留、不外发 | 查询无候选选择。不存在的任务或模型不匹配返回 404。Vertex 还检查项目和地域错配 |
| 上游失败 | 本地上游明确返回 400。任务记录为 `submit_rejected`，预留只释放一次。同键重放仍拒绝，无成品 | 已受理的任务由 worker 轮询到失败。查询返回 HTTP 200、`done=true` 和脱敏的 `error.code=13`，无成品 |

- `routes.tsv` 保留原始清单列，另列实测路径、输入和主矩阵样本数。`matrix.tsv` 每格包含实际 HTTP 和客户端解析结果、外发与结算增量。辅助的幂等、可见性和下载检查归入对应场景。
- `setup.tsv` 单列 12 次受理后轮询失败的准备过程。每次有一次提交、一次轮询和一次释放。查询的四类结果均要求零外发和零结算变化。
- `polls` 按上游操作端点的真实请求数计。Google 成功流程有一次操作 GET 和一次文件 GET，后者计入 `reads`。Vertex 成功流程有两次操作 POST，分别为轮询与取件。模拟 OAuth 在 Vertex 夹具中仅交换一次，单独断言，未计入模型调用。
- `summary.json` 记录参考版本、受测提交、工作树状态、工具版本和汇总。`effects` 是主矩阵，`fixture_effects` 是准备过程，`total_effects` 为两者合计。`events.jsonl` 仅保留测试执行状态和结构化观测。`--verify` 从观测重建三张表，核对各项计数和文件摘要。

验证范围限于[既有视频协议](../../../docs/relay-kernel/vendor-google.md)的工作流 v2、单个 6 秒 1080p 文生视频夹具及合成内容。只验证本地 HTTP、协议解析与任务生命周期。未连接真实厂商，未运行 New API 服务或厂商 SDK，未验证实际画质、其他参数组合或生产开通状态。
