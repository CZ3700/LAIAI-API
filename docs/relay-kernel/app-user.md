# Dify 和扣子的用户隔离

适用范围为 [Dify](vendor-dify.md) 和[扣子](vendor-coze.md) 的单轮应用对话。默认使用临时身份。启用可选模式前，先确认调用方是可信服务端、一个网关密钥下的用户标识由该服务端统一分配，并核实供应商对用户级记忆、数据保留和文件的处理。见 [Dify 终端用户说明](https://docs.dify.ai/en/api-reference/chat-messages/send-chat-message) 及[扣子发起对话](https://docs.coze.cn/developer_guides_chat_v3)。

## 配置

平台管理接口创建渠道或更新渠道时可带 `"app_user_mode":"scoped"`。列表返回当前模式。其他提供方不接受此选项。配置与现有 `config_json` 合并，不修改数据库结构。更新在渠道行锁内执行。清单中出现 `invalid` 说明配置无法解释，应先停用并检查渠道配置。

| 模式 | 请求未带 `user` | 请求带 `user` |
| --- | --- | --- |
| 缺省或 `anonymous` | 每次生成临时标识 | 此目标不可选 |
| `scoped` | 每次生成临时标识 | 校验后使用作用域内稳定的代号 |
| 无效配置 | 不授予稳定身份 | 此目标不可选 |

只处理 [Chat 请求的 user 字段](https://platform.openai.com/docs/api-reference/chat/create)。接受非空、无首尾空白和控制字符的 1 至 64 字节 UTF-8 字符串。不要传姓名、邮箱、手机号或内部账号。此约定不扩展到 `user_id`、`conversation_id`、`safety_identifier`、历史消息或工具。也不会把不支持的字段静默删除。

## 身份与回退

- 仅在派发前由网关生成 32 位十六进制代号。用途、组织、网关密钥编号、父渠道、子配置、上游凭据编号、提供方、固定地址及物理部署共同限定其范围。未将原始值、认证材料、组织或渠道编号作为上游用户标识发送。各实例需配置同一应用密钥。改变应用密钥或部署范围会改变代号。
- 同一网关密钥的持有者能自行声明相同 `user`。禁止向不可信的多人客户端共享密钥后依赖该标识做授权。网关仍只发单轮请求，供应商端的用户级记忆可能跨对话保留。临时身份与关闭历史保存都不能保证供应商删除日志。若模型允许其他渠道，必须分别核实其透传规则。同一公开模型建议只连到具备相同处理约定的渠道。
- 停止新请求后把模式切回 `anonymous`，排空在途请求，验证带 `user` 的新调用无法再命中此应用。历史数据按供应商数据规则单独处理。回退旧二进制前先下线新渠道。
- 本地复核使用 `go test -tags=sonic -race -count=1 -run '^Test(E05AppUser|E05Coze|E05Dify|P11CloudKey)' ./core/internal/relay ./core/internal/server`。采用合成身份和模拟传输，不向真实应用发起对话。
