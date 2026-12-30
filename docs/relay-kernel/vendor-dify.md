# E05　Dify Cloud 单轮文本渠道

对应参考驱动 37。实现 [Dify Send Chat Message](https://docs.dify.ai/en/api-reference/chat-messages/send-chat-message) 的纯文本子集，使用 `POST /v1/chat/completions`。无 UI 变化、无默认渠道、无自动模型同步或外部试跑。仅用于已确认授权、费用上限、应用行为和数据保留范围的应用。云厂商凭据不用于本地复跑。

可选的 Chat `user` 处理见[应用用户隔离](app-user.md)。默认拒绝此字段，只有显式 `scoped` 模式按作用域转换。

## 适用范围

- 显式创建平台渠道 `provider=dify_chat`，登记一个独立的应用密钥和只走该应用的公开模型。应用由密钥决定，模型名不作为应用 ID。主机固定为 `https://api.dify.ai`，也接受地址结尾 `/v1`，禁止自定义路径、头、请求参数覆盖或动态转发。密钥的轮换、回退和撤销沿用受管静态凭据。
- 仅限 Chatbot 或 Chatflow 的一次用户输入、无需额外变量的文本答案。`messages` 恰好一个 `role=user` 的非空字符串或一个文本块，按原文提交。可选 `n=1`、`stream`，流式下可传 `stream_options.include_usage`。不接收工具、历史对话、原始应用身份、系统提示、结构化输出、文件、采样参数或最大输出 token 限制。应用的生成限制在上游配置。输出计数遵循上游元数据，缺报沿用网关原有的缺失用量处理。
- `query` 是原文，`inputs` 为空对象，默认每次生成独立的 `user`，不传历史会话号，关闭自动命名。网关请求与新应用会话一一对应。[Chatflow 可能暂停或等待外部系统](https://docs.dify.ai/en/api-reference/guides/chatflow)。需要人机确认、再次进入、图像、声音或 agent 工具事件的应用不得标为此能力。
- 收到完整文本后，流式还需同一任务、会话和消息的 `message_end`。监测工作流失败、标识变化、非文本结果、停止、截断和错误。错误或文件只出现在元数据时也不能补发终态。节点信息、召回内容、上游标识和厂商价格不进入转换结果。
- 工作流可能触发不可撤销的动作。拿到派发许可后，网络异常和上游拒绝都不能在同一网关请求中重试。客户自行再次发起调用仍可触发新工作流。收不到回执时要核对上游应用记录，禁止用重发来探测结果。

## 本地回归与退回

```sh
go test -tags=sonic -count=1 -race -run '^Test(E05Dify|P11CloudKeyAdmission|P11CloudKeyLease|E05Ollama|E01Registry|ProviderRegistryCoverage|R06)' ./core/internal/relay ./core/internal/server
```

测试覆盖空地址补默认值、错误目标、显式禁用、轮换、撤销、响应计数、停止与故障处理。服务级回归使用内存中的 HTTP 传输和合成响应，不连接外部应用。详见 [渠道对照](../../scripts/relay-conformance/drivers/README.md)。回退时先从专用模型组摘除新渠道，待已派发的请求结束后再停用凭据。没有为此新增数据库表。不识别新供应商的旧程序启动前须确认其路由中没有此渠道。
