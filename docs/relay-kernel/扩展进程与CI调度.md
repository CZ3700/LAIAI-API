# 扩展进程与 CI 调度

## 首次失败

2026-12-28，[#195 的 Go 检查](https://github.com/CZ3700/LAIAI-API/actions/runs/52325322830/job/161830300325)在 `857c4cd8` 上执行常规测试，`TestIsolatedWorker` 期待无效数据，得到变换超时。Go 包失败后退出，后续步骤不能计为通过。原测试中非对象返回与过大状态都期望同一个错误。旧输出没有场景名，无法由此断定是哪一种。

`decodeEvent` 的 10 毫秒包括进程间传输和排队时间。旧分组器仅把服务端测试分开，其他包都交给同一条 `go test`，扩展进程测试可能与其他包的编译和执行并行。单条错误无法证明具体的调度原因。新增[分组用例](../../scripts/relay-conformance/ci/groups_test.go)覆盖全量、单包、增量和空选择，保留每个原始包，明确区分宿主与其子包。

本次不改变运行时限、错误期望、隔离检查、脚本启用条件或重试策略。一次失败就保留失败。

## 调整与复验

将 [ad661c99](https://github.com/CZ3700/LAIAI-API/commit/ad661c990c00fb28c00d628160eaf46c199f1928) 的[分组器](../../scripts/relay-conformance/ci/groups.go)用于常规测试和竞态测试。先由 Go 确定包清单。常规包全部退出后单独运行 `core/internal/adapterhost`，随后仍由原分组器执行服务端测试。增量没有选中宿主时不追加它。旧的 10 分钟包时限、每帧 10 毫秒、任何一次失败立即结束本步骤等规则均保留。[测试错误信息](../../core/internal/adapterhost/host_test.go)增加对应的场景名。

复验命令使用服务器无外网容器和 Go 1.26.10。

```sh
d=scripts/relay-conformance/ci
p=./core/internal/adapterhost
go vet "$d"/*.go
go vet -tags=sonic "$p"
for flag in '' '-race'
do
  go test $flag -count=1 "$d"/*.go
  go run "$d/groups.go" $flag "$p/..." "$p"
  go run "$d/groups.go" $flag "$p"
done
go test -tags=sonic -count=20 -run '^TestIsolatedWorker$' "$p"
```

普通和竞态两种模式下，分组器各 4 个顶层、6 个子用例全部通过。重叠选择先运行 `adapterhost/wire`，再运行一次扩展宿主。只选宿主时两种模式都没有再带上子包。 20 次独立进程测试全部通过，无跳过。两项 `go vet` 均通过。保留原失败记录。这一结果证明测试任务的包顺序和本次执行结果，实际共享资源下的超时率仍须由压力试验单独核对。
