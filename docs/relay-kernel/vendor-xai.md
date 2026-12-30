# xAI 视频中转与验证

## 当前范围

新增 `xai_video` 异步渠道，独立于普通 `xai` 文本渠道。由 `LAIAI_VENDOR_INGRESS=xai` 开启，只在网关注册。默认关闭。根地址可包含 `/v1`。沿用统一的出站凭据、请求上限、任务权限、租约、终态事务和加密产物下载。没有调用真实供应商。

| 公开请求 | 动作 | 允许的 reference |
|---|---|---|
| `POST /xai/v1/videos/generations` | `generate` | `none`、`image`、`references` |
| `POST /xai/v1/videos/edits` | `edit` | `url` |
| `POST /xai/v1/videos/extensions` | `extend` | `url` |
| `GET /xai/v1/videos/:request_id` | 查询已授权的本地快照 | 平台任务号 |

开启后共享的 `/v1/videos/{generations,edits,extensions}` 只对三个已声明模型的原生 JSON 或显式 `X-LAIAI-Video-Protocol: xai` 使用此协议。模型别名优先使用 `/xai` 前缀。普通 multipart、其他模型和原有 `content` 方言保持不变。共享查询只对已授权的 `xai_video` 任务切换回包格式。关闭后保留通用任务号查询与 worker，不重发创建。

## 配置与计量

1. 必须先有已定价的模型、允许的组织和渠道。使用 `media.workflow` 的 v2 策略。为每个允许的物理模型、组织范围、渠道 ID、实际子配置、动作和输入组合分别授权。禁止通配，重复授权拒绝。
2. 仅接受已有 `model_prices.per_call_usd` 正值的固定按次价。没有为视频秒数、参考图片、上游金额引入新单价。采用按时长或供应商折算的计价规则暂不开放此入口。实际成本核算需独立报价与授权。
3. 客户端使用 `request_id` 里的本地任务号。等待返回 202，进度取可信数值，未完成时最高 99。缺少可信回执、任务号矛盾或没有明确通过的交付结果不会伪造成功。已确认的失败和过期释放预留。上游明确拦截的结果不提供下载，不计客户成功。上游 `usage.cost_in_usd_ticks` 的非负整数在任务终态事务内单独留作对账，既不换算成客户额度，也不把上游模型价格透露给调用方。与基准的[过滤与上游计费样例](https://github.com/QuantumNous/new-api/blob/0143253591179419b6a1a374ee8e350018dd6c66/plugins/xai_responses_test.go)存在有意差异。
4. 查询凭据绑定最初受理的渠道账号。受理未知返回 `phase=confirming`，同一幂等键不得重复生成。已授权任务使用 `/v1/tasks/…` 下的平台代理产物，客户不会获得供应商文件签名或远程任务号。

`media.workflow.capabilities` 的一项示例，渠道和模型名称应对应实际配置。`channel_config_id` 为 0 代表主渠道。

```json
{"provider":"xai_video","model":"grok-imagine-video","channel_id":11,"channel_config_id":0,"adapter_version":"xai-v1","action":"extend","input":"json","output":"json","reference":"url"}
```

## 协议边界

以[视频 API](https://docs.x.ai/developers/rest-api-reference/inference/videos)、[生成](https://docs.x.ai/developers/model-capabilities/video/generation)、[编辑](https://docs.x.ai/developers/model-capabilities/video/editing)和[延长](https://docs.x.ai/developers/model-capabilities/video/extension)的公开格式设计。生成支持 `duration` 或 `seconds`，禁止二者同时出现。编辑保留原片时长，不接收自定义时长。延长只传新增秒数。当前接受 HTTPS 素材引用。直传文件、自定义声音、客户指定存储及任意回调未开放。平台不会为校验素材而主动访问客户提交的网址。

[参考图与关键帧规则](https://docs.grok.com/developers/model-capabilities/video/reference-to-video)按实际物理模型限制。原版最多 7 张，1.5 最多 14 张。1.5 的中间关键帧最多 4 张，时间递增且位于视频内部。仅允许[公开内置预设](https://docs.x.ai/developers/model-capabilities/audio/text-to-speech)的名称，最多 3 个。Lite 未开放参考模式。这里只校验请求和回执结构。没有下载或生成任何媒体。

## 离线验收

`LAIAI_TEST_CADDY=1 go test -tags=sonic -race -count=2 -shuffle=on ./core/internal/task ./core/internal/server -run '^Test(E05XAI|M09)'`

- `TestE05XAIVideo` 核对六条创建入口和两条查询入口、Caddy 控制面隔离、错误厂商、权限、已确认失败、成功结算与旧路径。
- `TestE05XAIFiltered` 确认过滤、已报成本的失败和过期均无可下载产物，预留全部退回。
- `TestE05XAIScopeAndProgress` 覆盖默认关闭、未定价拒绝、共享幂等键、独立 worker 轮询、乱序进度、错误任务号及不同密钥查询。
- `TestE05XAIWire` 与 `TestE05XAIReceipts` 覆盖授权组合、字段、模型限制、重复标识、未知状态与超过双精度整数精确范围的用量记录。

候选过滤先按实际映射模型、渠道及子配置、动作、参考输入和适配版本核对授权，再进入优先级与权重选择。同名但未授权的高优先级渠道不能遮挡已授权的低优先级渠道。选择后和实际提交前仍执行原有校验。`TestE05XAIDispatchGrant` 同时验证两种路径和撤销授权后零外发。
