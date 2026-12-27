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
