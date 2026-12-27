# G2 · Suno 原生任务提交、查询与回执丢失

以两个独立动作 `MUSIC`、`LYRICS` 对照候选与 New API rc.53。上游仅在本机处理固定标记、空资源链接与任务状态，不连接供应商，不生成或下载内容。旧版没有这组原生入口，不计入本项分母。构建使用与媒体对照同样的工具链、干净工作树和测试入口，按动作启动独立的临时 PostgreSQL 与 Redis 环境。

```sh
N=scripts/relay-conformance/native-tasks
python3 -B -m unittest discover -s "$N"
python3 -B "$N/native_tasks.py" "$OUT" \
  --candidate "$CANDIDATE" --new-api "$REFERENCE" \
  --pg-bin "$PG_BIN" --redis "$REDIS_BIN"
python3 -B "$N/native_tasks.py" "$OUT"
```

首次采集使用新目录，后一次命令只读复算。要求工具链 Go 1.26.12，离线备好两个工程的依赖。`plan.json` 固定脚本指纹、源提交、检查清单及计数，`evidence.json` 保存二进制摘要和脱敏观测，`matrix.tsv` 逐格比较，`summary.json` 给出差异与观测摘要。复算会检查所有文件的一致性。核验进程退出成功只表示取证完整。

每个动作先检查无身份和非法动作，再提交两次任务，分别得到成功和失败。对照单条与批量查询，检查其他用户不可见、轮询对应上游 ID、本地归属与最终状态。成功时校验两个不同的非空资源引用或固定文本标记，不声称文件可取。第三个任务在上游收单后丢失响应，客户端带同一个 `Idempotency-Key` 再提交一次，要求两次都返回同一待确认 ID、`202` 与 `Retry-After: 5`，只多一条任务和一次上游提交。差异记 `diff`，全部满足也只记 `pending`，因为没有第三个上游终态。这里的回执与重放标准是 LAIAI 的验收目标，对照结果不推断其他部署的行为。
