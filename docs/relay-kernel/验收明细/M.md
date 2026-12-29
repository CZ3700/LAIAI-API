# 媒体与异步任务　58 条

[核对索引](README.md) · [历史固定清单结果](gate.json) · [分阶段交付记录](../交付记录.md)

以下为 `6b31a084` 的历史定位。每一项的验收范围以所列用例、版本与试验为准。后续变更需要重验。

## M01　各入口采用同一准入和任务可见范围

固定清单通过的用例为 `server/TestM01Admission`。

- **M01.1　用例**　多种原生与兼容入口共测组织、密钥、模型窗口和 Retry-After。另验组织和模型精确配对。<br>
  [TestM01Admission](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/media_m01_test.go#L172) · [TestR10TaskCreationWindow](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/ratelimit_task_retry_test.go#L13) · [TestWorkflowScopeSelection](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/task/workflow_scope_test.go#L9) · [TestM01WorkflowOrganizationModels](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/media_workflow_scope_test.go#L12)
- **M01.2　实现**　统一创建入口的授权与限额，非整数、精确数值和旧凭证按原语义处理。<br>
  [task/admission.go](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/task/admission.go) · [task/handlers.go](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/task/handlers.go) · [task_creation.go](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/admission/task_creation.go) · [TestM01ExactNativeNumbers](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/task/native_number_test.go#L9)
- **M01.3　用例**　查看、下载、派生、取消和列表复用有效访问范围。历史共享依赖仍须在切换前按实际环境盘点。<br>
  [TestM01Admission](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/media_m01_test.go#L172) · [TestM04TaskReadSnapshot](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/media_read_snapshot_test.go#L141)
- **M01.4　试验**　一次请求扣一次创建额度。e688265a 与 c90aca76 两轮分批启停各 3.5 小时，4,210 项逐项一致，70 项跨阶段保留绑定。旧版无请求号的 2,674 笔另按任务、组织与上游编号核对。<br>
  [TestM01Admission](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/media_m01_test.go#L172) · [TestM02CreationRetryBoundaries](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/media_admission_retry_test.go#L256) · [scripts/relay-conformance/rollout/README.md](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/scripts/relay-conformance/rollout/README.md)

## M02　处理首次回包丢失与重复提交

固定清单通过的用例为 `server/TestM02Submission`。

- **M02.1　试验**　同键同体、异体、无键和丢回执分别核对。四条入口另做 20 组双提交对照，默认未启用时带键返回 422。<br>
  [TestM02Submission](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/media_m02_test.go#L33) · [TestM02CreationBatchContention](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/media_creation_batch_test.go#L16) · [TestM02LostVideoHoldAcrossGateways](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/media_lost_receipt_test.go#L116) · [scripts/relay-conformance/history/task_headers.py](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/scripts/relay-conformance/history/task_headers.py)
- **M02.2　实现**　外部创建前确认范围、动作、摘要、原始数值和首次认领。<br>
  [submission.go](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/task/submission.go) · [TestM02CreationPreflightClaim](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/media_creation_cold_test.go#L102) · [TestM01NativeNumericReplay](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/vendor_numeric_test.go#L15)
- **M02.3　用例**　仅确定未受理时考虑换路。进程中断、相互矛盾和未知受理都需恢复后核实。<br>
  [TestM02CreationRetryBoundaries](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/media_admission_retry_test.go#L256) · [TestM02ViduAmbiguousReceipt](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/media_m02_vidu_rejection_test.go#L74) · [TestM02ContradictoryReceipts](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/task/receipt_contract_test.go#L10) · [TestG4CascadeJourney](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/media_g4_cascade_test.go#L17)
- **M02.4　边界**　仅明确重复且可核验时复用。MJ 有七种待确认情况，三种旧路径按单次提交验证，未启用处不宣称重放保护。<br>
  [task/remote_owner.go](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/task/remote_owner.go) · [TestM02AmbiguousCreateIdentity](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/task/media_receipt_identity_test.go#L8) · [TestM04DuplicateReceipts](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/task/media_receipt_identity_test.go#L45) · [TestM02LostMJHoldAcrossGateways](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/media_mj_lost_receipt_test.go#L13)

## M03　多进程轮询、抢占与重启

固定清单通过的用例为 `server/TestM03Leases`。

- **M03.1　用例**　阻塞轮询、续租、交接及旧世代写回共用任务级断言。<br>
  [TestM03Leases](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/media_m03_test.go#L37)
- **M03.2　实现**　按执行槽认领，处理被锁页面、补位和到期，避免提前占用尚未调度的租约。<br>
  [task/leases.go](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/task/leases.go) · [TestM03CollectCompletedSlots](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/task/leases_slots_test.go#L9) · [TestM03RefillWhileBusy](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/media_m03_slots_test.go#L19) · [TestM03SkipLockedPage](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/media_m03_slots_test.go#L27)
- **M03.3　用例**　按租户轮转，对到期、重排、撤销和停机排空分别核对。<br>
  [TestM03TenantTurnsAndReschedule](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/media_m03_slots_test.go#L67) · [TestM03RefillStopOnDrain](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/media_m03_slots_test.go#L23) · [TestM03ChannelRevokedDuringBatchRead](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/media_m03_reads_test.go#L19)
- **M03.4　试验**　先空扫，再使 1,000 个任务到期。62acc61e 竞态四轮超时。72d19f0c 无唤醒 8,000 个任务全部推进，普通和竞态各四轮均达标，最慢一轮 P95 为 1.4495 秒。<br>
  [TestM03Leases](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/media_m03_test.go#L37) · [scripts/relay-conformance/soak/idle.py](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/scripts/relay-conformance/soak/idle.py)

## M04　统一供应商回调、取消和超时的裁决

固定清单通过的用例为 `server/TestM04Transitions`。

- **M04.1　用例**　重排回调、轮询、取消和清扫，检查单一终态。另验并发读不混入不同版本。<br>
  [TestM04Transitions](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/media_m04_test.go#L61) · [TestM04DuplicateReceipts](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/task/media_receipt_identity_test.go#L45) · [TestM04TaskReadSnapshot](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/media_read_snapshot_test.go#L141)
- **M04.2　实现**　校验来源和任务阶段，重复回执不重复推进，合法绑定须匹配实际身份。<br>
  [transition.go](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/task/transition.go) · [vendor_callback.go](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/task/vendor_callback.go) · [TestM04ReceiptIdentityBeforeBinding](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/media_m04_receipts_test.go#L15)
- **M04.3　用例**　区分取消意图、确认和未果。两次清理无重复释放。绑定与运行超时分别覆盖跨时区和截止前后 1 微秒。<br>
  [TestM04ConfirmedCancellation](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/media_m04_receipts_test.go#L129) · [TestM04CancelReceiptIdentity](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/media_m04_receipts_test.go#L76) · [TestM04SunoConfirmedCancellation](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/task/vendor_suno_test.go#L39) · [TestM02LostVideoHoldAcrossGateways](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/media_lost_receipt_test.go#L116) · [TestM02LostMJHoldAcrossGateways](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/media_mj_lost_receipt_test.go#L13) · [TestLegacySweepAbsoluteDeadline](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/task/sweep_clock_test.go#L16) · [TestArkVideoFullModesDraftPinningAndCallbackFlow](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/ark_video_callback_e2e_test.go#L39)
- **M04.4　用例**　保留已有方舟丢回执、绑定与清扫测试，取消和成功互斥。<br>
  [TestArkVideoAmbiguousSubmitCallbackBindAndTimeoutSweep](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/ark_video_callback_e2e_test.go#L426) · [TestM04Transitions](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/media_m04_test.go#L61)

## M05　独立 worker 与客户回调可恢复

固定清单通过的用例为 `server/TestM05Delivery`。

- **M05.1　用例**　一体与独立进程装配覆盖终态胜出、重启和多次投递，核对各目标记录。<br>
  [TestM05Delivery](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/media_m05_test.go#L27) · [TestM05TerminalRecovery](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/media_m05_billing_snapshot_test.go#L229) · [TestM05CancellationRecovery](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/media_m05_billing_snapshot_test.go#L283)
- **M05.2　实现**　先注入依赖后启动任务，验证独立 worker 所需通知与记录能力。<br>
  [core/cmd/core/main.go](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/cmd/core/main.go) · [server/server.go](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/server.go) · [TestM05Delivery](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/media_m05_test.go#L27)
- **M05.3　实现**　终态及投递意图持久化，区分调用记录、通知和客户回调，按最终渠道核对金额依据。<br>
  [task/delivery.go](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/task/delivery.go) · [billing_snapshot.go](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/task/billing_snapshot.go) · [TestM05BillingSnapshotCascade](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/media_m05_billing_snapshot_test.go#L161) · [TestM05BillingSnapshotOnFailover](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/media_m05_billing_snapshot_test.go#L113)
- **M05.4　边界**　按目标串行、退避、尊重 Retry-After。终态后抑制旧进度，外部接收者仍需按事件 ID 去重。<br>
  [task/delivery.go](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/task/delivery.go) · [TestM05ProgressSnapshot](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/media_read_snapshot_test.go#L77) · [TestM05Delivery](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/media_m05_test.go#L27)
- **M05.5　用例**　暂停后按持久化事件恢复，核对确认和待查分支。历史生产漏达率未测。<br>
  [TestM05TerminalRecovery](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/media_m05_billing_snapshot_test.go#L229) · [TestM05CancellationRecovery](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/media_m05_billing_snapshot_test.go#L283) · [TestM05Delivery](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/media_m05_test.go#L27)

## M06　多产物、取件及断点续传

固定清单通过的用例为 `server/TestM06Artifacts`。

- **M06.1　用例**　验证主件与附属产物顺序、206 与 416、忽略 Range 和旧入口读取。<br>
  [TestM06Artifacts](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/media_m06_test.go#L42) · [TestM06LegacyVideoSeek](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/media_legacy_seek_test.go#L15)
- **M06.2　实现**　新产物列表与原有首件映射共存，取件和换链须核验原身份。<br>
  [task/artifacts.go](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/task/artifacts.go) · [artifact_refresh.go](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/task/artifact_refresh.go) · [TestM06ViduArtifactIdentity](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/media_m06_artifact_refresh_test.go#L11) · [TestM06ProviderOutputIdentity](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/task/media_artifact_refresh_test.go#L10)
- **M06.3　实现**　范围访问和内容类型先核对，取件失败不返回错误产物或跨组织内容。<br>
  [artifact_content.go](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/task/artifact_content.go) · [task/handlers.go](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/task/handlers.go) · [TestM06RejectNonMediaDownload](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/media_m06_test.go#L354) · [TestM06SnapshotReadFailure](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/media_read_snapshot_test.go#L20)
- **M06.4　边界**　写出前才允许刷新。历史直链、Sora 和 Veo 支持区间，部分旧扩展保留整段响应。<br>
  [TestM06Artifacts](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/media_m06_test.go#L42) · [TestTaskHeaderIsolationMediaHandlers](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/task/header_isolation_test.go#L47) · [TestM06LegacyVideoSeek](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/media_legacy_seek_test.go#L15) · [TestMJDescribeSettlesWithoutImage](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/mj_task_e2e_test.go#L161) · [TestMJDuplicateSubmitDedup](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/mj_task_e2e_test.go#L201) · [TestHailuoFetchResultURL](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/task/batch3_test.go#L75)

## M07　素材转换、缓存复用与回收

固定清单通过的用例为 `server/TestM07AssetLifecycle`。

- **M07.1　用例**　同素材并发、不同空间、地址内容变化、部分失败及删除失败检查。<br>
  [TestM07AssetLifecycle](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/media_m07_test.go#L162)
- **M07.2　实现**　按实际账号、内容与任务身份登记引用，重选渠道后重做适配。<br>
  [ark/asset_claims.go](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/ark/asset_claims.go) · [task/asset_claims.go](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/task/asset_claims.go) · [TestSubmitAssetFailoverReconversionAndCache](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/task/asset_failover_test.go#L367)
- **M07.3　实现**　按引用和过期状态清理，区分删除中、失败待重试以及没有远端管理权。<br>
  [asset_cleanup.go](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/ark/asset_cleanup.go) · [TestM07AssetLifecycle](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/media_m07_test.go#L162)
- **M07.4　用例**　明确拒绝后才允许换路。未知受理与确定未创建分开，保留在途任务引用。<br>
  [TestSubmitAssetFailoverReconversionAndCache](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/task/asset_failover_test.go#L367) · [TestM02ContradictoryReceipts](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/task/receipt_contract_test.go#L10) · [TestM07AssetLifecycle](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/media_m07_test.go#L162)

## M08　火山底稿与超分的两阶段交付

固定清单通过的用例为 `server/TestM08Cascade`。

- **M08.1　试验**　两阶段任务在丢回执、进程重启与 24 次并发重试后核对两次有效派发和最终成片。<br>
  [TestM08Cascade](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/media_m08_test.go#L188) · [TestG4CascadeJourney](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/media_g4_cascade_test.go#L17) · [TestM08LateDraftReceipt](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/media_m04_receipts_test.go#L149)
- **M08.2　实现**　区分底稿和增强目标，按初始配置、底稿身份与阶段检查派发。<br>
  [task/cascade.go](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/task/cascade.go) · [cascade_workflow.go](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/task/cascade_workflow.go) · [TestM08DraftAccount](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/media_m03_account_pinning_test.go#L179)
- **M08.3　用例**　检查像素配置、并发槽、场景和裁切参数。后台界面交互按要求暂停。<br>
  [TestM08Cascade](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/media_m08_test.go#L188) · [TestArkVideoFullModesDraftPinningAndCallbackFlow](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/ark_video_callback_e2e_test.go#L39)
- **M08.4　实现**　先持久化底稿和下一步，再认领增强。晚到事件和拒绝后重启不得再创建。<br>
  [cascade_workflow.go](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/task/cascade_workflow.go) · [transition.go](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/task/transition.go) · [TestM08RejectedEnhancementRestart](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/media_m02_vidu_rejection_test.go#L180) · [TestM08LateDraftReceipt](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/media_m04_receipts_test.go#L149)
- **M08.5　边界**　保留历史流程与退款回归，未独立验收的腾讯 MPS 不扩大可用声明。<br>
  [legacy_cascade.go](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/task/legacy_cascade.go) · [TestArkVideoFullModesDraftPinningAndCallbackFlow](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/ark_video_callback_e2e_test.go#L39) · [TestCascadeSuperResolutionLifecycleAndRefund](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/domestic_video_cascade_e2e_test.go#L328) · [TestTencentCascadeFailClosedAndReleasesHold](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/task/cascade_test.go#L203)

## M09　视频文件上传、混剪、编辑与续写

固定清单通过的用例为 `server/TestM09Actions`。

- **M09.1　用例**　检查 JSON、文件、引用、父任务、上传边界、异常中断及输入拒绝。<br>
  [TestM09Actions](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/media_m09_test.go#L66)
- **M09.2　实现**　按内容类型分发，限制字段、部件及总量，兼容原有 JSON。<br>
  [video_actions.go](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/task/video_actions.go) · [task/handlers.go](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/task/handlers.go) · [TestM09Actions](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/media_m09_test.go#L66)
- **M09.3　实现**　混剪、编辑和扩展按动作授权，父任务需可见且可引用。新工作流与能力均须开启。<br>
  [video_actions.go](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/task/video_actions.go) · [task/vendor_video_v1.go](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/task/vendor_video_v1.go) · [server/vendor_video_v1.go](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/vendor_video_v1.go) · [TestM09Actions](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/media_m09_test.go#L66)
- **M09.4　边界**　参考方默认路径与候选显式开启分列，真实厂商授权沙盒未验。撤销动作不应妨碍已有任务取件。<br>
  [TestM09Actions](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/media_m09_test.go#L66) · [scripts/relay-conformance/media-comparison/README.md](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/scripts/relay-conformance/media-comparison/README.md)

## M10　国内厂商原生协议与结果保真

固定清单通过的用例为 `server/TestM10Native`、`task/TestM10Duration`。

- **M10.1　用例**　对照入口、参数、时长、回调及产物语义，不用像素相同判定。<br>
  [TestM10Native](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/media_m10_test.go#L231) · [TestM10Duration](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/task/media_m10_test.go#L12) · [TestM10CreativeQueryEvidence](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/task/receipt_contract_test.go#L50)
- **M10.2　实现**　按厂商和动作解释状态、输入顺序与结果，能力不能从一个入口外推。<br>
  [task/native_inbound.go](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/task/native_inbound.go) · [task/native_protocol.go](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/task/native_protocol.go) · [task/vendors_domestic.go](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/task/vendors_domestic.go) · [TestM10Native](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/media_m10_test.go#L231)
- **M10.3　实现**　保留时长原值、单位和来源。未知时长不能冒充可信实测结果。<br>
  [TestM10Duration](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/task/media_m10_test.go#L12) · [mergeQueryResultMeta](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/task/cascade.go#L228) · [TestM10CreativeQueryEvidence](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/task/receipt_contract_test.go#L50)
- **M10.4　用例**　覆盖空值、异常值、毫秒换算和精度，按来源检查冲突。<br>
  [TestM10Duration](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/task/media_m10_test.go#L12) · [TestM10Native](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/media_m10_test.go#L231)

## M11　生图、编辑和变体按交付结果认定

固定清单通过的用例为 `relay/TestM11Images`。

- **M11.1　用例**　检查多图、蒙版、业务错误、纯文本、部分及完整交付。<br>
  [TestM11Images](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/media_m11_test.go#L108) · [TestM11PreserveInputsAndEncoding](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/media_m11_test.go#L452) · [TestM11GeminiRequests](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/media_m11_test.go#L617)
- **M11.2　实现**　区分可用结果与异步任务，检查交付前结算和最后写出失败。<br>
  [image_result.go](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/image_result.go) · [hosted_image_result.go](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/hosted_image_result.go) · [TestM11ImageFlushOrder](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/image_flush_test.go#L85) · [TestM11ImageDeliveryInterrupted](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/image_delivery_test.go#L78)
- **M11.3　用例**　检查完整内容、大小与已有预测的恢复。不得因异步查询失败再创建。<br>
  [relay/replicate.go](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/replicate.go) · [TestReplicateFinalizeB64](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/replicate_test.go#L184) · [TestM11PollAndSelection](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/media_m11_test.go#L514)
- **M11.4　试验**　合成媒体对照保留有效数量、输入顺序、蒙版及类型，真实文件行为仍按渠道核验。<br>
  [scripts/relay-conformance/media-comparison/evidence.py](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/scripts/relay-conformance/media-comparison/evidence.py) · [TestM11OutboundAliases](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/media_m11_test.go#L565) · [TestM11EquivalentImageCharges](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/media_m11_test.go#L403)

## M12　语音合成、转写、翻译的流式保真

固定清单通过的用例为 `relay/TestM12Audio`。

- **M12.1　用例**　首段输出后才放行上游完成。对照拼接顺序、流中断与结束标志。<br>
  [TestM12Audio](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/media_m12_test.go#L61) · [TestM12ContainerDelivery](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/media_m12_test.go#L832) · [TestM12NoImplicitSSETerminal](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/media_m12_test.go#L814)
- **M12.2　实现**　按实际格式处理流和容器，检查原生编码和分段输入。<br>
  [audio_stream.go](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/audio_stream.go) · [audio_contract.go](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/audio_contract.go) · [audio_container.go](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/audio_container.go) · [TestM12NativeCodec](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/media_m12_test.go#L666)
- **M12.3　用例**　超长输入明确拒绝，检查转写格式、模型映射、文件字节与生成文本一致。<br>
  [TestM12SpeechFormats](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/media_m12_test.go#L882) · [TestM12SpeechTextMatchesCharge](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/media_m12_test.go#L556) · [TestM12InvalidSpeechMedia](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/media_m12_test.go#L596) · [TestM12MappedResource](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/media_m12_test.go#L705)
- **M12.4　用例**　保留旧映射回归和异常关闭，禁止伪造尾帧。<br>
  [TestMappedMultipartBodyRewritesModel](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/audio_modelmap_p211_test.go#L44) · [TestMappedMultipartBodyPassthroughWhenNoMapping](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/audio_modelmap_p211_test.go#L59) · [TestM12NoImplicitSSETerminal](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/media_m12_test.go#L814)

## M13　Realtime 逐轮状态与资源收敛

固定清单通过的用例为 `relay/TestM13Realtime`。

- **M13.1　待证**　竞态下 100 组并发关闭检查两端、槽位和协程。Linux 持久盘 c90aca76 短测一小时 720 周期，排空后冻结及错账为零。保留较早的 1011 和中断。仍需同版长稳。<br>
  [server/TestM13Realtime](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/media_m13_test.go#L19) · [relay/TestM13Realtime](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/media_m13_test.go#L145) · [TestG4Soak](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/g4_soak_test.go#L183) · [TestM13AccountReservationWait](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/media_m13_reservation_test.go#L15)
- **M13.2　实现**　分会话、响应与条目识别终态，关联不明不擅自归属，重复结算用回执去重。<br>
  [relay/realtime_turn.go](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/realtime_turn.go) · [TestM13UnownedTerminals](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/media_m13_test.go#L582) · [TestM13ErrorCorrelation](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/media_m13_test.go#L420) · [TestM13SettlementReplay](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/media_m13_test.go#L527)
- **M13.3　用例**　分开记录握手、响应、断连、取消和迟到实扣。迟到回执不追认为交付成功。<br>
  [TestM13CapacityPerResponse](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/media_m13_test.go#L56) · [TestM13CloseAfterDelivery](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/realtime_close_test.go#L11) · [TestM13DelayedPostgresCommit](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/media_m13_delayed_commit_test.go#L59) · [TestM13ObserveCancelledUsage](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/media_m13_test.go#L180)
- **M13.4　用例**　Realtime 和 Responses WS 各自回归，检查关闭与资源归还。<br>
  [relay/TestM13Realtime](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/media_m13_test.go#L145) · [TestP06WSClose](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/protocol_responses_ws_test.go#L221) · [TestP06WSConnectionSlots](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/protocol_responses_ws_test.go#L462)

## M14　向量与重排结果校验

固定清单通过的用例为 `relay/TestM14Retrieval`。

- **M14.1　用例**　多种文本和 token 输入、乱序索引、重复文档与坏向量分别核对。<br>
  [server/TestM14Retrieval](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/media_m14_test.go#L16) · [relay/TestM14Retrieval](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/media_m14_test.go#L64) · [TestM14VectorObject](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/vector_envelope_test.go#L34)
- **M14.2　实现**　先校验结果、数量、维度、数值和索引，再投影至对应输入。<br>
  [retrieval_result.go](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/retrieval_result.go) · [vector_count.go](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/vector_count.go) · [vector_rows.go](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/vector_rows.go) · [relay/rerank.go](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/rerank.go)
- **M14.3　用例**　显式允许时才分块，每块独立准入。检查完整性、首字节与解析时间，不拼接重排分数。<br>
  [TestM14ReadOnlyBatchEnvelope](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/vector_readonly_test.go#L8) · [TestM14PerChunkDispatchAdmission](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/media_m14_test.go#L459) · [TestM14LargeVectorRows](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/vector_count_test.go#L94) · [TestM14RetrievalDeliveryTiming](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/complete_json_test.go#L200)
- **M14.4　用例**　保留旧路径和用量断言，停止分块后继续校验返回结果。<br>
  [TestRerankUpstreamURLCohere](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/rerank_test.go#L9) · [TestM14RerankReportedUsage](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/server/media_m14_test.go#L85) · [TestM14ReportedZeroAndEnvelope](https://github.com/CZ3700/LAIAI-API/blob/6b31a0841fb5588a57294c9087f393bfa07a8b9c/core/internal/relay/media_m14_test.go#L485)
