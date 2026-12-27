# G2 可配置 Chat 出站对照

从 E05 固定的 60 个渠道标签选出 31 种可显式配置的 Chat 组合，用相同版本的 Go 和相同合成任务构建三个真实网关。测试 overlay 只新增夹具，调用项目自己的路由、账号和数据库代码。参考端复用随源码提供的本地 SQLite 测试环境，连接寿命设为 1800 秒。两个 LAIAI 版本通过管理接口配置独立渠道、显式 base URL 和单独计价的测试模型。每次只访问本机临时端口。

原有 29 种保留，另测 Azure 部署路径、版本参数 `2024-08-01-preview`、唯一的 `api-key` 头，以及 Ollama 的 OpenAI 兼容路径。参考端对后者显式设置 `ollama_openai_chat`。该样本不覆盖原生 `/api/chat` 或 NDJSON。发到上游的鉴权头只记录类型和匹配结果，多种头混用、重复头、错模型凭据和额外查询都不能计作通过。

```bash
d=scripts/relay-conformance/drivers
python3 -B -m unittest discover -s "$d"
python3 -B "$d/run.py" --base "$BASE" --new-api "$NEW_API" --inventory "$E05/inventory" --out "$ARTIFACTS/drivers"
python3 -B "$d/run.py" --out "$ARTIFACTS/drivers" --verify --commit "$(git rev-parse HEAD)"
```

需要 [E05 清单](../inventory/README.md)、Go 1.26.12 和[隔离回放环境](../replay/README.md)。控制组直连测试上游执行 JSON、SSE 与上游拒绝。每个网关再测无身份、已计价但未路由的模型。两种拒绝都必须零外发。正例要求只发一次、目标路径及模型正确、逐渠道鉴权、中文文本和角色一致、只出现一个停止标记。流式还要求单一 DONE。一个文本块和相同内容的字符串按等价处理。只保存受控摘要，见 `matrix.tsv` 与 `summary.json`。当前候选任一不通过时命令非零。

多种参考标签共用 OpenAI 格式。LAIAI 使用 `openai` 或 `oneapi` 等兼容配置时，不代表新增了同名专有适配器。Cloudflare 的账号路径写入显式 base URL，BaiduV2 采用 `/v2`，ZhipuV4 采用 `/api/paas/v4`。暂不判定特殊授权、全部厂商字段、工具、所有地区、时延或真实厂商是否开通。其余标签保留为本组未测，各专用协议需结合独立案例判断。
