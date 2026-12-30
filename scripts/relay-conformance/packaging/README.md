# 中转内核镜像验收

只在隔离测试环境使用。基础编排保持原配置。单体需要传递额外内核配置时才在基础文件后叠加 `infra/docker-compose.kernel.yml`。分角色时按 `docker-compose.yml`、`docker-compose.roles.yml`、`docker-compose.kernel.yml`、`docker-compose.roles-kernel.yml` 的顺序。原有服务名、角色、端口和凭据来源保持不变。静态容量分片需为每个实例提供独立编号。

## 离线检查

```sh
python3 -B -m unittest discover -s scripts/relay-conformance/packaging
python3 -B scripts/relay-conformance/packaging/check.py
```

共展开 24 次配置，检查 14 个可选内核变量只在显式叠加时出现，另对单体和分角色的 `LAIAI_MIGRATION_MODE` 分别核对未设置、`verify`、`auto`、空值和未知值。这个开关由基础文件和分角色文件传递。明确给出空值或未知值时，入口拒绝启动。使用临时 HOME、空环境文件和不存在的 Docker 套接字。第二步要求本机有 Compose。`check.py` 的示例只供配置测试，不能当作部署公钥或生产参数。

## 构建两个来源

从同一干净提交和同一编译器版本，在受信的构建环境独立生成校验清单与测试程序。原生或交叉编译均可。下面按 Linux arm64 举例。amd64 改 `GOARCH`，镜像和测试主机架构须匹配。Go 版本与 `infra/core.Dockerfile` 中的固定镜像一致。

```sh
set -eu
out=$(mktemp -d)
(
  cd core
  export GOWORK=off GOOS=linux GOARCH=arm64 CGO_ENABLED=0 GOFLAGS=-mod=readonly
  for name in core adapter-worker migrate schema-doctor smoke; do
    go build -tags=sonic -trimpath -buildvcs=false -ldflags="-s -w" -o "$out/$name" "./cmd/$name"
  done
  go test -c -tags=sonic,packagedworker -trimpath -o "$out/adapterhost.test" ./internal/adapterhost
)
(cd "$out" && shasum -a 256 core adapter-worker migrate schema-doctor smoke > SHA256SUMS)
printf 'Fixture directory %s\n' "$out"
```

只传递独立的 `SHA256SUMS` 与可执行的 `adapterhost.test`。清单对容器内非 root 用户须可读。独立构建的清单不能取自待验证镜像。用仓库的 `infra/core.Dockerfile` 另构建本机镜像，保存实际使用的基础镜像摘要和构建日志。需要 Docker Engine、Compose、Bash、Python 3、OpenSSL。预先准备好 `postgres:16-alpine`、`redis:7-alpine`、`caddy:2-alpine` 的受信镜像。

## 实际启动

在独享、临时、无业务数据的 Linux 虚拟机执行。`LOCAL_IMAGE` 为已构建的镜像 ID 或本地标签，`FIXTURES` 为上一步独立交付的目录。运行账户须可访问本地 Docker 套接字。可在运行前记录标签对应的不可变摘要。检查器不会拉取镜像、发布端口、向外部模型发请求或加载业务环境文件。

```sh
bash scripts/relay-conformance/packaging/image.sh --isolated-linux "$LOCAL_IMAGE" "$FIXTURES"
```

- 第一阶段禁网、只读、删除全部附加权限。校验五个二进制、入口、迁移清单及 UID。在发行镜像内连续运行 20 轮独立进程调用。检查真实 Linux 资源上限、地址预留余量、拒绝提高继承的低上限、脚本错误、顺序、超时、超限、故障后重建。没有执行目标测试也会失败。
- 第二阶段使用随机内部网络、临时数据库与缓存。单体空库启动，检查默认未启用的厂商路由。随后在同一数据上启动网关、管理和后台进程。三者使用从分角色 Compose 展开值中取出的 14 项合成配置。逐项核对健康、角色、迁移与结构。用仓库 Caddyfile 验证控制面就绪和数据面鉴权，确认新厂商路径按显式配置启用。每个内核进程收到终止信号后须正常退出。
- 清理仅涉及本次新建的容器、匿名卷和内部网络。此项覆盖独立运行时、配置解析和入口分流。它没有验证完整发布脚本、线上证书、上游真实模型或凭证。另按[协议验收](../README.md)检查授权后的业务路径。若资源限制不能建立，排查部署前置条件，禁止放宽隔离继续运行。
