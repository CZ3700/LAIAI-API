# G4 媒体进程恢复

仅用于本地开发验收。脚本让两个合成组织交替通过真实路由提交模拟 Ark 单阶段任务。父进程持有模拟上游、客户接收器、取件服务和隔离 PG 观测连接。每个案例只对自己启动的一个测试子进程发送 SIGKILL 并核对退出信号，再启动新进程，重建完整服务与 PG 连接。恢复进程随后承接下一条任务。所有 HTTP 端口只监听环回地址。

## 复跑

需要 Go 1.26.10、已缓存依赖、Python 3.9+ 和 PostgreSQL 16。在仓库根目录运行。可复用符合下方限制的独立测试实例。示例使用当前普通用户在私有目录创建临时实例。

```sh
set -eu
pg="$(mktemp -d /tmp/laiai-relay-test.XXXXXXXX)"
initdb -D "$pg/data" -U g4test --auth-local=trust --auth-host=reject >/dev/null
pg_ctl -D "$pg/data" -o "-h '' -k $pg -p 54932" -l "$pg/pg.log" -w start
trap 'pg_ctl -D "$pg/data" -m fast -w stop' EXIT
export LAIAI_PG_TEST_DSN="postgres://g4test@/postgres?host=$pg&port=54932&sslmode=disable"
export GOMAXPROCS=2
out="$(mktemp -d)"
echo "$out"
suite=scripts/relay-conformance/lifecycle
python3 -B -m unittest discover -s "$suite"
python3 -B "$suite/restart.py" --out "$out/smoke.json"
python3 -B "$suite/restart.py" --full --race --seed 20261227 --out "$out/restart.json"
python3 -B "$suite/restart.py" --full --race --verify "$out/restart.json"
go vet -tags=sonic,g4restart ./core/internal/server
make vet
git diff --check
```

临时库必须关闭 TCP，套接字目录由当前用户持有，权限为 0700，路径符合 `/tmp/laiai-relay-test.字母数字后缀`。只接受上例参数形式的无密码 Unix 套接字 DSN。父测试使用仓库已有的 PG schema 和顺序迁移助手。子进程只连接本次生成的 `laiai_pg_test_数字`，确认当前数据库、搜索路径、表可见性与独立后端。只对当前任务的租约、到期时刻和绑定期限做定向时钟模拟。测试正常结束会清理 schema。示例退出时停库并保留用户刚创建的临时目录，便于按需复核。

## 三项贯通验证

在上面的可丢弃 PostgreSQL 16 套接字环境内，另行运行下列命令。把 `RUNTIME` 设为已完成[客户端准备](../clients/README.md)的本机绝对路径。保留 Python 虚拟环境路径，不对解释器执行 `realpath`。开测前核对 Redis 在 PATH 中。所有账号、媒体内容、受理回执和模型结果都是临时夹具。

```sh
export LAIAI_JOURNEY_PYTHON="$RUNTIME/venv/bin/python"
command -v redis-server
"$LAIAI_JOURNEY_PYTHON" -IB -c 'import openai, httpx2; assert openai.__version__ == "3.76.1"'
go test -tags=sonic,g4restart -count=3 -v \
  -run '^TestG4(Cascade|Stream|SDK)Journey$' ./core/internal/server
go test -tags=sonic,g4restart -race -count=3 -v \
  -run '^TestG4(Cascade|Stream|SDK)Journey$' ./core/internal/server
```

- [流式交付](../../../core/internal/server/g4_stream_journey_test.go)要求 HTTP 客户端实际读到首个完整 SSE 事件才让主路断流。主路已写出时不能切换。发送前连接失败的对照必须切换一次。沿请求号复核终态、交付、尝试和记录详情。
- [编程会话](../../../core/internal/server/g4_sdk_journey_test.go)用固定的 OpenAI Python SDK、两个 HTTP 入口、两组数据库连接及同一 Redis。先读取临时目录内指定样本，再回传工具结果、压缩 65,536 字节的输入并换节点追问。另一组织复用引用必须得到 404 且无派发。对账四笔成功记录、账户、实扣、密钥用量和冻结余额。两个节点在同一测试进程内。
- [视频订单](../../../core/internal/server/media_g4_cascade_test.go)在同一单上丢弃已受理的草稿回执。两个网关各阶段合计并发重试 24 次，中途杀死一个测试子进程并重建。让已发出的轮询晚于签名回调返回，再重复回调、执行增强、重放取件及核账。只允许一次草稿、一次增强、一个完成事件、一次实扣，其他组织取件返回 404。接收端正常确认。通知响应丢失后的重复投递另由单阶段重启矩阵覆盖。

