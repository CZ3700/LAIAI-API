# E08 调试采集与清除核对

## 采集边界

- 只在模型绑定处于启用状态且显式打开 `enable_log_content` 时采集。敏感协议继续禁采。请求、转发和响应按同一开关处理，失败样本同样受限。保留的正文经脱敏后按组织、请求号和字段分别加密。
- PostgreSQL 中继在开始采集和交给异步记录器前复核主库访问版本。调用期间撤销授权、先关闭再开启、密钥停用或无法复核时，放弃正文，保留结构化用量和计费。已在有效授权内完成并交给记录器的调用仍可异步落库。
- 渠道探测在发起前读取主库绑定，写入事务再次检查当前开关。正文与日志元数据同一行提交，避免清除后又写入旧旁表。
- 关闭时不记录原始 `Content-Type`，上游请求号只保留规范格式。错误码只保留已知标签、整数码或通用分类。R06 重试沿用原始错误中代码优先于类型的判断，诊断回退标签没有重试授权作用。旧任务的 `RawUsage` 只取允许的数值计数，缺失时沿用结算数。

## 查看和清除

| 操作 | 可核验的结果 |
| --- | --- |
| 查看日志详情 | 主库按热表、归档顺序读取。请求所有者可看自己的请求，管理员还可看转发请求，超级管理员可看完整响应。正文还需当前模型授权、创建后 30 天内及查看审计提交成功。失败时保留可用的用量和元数据。 |
| 关闭模型采集 | 已有正文随即隐藏。重新开启后仍在有效期内且未清除的历史正文可再次按权限查看。要永久清除某次调用，需使用清除接口。 |
| `DELETE /api/v1/logs/{id}/content` | 请求所有者或超级管理员可清除热表、归档和历史旁表的三类正文。主库事务同时记录清除操作，审计失败则回滚并返回 503。操作保留用量列、计费、任务、产物和尝试记录。 |
| 旧任务和预览 | 旧任务旁表可能使用独立数字 ID，清除前须按任务号、组织及用户确认归属。历史图片或视频预览要求日志 ID 与请求号都匹配，主库复核授权并审计当前页，移除 URL 的签名参数。任务表自身的交付地址沿用业务接口规则。 |

现行数据库缺少模型绑定时拒绝正文读取。早期本地 SQLite 数据库没有模型绑定表时，保留超级管理员读取历史任务旁表的兼容路径，仍检查有效期和审计。分析读副本不参与正文授权、读取或清除。

## 本地复验

将 `LAIAI_PG_TEST_DSN` 指向隔离的本地 PostgreSQL 测试库。数据库用例按测试创建独立 schema。未设置时会跳过，需要核对输出中是否出现 `SKIP`。在仓库根目录运行以下命令。

```sh
go test -tags=sonic -p=1 -count=1 -race -v -timeout=10m \
  -run '^Test(E08|R06|SetClientMeta|InvocationDiagnosticFields|InvocationUpstreamErrorCode|EnableLogContentRecordsOnProbeAndRelayAndDetailPermissions|V1TaskLogs|UsageAlwaysVisibleInLogsAndTaskLogsWhenLogContentDisabled)' \
  ./core/internal/invocation ./core/internal/relay ./core/internal/server
git diff --check
make vet
```

`TestE08InFlightRevocation` 复现调用中撤销。`TestE08LegacyDiagnosticGrantAndClear`、`TestE08LegacyTaskClear` 和 `TestE08LegacyPreviewGrantAndClear` 用只读可重复读事务模拟滞后的分析视图。`TestE08ProbeAtomicContent` 用第二个数据库连接核对探测写入的可见时点。测试仅使用本地合成数据。
