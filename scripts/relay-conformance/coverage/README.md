# E05 双入口证据归并

按**来源、方法、公开路径**关联 New API 的固定登记和 LAIAI 的五组回放。只对 LAIAI 的合成上游样本下结论。New API 只运行注册器盘点，没有运行对照业务。未连接真实厂商或生产环境，也未判定全模型兼容、真实媒体质量、性能或功能追平。

## 复核已归档的证据

在仓库根目录使用 Python 3.9+。准备 `OUT` 指向包含 `inventory`、`host`、`creative`、`google`、`alibaba`、`video` 六个子目录的采集包。`CANDIDATE` 使用外部记录的 LAIAI 受测提交完整 SHA。首次生成报告时使用尚未创建的目录。已有报告直接用 `--verify`。复算与负测不启动 Go、数据库或网络服务。

```bash
C=scripts/relay-conformance/coverage
python3 -B "$C/join.py" "$OUT" "$OUT/report-v2" --candidate "$CANDIDATE"
python3 -B "$C/join.py" "$OUT" "$OUT/report-v2" --candidate "$CANDIDATE" --verify
python3 -B -m unittest discover -s "$C"
python3 -B "$C/check_capture.py" "$OUT"
```

`check_capture.py` 复制输入后分别篡改提交、工作树状态、命令、版本、观测、准备记录、清单和报告。重算摘要也不能让重复记录、改名的子测试、缺失的父节点、错配的观测或缺失的辅助检查通过。它还离线将保留的两组事件送回原采集器，核对重新生成的文件。

## 同一干净快照重采

准备本地专用 PostgreSQL 16 的 `LAIAI_PG_TEST_DSN`，使用回环地址或 Unix 套接字，保留默认搜索路径。仅在隔离测试环境运行，使用临时 schema、本机 Redis、Caddy、回环上游和已缓存依赖。路径 `NEW_API` 为独立的干净参考检出，`NEW_GO` 为 Go 1.26.12 的绝对可执行路径，当前 `go` 使用 LAIAI 的工具链。下例使用 Bash，从仓库根目录串行执行。

```bash
set -euo pipefail
umask 077
: "${NEW_API:?}" "${NEW_GO:?}" "${LAIAI_PG_TEST_DSN:?}"
unset GOFLAGS LAIAI_DSN REDIS_URL DATABASE_URL PGHOST PGHOSTADDR PGSERVICE PGOPTIONS
export GOWORK="$PWD/go.work" GOMAXPROCS=2 GIN_MODE=release LAIAI_TEST_CADDY=1
export GOPROXY=off GOTOOLCHAIN=local PYTHONDONTWRITEBYTECODE=1
D=scripts/relay-conformance
C="$D/coverage"
OUT=$(mktemp -d)
CANDIDATE=$(git rev-parse HEAD)
echo "$OUT $CANDIDATE"

check_revisions() {
    test "$(git rev-parse HEAD)" = "$CANDIDATE"
    test -z "$(git status --porcelain)"
    test "$(git -C "$NEW_API" rev-parse HEAD)" = 0143253591179419b6a1a374ee8e350018dd6c66
    test -z "$(git -C "$NEW_API" status --porcelain)"
}

# 盘点器清理 GOFLAGS。只给两个盘点 overlay 的 go test 补充竞态检测和串行编译。
make_race_runner() {
    printf '#!/bin/sh\nset -eu\ntest "$1" = test\nshift\nexec "%s" test -race -p 1 "$@"\n' "$2" > "$1"
    chmod 700 "$1"
}
check_revisions
mkdir "$OUT/bin"
make_race_runner "$OUT/bin/go" "$(command -v go)"
make_race_runner "$OUT/bin/new-go" "$NEW_GO"
PATH="$OUT/bin:$PATH" python3 -B "$D/inventory/collect.py" "$NEW_API" "$OUT/inventory" \
    --new-go "$OUT/bin/new-go"

for group in host creative google alibaba video; do
    check_revisions
    case "$group" in
        creative|alibaba)
            python3 -B "$C/record.py" "$group" "$OUT/inventory" "$OUT/$group" ;;
        *)
            python3 -B "$D/$group/run.py" "$OUT/inventory" "$OUT/$group" ;;
    esac
done
check_revisions
python3 -B "$C/join.py" "$OUT" "$OUT/report-v2" --candidate "$CANDIDATE"
python3 -B "$C/join.py" "$OUT" "$OUT/report-v2" --candidate "$CANDIDATE" --verify
```

五组原生矩阵均启用 `-race -count=1 -tags=sonic`。百炼和创作原脚本只落表格，`record.py` 在原 `report()` 通过后保留测试状态与结构化观测，过滤普通日志，再复算一次核对结果。旧包缺少 `events.jsonl` 需要重采。不能从结果表反造事件。

## 如何判读

| 组 | 参考入口 | 动作或路径变体 | 主样本 | 准备 |
|---|---:|---:|---:|---:|
| [公共入口](../host/README.md) | 31 | 35 | 280 | 0 |
| [MJ、Suno](../creative/README.md) | 35 | 68 | 544 | 10 |
| [Google、Vertex](../google/README.md) | 8 | 12 | 96 | 12 |
| [百炼](../alibaba/README.md) | 21 | 21 | 168 | 36 |
| [六组视频厂商](../video/README.md) | 55 | 55 | 440 | 18 |
| 合计 | 150 | 191 | 1,528 | 76 |

- `routes.tsv` 保留全部 162 条登记。11 条占位和 1 条内部体验路由保留原因，样本数为 0。方法、模板或来源不同的行分别计数。同一处理器或别名不代表新增独立能力。
- `实测输入` 取自 LAIAI 夹具。`input-gaps.tsv` 单列 64 条输入差距。图片编辑只测 multipart，JSON 未测。视频创建只测 JSON，multipart 未测。另有 62 条参考输入待确定，本地用 JSON 成功不代表 New API 的请求类型已核实。空白的未测输入列也不能据此解释为完全覆盖。
- `matrix.tsv` 对每个变体要求 Gin、Caddy 各有成功、无权限、无能力或资源不可用、上游或依赖失败四类。主机组的 `calls` 与厂商组的 `submits/polls/reads` 含义不同，空白表示该组无此列。`setup.tsv` 仅列厂商组显式记录的准备样本。其他辅助请求随场景断言，不另计样本。
- `dimensions.tsv` 按渠道标签、插件、插件下的模型声明和宿主协议操作逐项列出结构说明与候选名称，均标记未测。候选为空只表示当前盘点规则没有匹配。保留编号、通用驱动回落、订阅渠道和客户端兼容须分开解释。
- `report.md` 与 `summary.json` 汇总范围、计数和摘要。复算会从 [原始注册](../inventory/README.md) 重建各表，复用各组事件判定与渲染规则，检查完整启动和通过顺序、命令、提交、工作树状态与工具版本。缺失、冲突、错版或样本重复均以非零退出。摘要用于核对文件一致性，无法独立证明采集环境或抵御整套证据被替换。升级参考版本时须重新审核注册摘要、排除项、分组和变体。
