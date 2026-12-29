# E05 原生插件输入对照

在固定 New API `0143253591179419b6a1a374ee8e350018dd6c66` 上，仅附加测试文件。遍历参考版实际注册的 62 条 POST 路径，核对插件、路径、解码函数和总数，展开为 67 个操作。每个操作分别构造 JSON、multipart 字段、表单和空请求体，调用宿主请求体读取、插件解码和宿主意图校验。JSON 需匹配具体提交模型或查询 ID，其余三个样本要求明确的 JSON 请求体错误。超时和任意异常不能当作拒绝通过。样本只含固定测试描述、不可达的媒体占位标识与合成任务号。

使用本地干净参考仓库、Go 1.26.12 和离线模块缓存。运行环境沿用[网关回放](../replay/README.md)的网络隔离约束。

```bash
f=scripts/relay-conformance/formats
python3 -B -m unittest discover -s "$f"
python3 -B "$f/run.py" --new-api "$NEW_API" --out "$ARTIFACTS/reference-formats"
python3 -B "$f/run.py" --out "$ARTIFACTS/reference-formats" --verify
python3 -B "$f/../coverage/join.py" "$OUT" "$OUT/with-decoders" --candidate "$CANDIDATE" \
  --reference-formats "$ARTIFACTS/reference-formats"
python3 -B "$f/../coverage/join.py" "$OUT" "$OUT/with-decoders" --candidate "$CANDIDATE" \
  --reference-formats "$ARTIFACTS/reference-formats" --verify
```

`OUT` 与 `CANDIDATE` 对应同一份 [E05 原始回放](../coverage/README.md)。不传补充目录时，原清单的待确认输入保持原样。合并时逐条匹配来源、方法与路径，仅证明指定 JSON 样本可通过参考解码阶段，不能推断两个产品处理同一组字段、实际派发、轮询、结算或文件上传的结果相同。