每轮须逐个看到三个顶层测试以及流式两个分支的 PASS，不能接受跳过。上述三项使用独立测试入口，不写入下方 1,000 次进程中断的报告。

## 名称解析等待与主动取消

在上面的临时 PostgreSQL 16、`redis-server` 和本地网关下运行。两项验证使用回环 HTTP 客户端，无需 SDK。测试中的自定义解析器把解析请求交给内存中的等待信号，不向公网解析域名。

```sh
go test -count=5 -tags=sonic,g4restart -run '^TestR14(DelayedDNS|CancelAfterChunk)$' -v ./core/internal/server
go test -race -count=5 -tags=sonic,g4restart -run '^TestR14(DelayedDNS|CancelAfterChunk)$' -v ./core/internal/server
```

| 独立故障 | 网关与客户端的观测 | 账本预期 |
| --- | --- | --- |
| [名称解析](../../../core/internal/server/route_replay_dns_test.go)延迟 150 毫秒后失败 | A 未送达，B 接收一次并交付，按 D01 核对共享重试余额和派发名额 | 只扣 0.00004 |
| JSON 或 SSE 在解析期间被调用方取消 | 解析解除前请求处理已退出，记录 499、取消和未发送。上游收件数为零 | 释放冻结，实扣和流水均为零 |
| 解析仍在等待时已耗尽首响应头的 250 毫秒 | 客户端收到 504，尝试记为超时，未切备用，无用户取消标记 | 同上 |
| [SSE 读完第一帧立即取消](../../../core/internal/server/route_replay_cancel_test.go) | 已提交有效内容，客户断开后上游观察到取消，记录 499，禁止改派 | 按该帧明示的 2 个输入和 1 个输出计量，只扣 0.00001 |

逐笔比对日志、密钥累计、冻结、流水和账户余额，检查无遗留冻结及活动派发。延迟由确定性的测试条件引入。以上不测公网 DNS、代理商实际取消行为或三方延迟排名。

## 矩阵和判定

每十条按种子重排一次，每组使用不同案例号。默认小样十条，`--full` 固定 1,000 条。每个案例在重启后重发同一幂等请求，终态后再次重发。已派发的任务还要用供应商实际收到的签名路径重放成功回调，再送入乱序的运行中回调。接收端核对签名、平台任务、产物路径及事件 ID。每件产物比对独立的案例字节和 SHA-256，并以另一组织复验拒读。

|注入点|杀进程时的观测|预期恢复|
|---|---|---|
|reserved|冻结已提交，隔离表锁挡住派发意图写入|未派发，解除冻结|
|dispatching|模拟上游已收到创建，响应尚未发出|确认中，签名进度回调绑定，查单取件|
|timeout|响应头到达后正文超时，已进入确认中|签名成功回调绑定并交付|
|unknown|模拟上游已收单，503 无有效回执|绑定期限届满，保留 remote_unknown，迟到成功不能覆盖|
|bound|确认绑定，首次查询尚未发出|按原绑定查单取件|
|running|签名进度已提交，查单请求在途|租约代次加一，新进程只补查单|
|materializing|首次查单成功但缺文件|只补查产物|
|cancel_pending|取消请求返回 202，尚未确认|接受原任务签名成功回调|
|terminal|已结算，客户待办尚未领取|原事件送达一次|
|delivering|接收器已收事件，尚未返回 ACK|同一事件 ID 重投，合计两次送达|

每组应有 9 次模拟上游受理、8 次成功取件和单次实收、1 次未派发、1 次远端未知、10 个唯一终态事件、11 次客户通知。按任务比对步骤、尝试记录、调用回执、冻结和实收流水、Key 用量、组织余额及客户事件。漏跑、跳过、提前结束、错序、重复受理、错交付和未知丢失均拒判。

报告保留 Git 版本、工作树状态、种子、矩阵摘要、逐案脱敏观测及汇总。`--verify` 离线复核同一报告的完整性和预期结果，无法替代原始运行。`recovery_ms` 从已确认进程死亡后计到完成客户取件及一致性复核，包含子进程启动、人工触发的 `PollOnce` 与 `DeliverOnce`，省略自然到期等待。

验证范围限于本机、隔离 PG 和合成字节。真实供应商、解码播放、其他工作流、常驻调度节奏、自然租约时长、生产部署及其他 G4 试验需另验。
