# G4 双网关依赖失联与恢复

这组测试在本机启动两个独立的 Go 测试子进程，各自构造真实路由、任务服务、记录器、PG 连接池和 Redis 客户端。两个节点共用一套临时 PG16 和 Redis。上游、通知接收端、取件服务和客户端都在环回地址。父进程保留直连观测路径，只中断自己创建的 Unix 套接字代理。每种依赖单独启动一对网关，用新的 PG schema 和独立的 Redis 实例。

## 复跑

需要 Unix、普通用户、Go 1.26.10 和已缓存依赖、Python 3.9+。将 PostgreSQL 16 的 `initdb`、`postgres` 和 Redis 的 `redis-server` 放入 PATH。在仓库根目录执行以下命令。脚本开启 race，输出文件必须尚不存在。

```sh
set -eu
export GOWORK="$PWD/go.work" GOMAXPROCS=2 GIN_MODE=release
D=scripts/relay-conformance/dependencies
out=$(mktemp -d)
echo "$out"
python3 -B -m unittest discover -s "$D" -v
python3 -B "$D/run.py" --out "$out/report.json"
python3 -B "$D/run.py" --verify "$out/report.json"
go vet -tags=sonic,g4restart,g4deps ./core/internal/server
make vet
git diff --check
```

脚本不继承应用、代理、PG 或 Redis 连接配置。父测试在权限 0700 的随机 `/tmp` 目录内启动仅有 Unix 套接字的 PG，核对进程号、目录归属、监听方式和版本。只向当前测试设置新建的 `LAIAI_PG_TEST_DSN`，再执行编号迁移。Redis 使用仓库的 `testredis.Start`，缺少真实 Unix 套接字会失败。测试结束回收本轮进程和临时目录。接口使用合成组织与模拟凭据，报告只保留状态、计数和摘要。

## 故障和断言

| 注入点 | 观测与判定 |
| --- | --- |
| 轮询在途时切断 Redis | 先确认有一个共享租约。切断两节点的已有连接并拒绝新建连接。两端 `/healthz` 返回 200，`/readyz` 返回 503 与 `coordinator`。另一组织的 `POST /v1/videos` 分别在两个网关收到 503，不生成第二笔任务或冻结。 |
| 轮询在途时切断 PG | 重做同一实验，`/readyz` 的失败原因须为 `database`。独立观测连接核对原任务、租约与预留。 |
| PG 恢复后在第二个任务回执写入前再次断连 | 模拟供应商已收单，PG 已存派发意图。放回有效回执时 PG 不可用。客户端收到原任务号、202、`confirming` 和 `acceptance_unknown`。恢复后由另一节点接管，重交相同幂等键只读原任务。通过真实签名回调和查单补齐交付。 |

每次恢复都核验原进程重新就绪。对进行中的轮询，定向模拟该任务租约到期，让另一节点以新代次提交运行中，再放行旧 worker 的失败答复。核对代次只增加一次，旧请求无法修改进度、发出终态事件或冲销预留。随后推进应查时间完成任务，再从另一组织以先前被拒的原始请求重试。两套窗口都配置为每分钟创建两次，按故障前、恢复后重放原任务、第二个任务完成三个时点汇总 PG 与 Redis 用量，各为 1、1、2。跨分钟时合计各有效窗口。

对每个任务，分别比对实际供应商动作、PG 尝试和绑定、冻结与流水、组织余额和 Key 用量、唯一通知及其签名、客户取件字节和跨组织拒读。每次生成只允许一个创建动作、一次实收、一次终态通知和一次授权下载。最终活动任务、待投递记录、未结预留和共享调度租约归零。

复算器检查运行清单、子用例漏跑或跳过、依赖原因、连接断开和拒连计数、调度与扣账、事件去重及预期产物摘要。只读复核不能代替现场断言。报告的 `cut_ms` 和 `receipt_ms` 是两处实际隔离时长，`recovery_ms` 从首次恢复到该组最终核对，包含人工触发的 worker 调度、重试、第二个任务及 PG 组的额外故障。测试使用显式 `PollOnce` 和 `DeliverOnce`，只调整受测行的租约到期和应查时刻。自然到期时长、持续容量、长稳、依赖重建或数据丢失需另行验证。进程重启见 [任务恢复专项](../lifecycle/README.md)。
