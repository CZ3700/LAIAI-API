# E05 离线路由盘点

将干净的 New API 固定版本检出到独立目录。预先缓存依赖，在隔离环境运行。下列示例中输出目录必须尚未创建。

```sh
python3 -B scripts/relay-conformance/inventory/collect.py /path/to/new-api /tmp/relay-inventory --new-go /path/to/go1.26.12/bin/go
```

采集器核验参考仓库的提交和已跟踪文件差异。Go 的测试覆盖文件只在构建期加入，不写任一项目源码。工具关闭依赖自动下载，通过真实 Gin 注册器读取网关、任务宿主及内置插件绑定。采集不会创建供应商账号、请求真实上游或写入生产库。输出保留方法、路径、模型、模式、插件和处理器来源，`manifest.json` 记录版本和每个文件摘要。

以 [New API 路由](https://github.com/QuantumNous/new-api/blob/0143253591179419b6a1a374ee8e350018dd6c66/router/relay-router.go)、[协议宿主](https://github.com/QuantumNous/new-api/blob/0143253591179419b6a1a374ee8e350018dd6c66/pluginkit/routing.go) 和 [插件注册](https://github.com/QuantumNous/new-api/blob/0143253591179419b6a1a374ee8e350018dd6c66/router/plugin-router.go) 为准。单条路径可能有多个别名或驱动。`未测` 表示只匹配到了入口，`未支持` 指未找到相同入口或操作，仍有可能通过其他路径迁移。驱动名匹配仅用于排查。关闭的插件、未实现的占位和内部体验端不参与同操作性能统计。

## 新增操作

`GET /v1/models/{id}` 与模型列表使用同一可见集，参见 [模型详情](https://developers.openai.com/api/reference/resources/models/methods/retrieve)。`POST /v1/engines/{engine}/embeddings` 的路径和正文模型必须一致。其他操作通过现有渠道 `config_json.relay_operations` 数组逐账号、组织和模型授权。例子仅供本地测试。

```json
{"relay_operations":[{"operation":"completion","provider":"openai","org_id":7,"config_id":0,"model":"deployment","version":"v1","enabled":true,"stream":true}]}
```

- `completion` 保留历史 [文本补全合同](https://developers.openai.com/api/reference/resources/completions/methods/create)，只对仍提供该操作的兼容服务启用。`edit` 保留文本编辑结果。`moderation` 按[审核接口](https://developers.openai.com/api/reference/resources/moderations/methods/create) 区分多条文本与一组图片和文本。`alpha_search` 只接已验证的结果数组格式。
- `search` 与 `fetch` 按 [DeepSeek Search](https://api-docs.deepseek.com/api/search/) 和 [Fetch](https://api-docs.deepseek.com/api/fetch/) 的供应商操作处理。路由名固定为 `deepseek-search`、`deepseek-fetch`，只向渠道地址发送请求。搜索与抓取要求现有按次价格，未配置时拒绝。
- `config_id` 必填，0 仅代表当前主配置。相同范围的重复授权、不同组织、不同已映射模型及未授权流式请求均不外发。撤销时停用对应条目，按现有渠道发布流程生效。不会改变既有 Chat、图像或音频规则。
- 用隔离 PostgreSQL 和本地 Caddy 运行 `LAIAI_TEST_CADDY=1 go test -tags=sonic -count=1 ./core/internal/relay ./core/internal/server -run '^TestE05'`。本地测试结果只证明合成夹具覆盖的行为。
