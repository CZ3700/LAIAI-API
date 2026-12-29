# E05 百炼异步传输验收

本专项按 [离线路由清单](../inventory/README.md) 中来源为 `alibaba` 的操作核对。New API 参考版本固定为 `0143253`，只读取方法、路径、操作和原清单信息。实际运行的是受测分支的 Gin、项目 Caddyfile、任务服务以及 PostgreSQL。所有上游请求由本地回环 HTTP 服务应答，图片和视频内容只传文本标记。

## 从仓库根目录复跑

准备本机 Go 工具链、缓存的依赖和 Caddy。`LAIAI_PG_TEST_DSN` 应以 PostgreSQL URL 指向回环地址或 Unix 套接字上的专用测试库。使用一个尚未创建的输出目录。

```sh
python3 -B -m unittest discover -s scripts/relay-conformance/alibaba
python3 -B scripts/relay-conformance/alibaba/run.py /path/to/inventory /path/to/new-results
```

脚本开启 `LAIAI_TEST_CADDY=1` 和 `LAIAI_TEST_ALIBABA_MATRIX=1`，只运行 `TestE05AlibabaTransportMatrix`。常规 Go 测试默认跳过此矩阵。每轮使用独立 schema、正式编号迁移、两个数据库连接池和一个真实 Caddy 进程。测试结束后回收该 schema。管理面收到业务请求、漏测、重复、跳过、协议或账本不符都会使验收失败。

## 读数

- `routes.tsv` 对应 21 个参考入口。无前缀、`/ali`、`/alibaba` 各有四种异步图片、两种视频和一次任务查询。`multimodal-generation/generation` 明确传入 `X-DashScope-Async: enable`，实发到 `image-generation/generation`。
- `matrix.tsv` 保留 21 条路径 × 2 个入口 × 4 类结果，共 168 格。`http` 是主请求状态，`result` 为客户端解析结果。记录上游提交、后台轮询、产物下载、实际扣款和释放预留的次数。同一格内的辅助请求和幂等重放不增加样本数。
- `setup.tsv` 单列 18 个创建路径各经两个入口受理后轮询失败的 36 条准备记录。每条都收到平台任务号，随后工作进程读到上游失败，任务进入终态、释放预留、没有产物。查询入口复用这些记录。
- `summary.json` 给出参考版本、盘点版本、实际受测提交、工作树状态、工具版本、执行命令和表格摘要。`effects` 与 `fixture_effects` 分别来自主矩阵与准备记录，`total_effects` 为两者之和。

| 场景 | 异步创建 | 任务查询 |
| --- | --- | --- |
| 成功 | 200 和平台任务号，轮询成功后换别名重放。同一任务只派发一次，按实际产物结算，鉴权取回全部标记 | 200 和已存 SUCCEEDED，按顺序返回图文、图片列表或视频路径和时长 |
| 无权限 | 缺密钥 401，模型受限的密钥 403 | 缺密钥 401，其他组织和本组织另一密钥读取成功或失败任务均为 404 |
| 无能力 | 关闭对应动作的适配器版本后返回 422，零冻结、零外发 | 不支持使用上游任务号查找，原密钥读取已受理的上游号也返回 404 |
| 上游失败 | 提交明确拒绝，400 和脱敏错误，释放一次、零产物 | 200 和已存 FAILED，含脱敏错误，无交付内容 |

每个查询格覆盖同前缀的六种任务，不触发上游请求或结算。无前缀查询是既有多协议共享入口，不能用它宣称拒绝所有异厂商任务。账本和产物校验复用 [百炼既有夹具](../../../docs/relay-kernel/vendor-alibaba.md) 的合成模型、授权及测试单价。此处只验证异步路径和指定样本。同步、SSE、全模型参数组合、真实媒体质量、New API 运行时对照与真实百炼项目授权均不在本报告内。
