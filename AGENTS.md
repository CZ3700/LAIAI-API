# LAIAI-API 开发与交付

- 开始前核对远端基线、依赖分支和工作区已有修改。每个阶段使用独立分支，完成后立即提交并推送到 `origin`，核对本地与远端提交号。保护已有改动，禁止覆盖其他人的分支历史。
- 每批先明确业务影响、验收范围和停止条件。优先处理会影响交付的已知问题，修复后重验原例及直接受影响的路径。已有证据足够就结案，额外性能探索和研究另行记录，不用未通过或暂停的项目支撑交付承诺。
- 每批功能通过专项验收后创建 PR，触发仓库的 GitHub CI。相互依赖的改动按先后顺序提交到各自的上游分支，注明前置 PR 和最终目标。检查实际运行的任务及其结论，不能把跳过、取消或旧提交上的成功算成当前版本通过。
- 验收记录、已知问题及修复过程随代码入库。每批写明版本、环境、命令或复现条件、预期与实测、跳过项、修复前后差异和未消除的风险。关联 PR 与 CI 运行。只提交脱敏摘要及可复现用例，排除密钥、连接信息、客户内容、数据库副本和完整运行日志。
- 本轮中转内核通过最终验收后，须先将具体提交、结果与限制交由项目负责人检查。得到明确批准后才可合入 `main` 并部署生产。合入前核对最终组合和所测版本一致，处理基线变化与依赖，复核发布及回退路径。部署后核对版本、健康、关键业务和回退条件，分别记录验收、上线及观察结果。

中转内核的实现和验证入口见 [内核清单](docs/relay-kernel/README.md) 与 [分阶段交付记录](docs/relay-kernel/交付记录.md)。

## Go 测试、编码风格与并发规范

新增或修改 Go 代码（`core/`、`relay/`）须统一遵守以下约定：

### 测试组织与写法（`golang-testing`）
- **同目录一源一测**：单元测试（同包白盒 `package foo`）和单包黑盒测试（`package foo_test`）必须与源码同目录，严格按源文件命名（`foo.go` → `foo_test.go`），禁止按函数名/工单名新建零散 `*_test.go`。仅超大文件可按关注点拆为 `foo_test.go` + `foo_edgecases_test.go`，测试函数顺序应与源文件定义顺序一致。
- **集成/E2E 隔离**：跨包 E2E 与真实 PostgreSQL / Redis / 外部依赖测试可放入独立目录（如 `scripts/relay-conformance/`、`core/test/e2e/`），并必须使用 `//go:build integration` 与毫秒级单元测试分离；单元测试保持快（`< 1ms`）、独立、不依赖执行顺序。
- **表驱动与断言作用域**：表驱动测试每项必须带 `name` 字段并传入 `t.Run(tt.name, ...)`；禁止在父测试创建 `is := assert.New(t)` 后在 `t.Run` 闭包中复用（必须在子测试内各自创建）。独立测试尽量添加 `t.Parallel()`。
- **并发测试防抖动与防泄漏**：涉及超时/定时的测试优先使用 `testing/synctest`（`synctest.Test`）替代真 `time.Sleep`；启动 goroutine 的包使用 `goleak.VerifyTestMain(m)` 检测泄漏；CI 变更包运行 `-race`。

### 编码风格与包结构（`golang-code-style`）
- **文件结构与最小导出面**：单文件按包文档 → `imports` → 常量 → 类型 → 构造函数 → 方法 → 辅助函数排列，一文件一主类型；激进保持非导出（unexport）。大包拥挤时按领域拆子包，不要把测试文件移出所在包。
- **排版与字面量**：超过 ~120 字符按语义换行；4+ 参数调用每行一个参数（参数过多优先收成选项结构体）。切片与 map 显式初始化（防 JSON 序列化为 `null` 和 nil map panic）；复合字面量必须带字段名。
- **控制流与标准库**：错误/边界优先早返回，去掉 `return`/`break`/`continue` 后的 `else`；3+ 条件提取具名布尔变量；优先使用 `switch`、`range n`、`slices`、`maps`，避免非必要 `reflect`。

### 并发红线（`golang-concurrency`）
- **goroutine 生命周期**：每个 goroutine 必须有明确退出路径（`context.Context` / `done` channel / `WaitGroup` / `errgroup`），严禁 fire-and-forget。
- **`select` 与定时器**：`select` 必须监听 `ctx.Done()`；热循环禁止重复调用 `time.After`，统一复用 `time.NewTimer` + `Reset`。
- **channel 与锁纪律**：仅发送方关闭 channel，显式标注方向（`chan<-` / `<-chan`），默认无缓冲，优先传值拷贝；`Mutex` 临界区严禁跨越网络或数据库 I/O，`RWMutex` 禁止 `RLock` 升级 `Lock`。
- **并发原语选型**：无界并发使用 `errgroup.SetLimit(n)`；简单计数器/标志使用 `atomic.Int64` / `atomic.Bool`；`wg.Add` 必须在 `go` 之前（无错误收集/无 panic 的简单等待可用 `wg.Go`）。
