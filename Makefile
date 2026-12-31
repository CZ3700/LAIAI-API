# LAIAI-NEXT CI gate（移植旧平台 make ci 纪律；目标保持幂等、无时间戳产物）
GOPROXY ?= https://goproxy.cn,direct
export GOPROXY
# CI and local builds use the installed, verified compiler consistently.
export GOTOOLCHAIN := local

.PHONY: ci test vet build migrate-lint pg-migrate-smoke help
.PHONY: web-react ci-all
.PHONY: release-check toolchain-check relay-conformance relay-evidence-test relay-pg-regressions studio-pg-regressions

ci: vet migrate-lint test build ## 完整本地 CI gate（提交前必跑）

toolchain-check: ## 核验已安装 Go 安全基线（禁止自动下载替代旧编译器）
	sh scripts/check-go-toolchain.sh

vet: toolchain-check ## go vet 全 workspace
	cd core && go vet ./...
	cd relay && go vet ./...
	go vet scripts/relay-conformance/ci/*.go

migrate-lint: toolchain-check ## 迁移安全 lint（破坏性 DDL 即 fail；离线无需 DB）
	cd core && go run ./cmd/schema-doctor -lint -dir ../migrations

pg-migrate-smoke: toolchain-check ## 真 PostgreSQL 迁移冒烟（需 LAIAI_DSN；apply×2 幂等 + schema-doctor 漂移体检）
	test -n "$${LAIAI_DSN:-}"
	cd core && go run ./cmd/migrate -dir ../migrations
	cd core && go run ./cmd/migrate -dir ../migrations
	cd core && go run ./cmd/schema-doctor -dir ../migrations

relay-evidence-test: ## 离线复核中转门禁和各组观测脚本
	@set -e; suites=0; \
	for suite in scripts/relay-conformance scripts/relay-conformance/*/; do \
		set -- "$$suite"/test*.py; \
		[ -f "$$1" ] || continue; \
		echo "Python tests in $$suite"; \
		(cd "$$suite" && python3 -B -m unittest discover); \
		suites=$$((suites + 1)); \
	done; \
	test "$$suites" -gt 0
	python3 -B scripts/relay-conformance/benchmark_gate.py --self-test

relay-conformance: toolchain-check relay-evidence-test ## 中转基线与内核清单（仅隔离 PG）
	@test -n "$$LAIAI_PG_TEST_DSN"
	python3 -B scripts/relay-conformance/gate.py

relay-pg-regressions: toolchain-check ## 用量、迁移与调度竞态回归（仅隔离 PG）
	@test -n "$$LAIAI_PG_TEST_DSN"
	python3 -B scripts/relay-conformance/gate.py --pg-regressions --race
	go test -count=1 -race -tags=sonic,integration -v ./core/internal/server -run '^TestPoll(DueHint|ProgressIsolation|ReferenceOwnership|ScanClockStep|PeerBackoff|BackoffAcrossScans)$$'

studio-pg-regressions: toolchain-check ## 创作中心、跨实例和网关分流回归（仅隔离 PG）
	@test -n "$$LAIAI_PG_TEST_DSN"
	go test -count=1 -race -tags=sonic,integration -v ./core/internal/server -run '^TestPlayground2026'

test: toolchain-check ## 全部测试（纯 Go sqlite，无 CGO，启用 sonic JSON）
	go test -count=1 scripts/relay-conformance/ci/*.go
	go run scripts/relay-conformance/ci/groups.go ./core/... ./relay/...

build: toolchain-check ## 编译检查（不产出二进制）
	cd core && go build -tags=sonic -o /dev/null ./...
	cd relay && go build -tags=sonic -o /dev/null ./...

web-react: ## React 19 控制台单测、类型检查与构建（需要 Node 22.6+）
	cd web-react && npm test && npm run build

ci-all: ci web-react ## 全栈门禁（Go + React 19 控制台）

release-check: ## Linux 隔离发布脚本测试；外部 git/docker/HTTP 使用测试替身，不访问生产
	bash -n infra/release.sh
	find infra/release -name '*.sh' -exec bash -n {} +
	bash infra/release/tests/test_backup.sh
	bash infra/release/tests/test_data.sh
	PYTHONDONTWRITEBYTECODE=1 python3 -m unittest discover -s infra/release/tests -p 'test_*.py' -v

help:
	@grep -E '^[a-z-]+:.*##' $(MAKEFILE_LIST) | sed 's/:.*##/ —/'
