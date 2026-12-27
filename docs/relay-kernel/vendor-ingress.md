# E05 厂商专用入口

额外入口由 `LAIAI_VENDOR_INGRESS` 显式配置，逗号分隔、大小写敏感、禁止通配符和空项。默认空集合。只在 gateway / all 注册。生产保持原配置。回退时移除对应名称并滚动重启网关，原任务由既有 worker 继续按原渠道处理。若仍有使用专有查询地址的客户，先切回规范查询地址再关闭别名。

| 开关 | 额外前缀 | 规范操作 | 允许的实际渠道 |
|---|---|---|---|
| `doubao` | `/doubao` | Ark 原生创建、查询和生成图片 | `volcengine`、`modelark`，视频另含 `atp_video` |
| `vidu` | `/vidu` | `/ent/v2` 四种创建和作品查询 | `vidu` |
| `hailuo` | `/hailuo` | v2 视频生成及按任务号查询 | `minimax_video` |
| `kling` | `/kling` | 带模型路径的三类创建及 `GET /tasks` | `kling_video` |
| `alibaba` | `/ali`、`/alibaba` | DashScope 视频合成、任务查询 | `dashscope`、`ali`、`wan` |

仅静态注册的路径会去掉表中前缀，不接受按客户参数任意重写。创建仍须有该组织和模型的可用渠道、凭据、价格和能力。带前缀的查询仅返回满足原有组织、密钥、模型权限且厂商匹配的任务。v2 使用首次实际派发的厂商，后续步骤切换供应商时不改变查询身份。错误的任务查询返回 404。厂商不同的幂等复用返回冲突，不重新生成。无前缀的原有入口不增加限制。

执行 `LAIAI_TEST_CADDY=1 go test -tags=sonic -count=1 -race ./core/internal/server -run '^TestE05Vendor'`。需要本地 PostgreSQL 测试库和 Caddy。独立管理服务仅允许健康检查通过，任何转发误入直接失败。全前缀未授权不出站、双入口创建和查询、跨服务商隐藏、复用及管理角色隔离分开断言。实际支持的参数及上游能力须分别验证，别名注册本身不能作为协议通过证据。
