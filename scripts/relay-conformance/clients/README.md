# 协议客户端回放

本地回放使用同一个回环上游、固定响应、只读样例和合成密钥。四路依次为直连、New API v1.0.0-rc.53、LAIAI be8e318 和当前工作树。两个基线从各自固定提交归档，以 Go 测试 overlay 启动该版本原有的鉴权、路由和结算逻辑。运行时不启动线上服务，也不读取个人客户端登录配置。

## 从空目录安装

需要 Python 3.12、Node 和 npm、本项目要求的 Go，以及含 New API 提交 `0143253591179419b6a1a374ee8e350018dd6c66` 的本地仓库。安装阶段从公开包仓库取得锁定依赖。Go 编译使用已有模块缓存，New API 需要 Go 1.26.12。两版 Go 不在同一路径时将 `LAIAI_BENCH_GO` 指向后者。

```bash
export LAIAI_CLIENT_RUNTIME="$(mktemp -d)"
bash scripts/relay-conformance/clients/install.sh "$LAIAI_CLIENT_RUNTIME" "$NEW_API_CHECKOUT"
evidence="$(mktemp -d)"
bash scripts/relay-conformance/clients.sh --gateway http://127.0.0.1:18080 --workdir "$evidence"
```

运行时只接受空闲的 127.0.0.1 高端口和空目录。macOS 通过 sandbox-exec 限制客户端仅能连接受测端口。Linux 使用 unshare 创建只有回环网卡的临时网络命名空间，需安装 iproute2 且允许用户命名空间。依赖缺失、端口被占用或没有网络隔离条件会输出 `BLOCKED`，退出码为 2。

## 核验业务结果

| 客户端 | 本地验收要求 |
| --- | --- |
| Codex CLI 0.180.0 | 分开执行 HTTP 和 WS。只调用一次本地只读 MCP 工具，通过工具结果触发 V2 压缩，下一轮必须使用相同的压缩项。WS 还核对父 ID 和实际出站协议。 |
| Claude Code 2.1.358 | 空白 HOME 下禁用内置工具和自动发现的 MCP，唯一授权为固定文件读取。核对续接、签名、工具结果和长输入。 |
| OpenAI Python 3.76.1、JS 7.82.1 | Chat 与 Responses 各测 JSON、流、同名工具并行及交错分片。按调用 ID 反序回填，校验结构化输出、独立 compact 和无权限请求。 |
| Anthropic 2.25.0 | 图片、工具、思考签名、拒答、鉴权，以及单独的 count_tokens。 |
| Google Gen AI 3.12.0 | 原生图文和工具往返、部件签名、流、SAFETY 阻断和鉴权。 |

统一使用四路均有定价的 Claude 模型 `claude-sonnet-4-5-20250929`。Codex 另设 `remote_compaction = "v2"`，与 SDK 使用的独立压缩端点分别核验。实际命令行参数和本地提供方配置在 `run.py` 中。

Codex 禁用 shell、图片查看和插件。两个 CLI 共用的 MCP 仅接受空参数的 `read_sample`，始终读取本次创建的 `project/sample.txt`，拒绝软链接、自定义路径和内容变化。SDK 对图片、工具参数、工具结果和签名按角色、位置与类型核验。固定输出中的关键词不构成证据。

## 判读报告和回退

`report.json` 的 `passes` 记录真实客户端各跑三轮的通过次数。`replays` 使用同一次编译的网关二进制和内嵌精简样本，分别检查鉴权、出站字段、事件和终态。每个客户端依赖的回放列在 `required_replays` 中。共用的 SDK 测试按子项独立判定。

`results[].activities` 给出每个活动的上游尝试次数、协议、传输方式、上游和客户端终态。工具首轮与回填属于同一个活动。无权请求到达网关后必须零派发。直连假上游自行拒绝无权请求，此类拒绝单独记录。`comparison` 按轮次与直连比对，保留多发、漏发、降级和返回差异。`comparison_matches` 汇总比对通过次数。

只有精简回放通过、直连和候选均为 3/3，且逐活动比对通过的版本，才进入 `locally_compatible`。任一候选未达标时退出码为 1。缺少客户端、缺失或跳过回放、隔离失败时退出码为 2。New API 和旧版的失败保留在报告中。真实供应商保持“未实测”。

本地检查可单独运行 `python3 -IB scripts/relay-conformance/clients/test_evidence.py` 和 `go test -tags=sonic -count=1 ./core/internal/server -run '^TestP13'`。更换客户端、协议档案、模型或能力后，撤销对应兼容标记，重新运行完整命令。保留旧版已验证的无损路径。
