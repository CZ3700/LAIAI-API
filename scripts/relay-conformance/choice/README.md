# 61 号渠道的声明式文本转发

同一二进制按两种方式各跑 13 项。`sequence` 把所有响应接在一条冷启动的渠道上，保留连续错误可能造成的熔断。`isolated` 每项启动新的进程和测试库，单验该格式。两种情况下都要求观测到真实请求，未派发会记 `dispatch_count`，不能视为验证了上游响应格式。

对照范围仅为参考实现的插件 `relay` 声明及候选的签名 `mapping` 包。两边分别启用一个在运行时注册的渠道，使用同一路径、模型、只含文本的输入、零温度和固定上限。客户端提交 `POST /v1/chat/completions`，合成上游接收 `POST /v1/generate`。通过临时空环境和回环隔离执行。使用两端现有的测试路由、内存数据库与原有宿主校验流程，验证实际出站，而非匹配静态路由名称。没有对比插件脚本执行、流式、工具生成、异步任务或生产能力。

```sh
D=scripts/relay-conformance/choice
python3 -B -m unittest discover -s "$D"
python3 -B "$D/choice.py" "$OUT" --candidate "$CANDIDATE" --new-api "$REFERENCE"
python3 -B "$D/choice.py" "$OUT"
```

Go 1.26.12、缓存依赖和干净工作树要求见[回放环境](../replay/README.md)。`OUT` 必须是新目录。离线复核不会运行网关。每个场景要求一次请求，检查 URL、请求字段、合成授权头、响应中是否出现内部标记。正例核对 JSON、显式零用量、Unicode 以及反例后的正常调用。反例按本项目签名的单结果纯文本合同判定。有的网关允许更宽的输出方言，未按此合同拒绝只说明行为差异。`summary.json` 的结果是该合同的通过情况。`matrix.tsv` 记录失败的检查项、HTTP 值和外发次数，`rejected` 表示未满足规定的拒绝行为。渠道 61 只计算本操作，不重复统计其他插件。

## 连续失败后的备用目标和恢复

```bash
go test -race -count=3 -tags=sonic,relayrecovery \
  -run '^TestR08ChoiceCircuitRecovery$' -v ./core/internal/server
```

[补充试验](../../../core/internal/server/choice_recovery_test.go)用本地签名映射和独立模拟上游制造五次格式异常。第六个请求必须返回 503、给出 1 至 30 秒的 `Retry-After`，不得再次派发、扣款或遗留活动冻结。第一组在出现暂拒后接入已批准的备用渠道，要求下一请求只向备用派发一次并实扣一次。第二组保持单渠道，经过真实 30 秒冷却后阻塞第一个探测响应，检查另一个并发请求仍不派发。放行探测且成功后，下一请求可正常发送。每轮核对余额、冻结和实扣笔数。

该试验独立于 13 条连续输入及 13 条隔离输入，不会更改原始对照中 `choice.sequence / last` 的失败。它使用 SQLite 和本地熔断记录，跨实例互斥仍按 [R08](../../../docs/relay-kernel/README.md) 另行验证。

## 单条文本流

`streams.py` 在相同的两端注册过程上另测流式请求。候选的映射签名明确使用 `chat.completion.chunk` 和必需的 `stream` 字段，参考端仍用同一个插件和路径。用新的输出目录独立运行。此处的“通过”表示按本项目的流格式契约得到预期结果。测试流没有脚本进程，执行时间与 JS 事件预算不能互相替代。

```sh
python3 -B "$D/streams.py" "$STREAM_OUT" --candidate "$CANDIDATE" --new-api "$REFERENCE"
python3 -B "$D/streams.py" "$STREAM_OUT"
```

每种模式 11 项。4 项要求同一公开编号、角色、文本顺序、结束原因、用量和最后唯一的结束标志。两项在正文写出前拒绝不允许的混合结果或多个选项。五项检查已输出前缀后的异常，分别为编号改变、用量冲突、重复上报、缺少结束标志和隐式结束。要求保留所交付前缀并返回结构化流内错误，禁止补报完成。未真实派发、缺少错误帧、名义成功和正确交付分开统计。保留顺序模式下连续错误对后续请求的影响。`raw.json` 只含本地合成的样本与观察，不用于真实上游。
