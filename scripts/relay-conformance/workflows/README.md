# 同一提交的跨网关操作对照

完成下方两次归并后，可再用 [gaps.py](gaps.py) 对未满足部分逐项核对。

```sh
python3 -B "$D/gaps.py" --evidence "$A" --tag "$TAG" --candidate "$REV"
python3 -B "$D/gaps.py" --evidence "$A" --tag "$TAG" --candidate "$REV" --verify
```

先重新验证原始对照及其来源，再在独立的 `gaps-$TAG` 留存逐行报告、来源摘要及未满足数量。复查默认动作时只比较相应步骤，避免将已创建的父任务误算为发起混剪。丢回执场景须匹配模拟接单次数、请求返回的本地任务、身份、阶段和终态计数。部分图片按实际请求号找对应调用日志。连续错误后的暂拒与独立实例结果保留为不同观测。不认识的差异必须补查，工具会拒绝归类。各配置与对照端可能复用同一候选记录，不能累加成独立请求数。

把已复核的七组渠道样本以及视频插件、Replicate、Midjourney、Suno、通用媒体场景放在一起阅读。报告按具体配置和操作区分能力，只表示已测的本地行为。所有原始实验使用合成上游。没有向真实服务发送请求。

```sh
D=scripts/relay-conformance/workflows
python3 -B -m unittest discover -s "$D"
args=(--evidence "$A" --tag "$TAG" --candidate "$REV" --native "$NATIVE" --out "$OUT")
python3 -B "$D/join.py" "${args[@]}"
python3 -B "$D/join.py" "${args[@]}" --verify
```

`A` 下准备以下目录，各自追加 `-$TAG`。`REV` 是 40 位候选提交，`NATIVE` 独立指定同一候选的原生任务目录，`OUT` 首次用新目录。归并前会调用各组只读校验，复算原始观测，拒绝混合提交。缺样、脚本版本变化、重复场景或输入摘要不一致时不得据此作结论。

- [通用渠道](../drivers/README.md)有 `drivers`、`retrieval`、`ollama`、`cloud`、`apps`、`scoped`、`spark` 和 `catalog`。保留各自的取样定义及直连对照，七组共 48 个操作。来自同一参考编号的不同配置分列。
- [媒体](../media-comparison/README.md)有 `plugin-video`、`replicate` 和 `media`。前两组补充八个视频插件和一组图片操作。最后一组比较默认与显式启用配置，不按厂商扩增覆盖。
- [Midjourney](../midjourney/README.md)使用 `mj`。两个参考标签分别与候选的默认和显式配置比较。候选侧复用同一份观察，不能累加为四份独立样本。
- [Suno](../native-tasks/README.md)的两种动作各包含一次未确认建单，保留原判定，不纳入交付通过率。

同时具备 [61 号渠道](../choice/README.md)的同版记录时，可保留原报告，再以 `workflows-$TAG`、`suno-$TAG`、`choice-$TAG` 三个目录复算。扩展结果写入 `observations-$TAG`，不会更改初始报告。

```sh
args=(--evidence "$A" --tag "$TAG" --candidate "$REV")
python3 -B "$D/expand.py" "${args[@]}"
python3 -B "$D/expand.py" "${args[@]}" --verify
```

只在两端、两种模式都观测到实际外发时补记编号 61。`choice.sequence` 和 `choice.isolated` 共享一组测试内容，各自计算。识别错误输入是通过条件之一，未派发按未满足保留。不能将编号总数解释为通过数。

`operations.tsv` 按编号列出操作和样本内的结果，未纳入项附原因。`pairs.tsv` 对照同一场景的逐项结果。`report.json` 分组统计双方满足、仅候选满足、仅参考满足及均未满足，并记录输入摘要。全程使用各套实验自身的成功条件，拒绝场景满足预期也可通过。`partial`、`pending`、`unconfirmed`、`status_missing` 等不能视为核验成功。报告验证成功表示可复算。不同配置、相同请求的重复对照、有意拒绝与完整交付不合成单一比率。

## 渠道迁移前复核

`migration.py` 只读复核同一版的 `e05-$TAG/inventory`、`observations-$TAG` 与 `stream-$TAG`。先按上文和[单条文本流](../choice/README.md#单条文本流)生成原始观测。它复算两组对照，检查双方提交、参考驱动清单和文件摘要，在新目录 `migration-$TAG` 输出 `bindings.tsv`、`report.json`。已存在的报告只能复核。

```bash
args=(--evidence "$A" --tag "$TAG" --candidate "$REV")
python3 -B "$D/migration.py" "${args[@]}"
python3 -B "$D/migration.py" "${args[@]}" --verify
```

按编号、操作和配置寻找“本轮实测绑定”。此前清单的同名候选仅用于搜索。千帆 v2 对应 46，智谱 v4 对应 26。编号 15、16 的旧协议缺少双端观测，不继承新版结果。星火 WebSocket、云端固定密钥、视频任务和应用用户配置均需按各自指南单独启用。对 21 只记录通用适配器和数字平台任务插件均为空，不能据此外推其他注册方式。

“本组满足”仅指该行合成场景全部符合各自约定，含明确拒绝。“待核对”包括上游可能受理、未拿到确定回执的场景。发生差异时先查原始报告，连续执行中触发保护的请求不能视为已完成交付。同一编号的不同操作和不同配置不相加，不根据此表导入渠道、发布配置或认定真实厂商可用。
