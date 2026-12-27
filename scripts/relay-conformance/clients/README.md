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
| Claude Code 2.1.358 | 空白 HOME 下用只读工具、续接和长输入任务，核对返回、签名和工具结果。 |
| OpenAI Python 3.76.1、JS 7.82.1 | 各自执行 Chat、Responses、JSON、流、并行调用、反序回填、严格结构校验、独立 compact 和无权限请求。 |
| Anthropic 2.25.0 | 图片、工具、思考签名、拒答、鉴权，以及单独的 count_tokens。 |
| Google Gen AI 3.12.0 | 原生图文和工具往返、部件签名、流、SAFETY 阻断和鉴权。 |

统一使用四路均有定价的 Claude 模型 `claude-sonnet-4-5-20250929`。Codex 另设 `remote_compaction = "v2"`，与 SDK 使用的独立压缩端点分别核验。实际命令行参数和本地提供方配置在 `run.py` 中。

`report.json` 包含三轮客户端结果、脱敏的上游事件、版本与摘要，并保留全部比较对象的失败。直连和候选对应客户端必须均达到 3/3 才列入本地兼容清单。任一候选或直连场景不通过时退出码为 1。比较对象的失败不抹除，不用于放宽候选检查。客户端、协议档案或模型变化后应重新生成证据。没有真实供应商验证时，真实上游保持“未实测”。
