# 旧版文本协议接入与撤回

这三项只解决仍在使用旧请求格式的兼容服务。新项目先核对[千帆 v2](https://cloud.baidu.com/doc/qianfan-api/s/Vmwbk715n)、[智谱 v4](https://docs.bigmodel.cn/cn/api/introduction) 和 [Gemini](https://ai.google.dev/api/generate-content) 的现行接口。[Google 已把 PaLM 列为退役](https://ai.google.dev/api/palm)，不得把本地模拟结果写成原厂可用。旧版协议的比对对象固定为 [New API 的渠道实现](https://github.com/QuantumNous/new-api/tree/0143253591179419b6a1a374ee8e350018dd6c66/relay/channel)。对应的[测试用例及复验方法](../../scripts/relay-conformance/dialects/README.md)单独登记。

## 在隔离环境启用

先导出当前渠道 ID、转换器、启用状态、公开模型、映射和路由范围。对照[历史渠道清单](../../scripts/relay-conformance/history/README.md)检索同名转换器。若有人工写入或扩展曾使用下表的枚举，先确认归属，避免触发意料之外的协议切换。不要导出凭据或模型正文。

在 `POST /api/admin/channels` 创建专用渠道，`provider` 为 `advanced_custom`，显式指定 `converter`。使用独立测试模型和测试组织，避免与原有模型争抢请求。按授权服务指定 `base_url`。只接受 HTTPS 服务根，不含路径、查询和用户信息。回环 HTTP 仅供显式放行私网的隔离测试。没有预设可用的云端地址。

| converter | 模型与凭据约定 | 行为和限制 |
| --- | --- | --- |
| `openai_chat_to_wenxin_rpc` | 示例映射 `public-chat` → `ERNIE-3.5-8K`。专用凭据为客户端 ID、竖线、客户端密钥，或 `ticket:` 加预颁票据。 | 先在同一服务根以表单请求 `/oauth/2.0/token`，再核对访问权限和凭据，最后请求对应 RPC。每次派发独立换票，预颁票据可省去换票请求，失效需轮换。接口需要 URL 查询票据，使用前确认接收方和代理日志的脱敏设置。 |
| `openai_chat_to_zhipu_v3` | `chatglm_std`、`chatglm_turbo`、`chatglm_pro`、`chatglm_lite`。独立 ID 与密钥按旧格式用点分隔。 | 依照 v3 的毫秒时间字段生成短时签名，分别调用 `invoke`、`sse-invoke`。流完成需收到 `finish`、成功任务状态和一致的令牌统计。 |
| `openai_chat_to_palm_message` | `chat-bison-001` 或旧别名 `PaLM-2`。使用兼容服务发放的专用 API Key。 | 按发言人轮次构造 `prompt.messages`。只在完整读取并核对单条候选后向客户端输出。没有上游原生流式首字或准确用量，沿用估算计量，显式要求流式用量时拒绝。 |

只有表中例子实际经过本机端到端模拟。其他路径映射见[请求转换表](../../core/internal/relay/legacy_text.go)。不能据此推定某个模型或账号在线可用。文心的测试用表单服务，真实接入前也要核对授权服务是否接受表单，换票耗时计入请求预算。

- 入口仅限 `POST /v1/chat/completions`。要求用户开始和结束的交替文本历史，单个回复。只接受可表示的采样参数和流开关。拒绝系统角色、附件、工具、结构化输出、未实现参数、含输出上限的请求及要求强制令牌上界的策略，不能静默忽略。
- 禁止组织自带渠道、子目标、转发规则、代理、头部或参数覆盖、自动模型发现。通用渠道探测、旧编辑器和快速测试不适用。使用独立凭据，模型请求与票据请求均禁止重定向。通过专用管理接口维护渠道，变更协议或服务根须另建。
- [回复核对](../../core/internal/relay/legacy_text_result.go)要求文心连续序号与相同回复标识，智谱终态不能含混。两者均检查结束时的输入、输出、总用量。无效或中断不补成功结束帧。对已经交付的部分仍按网关原有规则记账。
- 仅在测试环境运行 [网关用例](../../core/internal/server/legacy_text_test.go) 和 [帧与授权用例](../../core/internal/relay/legacy_text_test.go)。测试票据、域名及返回数据都是合成内容。

## 撤回

在隔离环境用 `POST /api/admin/channels/{id}/disable` 停用该专用渠道，确认没有新请求进入。检查在途请求、未结清冻结、两类日志丢弃和已交付用量。若需回到不认识这三个枚举的二进制，先撤下所有相关路由及配置绑定，避免回到扩展或通用适配器选择。原有百度、智谱、Gemini 渠道的选择和模型映射不需要改写。
