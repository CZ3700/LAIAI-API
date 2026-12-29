# Chat 请求释放与普通转发开销

本批以[交付候选](https://github.com/CZ3700/LAIAI-API/commit/62dd3166af7038e5f3f8e6b8f59e3a3bc2ab66c6)为基线。只处理已定位的额外工作，不改变输入、输出、准入和计费规则。

## 复现和处置

1. [原有释放用例](https://github.com/CZ3700/LAIAI-API/blob/c1959fe948af8a8b1975a1bbadfdfce88cb4476b/core/internal/relay/bench_perf_test.go#L203)使用原来的 64 KiB 消息，补上生产中的协议检查和上下文引用。只改测试后，[运行 52482369442](https://github.com/CZ3700/LAIAI-API/actions/runs/52482369442) 在交给流泵时发现请求仍被引用。原用例只检查了外层请求对象。
2. [修复提交](https://github.com/CZ3700/LAIAI-API/commit/b43a7ba3f66fce7362dcb493bd0902b69db7d9f5)在原释放点清空协议对象的 `chatInput`。已交给网络上传的原始字节仍由上传对象负责。释放动作可重复调用，不提前回收未写完的上传。
3. 普通 Chat 无须为 Responses 续接计算目标绑定。Responses、WebSocket 和厂商入口沿用原流程。只对无扩展、无转发规则、无映射变化、无覆盖、无协议转换的原文 OpenAI 直连使用顶层副本。嵌套值在该路径只读。缓存键隔离、用量选项、渠道覆盖、凭证检查和出站准入仍然执行。需要改写的适配器和重试继续独立复制。
4. 后续若在原文路径加入原地改写嵌套内容的逻辑，须在改写前隔离对应值。出现跨重试污染时先撤销浅拷贝，保留释放修复。

## 已有专项结果

[运行 52482874015](https://github.com/CZ3700/LAIAI-API/actions/runs/52482874015) 在 GitHub Linux runner、AMD EPYC 7763、`GOMAXPROCS=2` 对受检提交 `b43a7ba3f66fce7362dcb493bd0902b69db7d9f5` 执行。手动验证分支只负责检出、核对版本和执行[既有用例与基准](https://github.com/CZ3700/LAIAI-API/blob/99034290a6e5288226e39cd927233c19103922cc/.github/workflows/ci.yml#L49-L83)，不进入候选版本。

- `go test -tags=sonic -count=1 -v -run …` 共 15 项顶层用例通过，无跳过。relay 9 项覆盖流式释放、原文转发、HTTP/1 与 HTTP/2 上传、载荷一致性、提前响应、覆盖边界及长历史。server 6 项覆盖重试隔离、原生 JSON、绑定隔离、流后续接、WebSocket 顺序和无损转换。
- 同机分别编译两版 `-tags=sonic` 测试程序，以基线、修复、修复、基线的顺序执行原 `BenchmarkGatewayChatE2E` 和 `BenchmarkProtocolChatHistory`，每轮 `-benchmem -benchtime=500ms`。网关使用本地模拟上游与测试数据库。

| 网关顺序 | 纳秒/次 | 字节/次 | 分配次数/次 |
| --- | ---: | ---: | ---: |
| 基线一 | 1,831,193 | 170,888 | 2,589 |
| 修复一 | 1,819,488 | 170,373 | 2,582 |
| 修复二 | 1,836,403 | 169,772 | 2,577 |
| 基线二 | 1,841,265 | 171,300 | 2,594 |

两轮结果等权平均，每次少分配约 1,022 字节、12 次。两次修复版在分配量和分配次数上都低于两次基线，保留这组修改。耗时有重叠，不推断时延有稳定改善。独立历史解析基准 1 KiB 均为 13 次分配，128 KiB 均为 9 次分配，解析逻辑未改变。释放用例验证引用已断开，不能量化线上常驻内存收益。

基线已经包含前序中转改造，与[原版校准](组合版本1570060e验收.md)中的旧版本不同。本批不重开长稳或容量对比，不用短基准替代真实生产首段 P95。
