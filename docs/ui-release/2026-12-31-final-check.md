# 创作中心与中转组合复核

`codex/relay-ui-final-check` 在 [#247](https://github.com/CZ3700/LAIAI-API/pull/247) 的 `b9505f5b` 上复核，包含 [#246](https://github.com/CZ3700/LAIAI-API/pull/246) 与 [#244](https://github.com/CZ3700/LAIAI-API/pull/244)，主线基线 `9daf21e7`。按[本批 PR](https://github.com/CZ3700/LAIAI-API/pulls?q=head%3Acodex%2Frelay-ui-final-check)和[同提交 CI](https://github.com/CZ3700/LAIAI-API/actions/workflows/ci.yml?query=branch%3Acodex%2Frelay-ui-final-check)追踪。记录开发与专项回归，发布和线上观察另记。

## 原例与复测

| 复现条件 | 修复后断言 |
|---|---|
| 首选渠道没有有效单价，或有效凭据在次选渠道 | 目录按成员、组织、专用密钥、模型、实际操作和有效渠道裁剪。失效或禁用时不返回不可用模型，加载失败可就地重试。仅有高画质价格的图片模型仍可见 |
| 预扣 1，单次转写 0.10，或短语音合成 | 实扣和用量分别为 0.10、0.0014。无价备选渠道不会收到请求，合法的按次及按字符费率仍可路由 |
| 对象格式视频引用、仅高画质/输入图定价、极小单价批量图片 | 视频与字符串格式使用相同价格档位，图片按实际请求计价，四张单价 0.0000004 的图片在倍率 1 下合计 0.000002 |
| 同一组织普通入口和创作中继同时请求，容量为 1 | 共享准入与短队列，不能双预扣，空出容量后排队请求可继续。普通密钥编辑、重置、清理不能破坏专用密钥 |
| 临时对象不存在、长度错误、传输中断、数据库提交成功但确认回执丢失 | 不确认缺失及截断文件，状态不明时保留原件并回读主库。确认重试不重复扣配额。旧会话引用按归属重新签名 |
| 作品缺少存储、额度不足、转存失败、目录暂不可用 | 临时结果可及时下载，明确临时状态，不宣称已经保存。恢复目录不会抹去编辑内容。九种界面语言同步 |

## 本地验证与范围

- Go 1.26.10，隔离 PostgreSQL 16.14，Node 22。运行 `make ci`，服务端分六组，984 项通过，26 项条件跳过。千任务基准 16 槽单次 P95 564 ms，最大 578 ms。并行开发中的本地记录不替代最终组合的完整 CI。
- `make studio-pg-regressions` 与 `go test -race -count=1 -tags=integration -run '^TestPlayground2026' ./core/internal/server` 使用专用 `LAIAI_PG_TEST_DSN`。11 组创作场景通过。真实 Caddy、隔离数据库与本地模拟供应商覆盖 77 条登记路由，逐条核对至少一次成功响应。
- `go test -race ./core/internal/{identity,objectstore,pricing,relay,task}` 和 `go test -race -run '^TestStudio' ./core/internal/relay`。测试用 TLS 服务模拟私有对象存储，验证签名、接收长度和重试。事务回执未知且无法确认归属时，保留对象供后续核账。
- 在 `web-react` 执行 `npm test`、类型检查和 `npm run build`。483 项通过，0 跳过。
- 生产核对只读。参考[模型及费率核对](2026-12-31-studio-readiness.md)，预设价格不能代表真实授权。未调用收费模型、未开启生产对象存储、未执行真机 Safari 测试。对象存储未配置时，临时下载依赖链接有效期。
