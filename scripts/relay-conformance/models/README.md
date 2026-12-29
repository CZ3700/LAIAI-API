# G2 · 模型声明逐条回放

按固定 E05 清单的 `(插件, 模型)` 计数。121 条声明共 117 个名称，Google 与 Vertex 的 4 个同名 Veo 模型分别走各自的鉴权、路由和轮询。每条声明选取一种匹配的任务。预期分布为 80 条视频、39 条图像、1 条音频和 1 条文本。

## 运行与复算

在干净的仓库根目录执行。使用有建表权限的本地临时 PostgreSQL，`LAIAI_PG_TEST_DSN` 取本地回环地址或 Unix socket 的 PostgreSQL URL，不能预设 `search_path`。测试为自己新建隔离 schema。准备好仓库指定的本地 Go 工具链、已缓存依赖和 race 构建环境。将 `inventory` 指向现有 E05 收集器产出的目录，须含 `manifest.json` 和 `models.tsv`。输出目录须事先不存在，可放在 Git 忽略的 `dist/` 下或仓库外。

```sh
inventory=/path/to/e05-join/inventory
out=dist/relay-models-$(git rev-parse --short HEAD)
python3 -B -m unittest discover -s scripts/relay-conformance/models
python3 -B scripts/relay-conformance/models/run.py "$inventory" "$out"
python3 -B scripts/relay-conformance/models/run.py --verify "$inventory" "$out"
```

录制只跑 `TestE05ModelDeclarations`，带 `-race -p 1 -count=1`。直接运行普通 Go 套件时该测试默认跳过。网关与模拟上游均使用本机 `httptest`，不需要代理、浏览器、厂商账号或真实媒体。

- `events.jsonl` 保留 Go 测试的运行、结果事件和观测标记，排除常规服务日志。
- `models.tsv` 逐行记录入口、实际服务路径、上游选择字段及值、验权状态、尝试、提交、轮询、结算和交付结果。未测行只给原因，不补造观测值。
- `summary.json` 包含各分类计数、对照版本、输入清单和证据文件摘要，以及录制提交、Go 版本和命令。`inventory_candidate` 是生成清单的提交，`candidate` 是执行本次回放的提交。

`--verify` 只用 Python、Git、输入清单和已录证据，在相同干净提交上离线复算。它核对逐条预期和 Go 事件顺序，再逐字节比较输出。缺行、重复、顺序错误、缺少套件结束事件、跳过、字段错误或提交不符均拒绝通过。完整性检查不提供第三方签名。切换到合并后的提交时须重新录制。

## 能证明的范围

配置合成渠道和价格，每条声明签发只允许该模型的密钥。先断言无密钥为 401、越权模型为 403，且未发送或冻结资金。授权提交必须到达指定上游，匹配方法、完整路径、鉴权和 JSON 内容。模型可能由请求字段、路径或 Suno 动作选择。核对结果响应、单次调用尝试、单次结算和账本平衡。

31 个同步图像用例核对 URL 和 `delivered`。其余 90 个异步用例还核对受理、轮询、平台任务归属、加密产物引用和 `available`。同组织的其他密钥及外组织密钥查询产物列表均须返回 404。三条 Omni 用例还需通过已鉴权取件验证合成字节。本项不测厂商真实开通、价格、效果、生产部署或全部参数组合，也不执行对照项目。

任务选择参考固定 New API 提交 `0143253591179419b6a1a374ee8e350018dd6c66` 的 `plugins/alibaba_responses_test.go`、`plugins/tasks/vidu/plugin.js` 和 `plugins/vertex_ai_responses_test.go`。三个 Vertex `gemini-omni-*` 声明走单独的全局区域测试项目，显式将 `/v1/videos` 绑定到 `vertex-ai`，核对 `POST /v1beta1/projects/{project}/locations/global/interactions` 和 `background=true`。只测试文生视频、按次单价与内联结果。账户必须接受上游保存任务。根据 [Google 视频生成说明](https://docs.cloud.google.com/gemini/platform/models/video/generate-videos-from-text)，异步交互最长可保留 7 天，预览模型支持 3–10 秒，1.2 Flash 支持 3–15 秒。本地合成用例不向云端传输数据。
