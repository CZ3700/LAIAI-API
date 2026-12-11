#!/usr/bin/env bash
# LAIAI-NEXT 一键建站部署 —— 新服务器从零到可用站点，一条命令搞定。
#
#   cd infra && ./deploy.sh                                裸 HTTP :80（首次验证/内网）
#   ./deploy.sh --domain api.example.com                   配域名，Caddy 自动 ACME 签 TLS
#   ./deploy.sh --http-port 10599                          指定宿主机 HTTP 端口
#   ./deploy.sh --prod                                     生产：第三方镜像 digest 锁定（自动 pull+取）
#   ./deploy.sh --cn                                       国内机器：Go/npm 走国内镜像源加速构建
#   ./deploy.sh --scale-core 3                             WS-3 单角色多副本（core×3 + Redis 限流/选主）
#   ./deploy.sh --roles --scale-gateway 3 --scale-worker 2 多服务角色水平拆分（gateway×3 + admin×1 + worker×2）
#   ./deploy.sh --external-pg                              复用外部 PostgreSQL（跳过内置 postgres 容器）
#   ./deploy.sh --domain x --prod --cn --roles             组合
#
# 做的事：① 检查 docker/openssl ② 首次自动生成全套密钥写 .env（chmod 600）
#         ③ --prod 自动锁镜像 digest ④ 校验 Caddyfile + build + up（支持多副本/角色拆分）
#         ⑤ 等全部 core/admin/worker 副本健康 ⑥ 打印访问地址 + admin token
#
# 🚨 资金红线：**绝不覆盖已存在的 .env**。LAIAI_DATA_KEYS 是渠道凭证的信封加密密钥，
#    重新生成 = 所有已加密数据无法解密（变砖）。重复运行本脚本安全——已有 .env 原样复用。
set -euo pipefail

cd "$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)" # 切到 infra/ 目录
ENV_FILE=".env"

# ── 解析参数 ──
DOMAIN="" ; HTTP_PORT_ARG="" ; PROD=0 ; CN=0
ROLES_ARG="" ; EXTERNAL_PG_ARG=""
CORE_REPLICAS_ARG="" ; ADMIN_REPLICAS_ARG="" ; WORKER_REPLICAS_ARG=""

require_pos_int() {
  local flag="$1" val="$2"
  case "$val" in
    ''|*[!0-9]*|0) echo "参数 ${flag} 需要正整数，收到：${val}" >&2; exit 2 ;;
  esac
}

while [ $# -gt 0 ]; do
  case "$1" in
    --domain) DOMAIN="${2:?--domain 需要一个域名}"; shift 2 ;;
    --domain=*) DOMAIN="${1#*=}"; shift ;;
    --http-port) HTTP_PORT_ARG="${2:?--http-port 需要端口号}"; shift 2 ;;
    --http-port=*) HTTP_PORT_ARG="${1#*=}"; shift ;;
    --prod) PROD=1; shift ;;
    --cn) CN=1; shift ;;
    --roles) ROLES_ARG=1; shift ;;
    --no-roles) ROLES_ARG=0; shift ;;
    --external-pg) EXTERNAL_PG_ARG=1; shift ;;
    --scale-core|--core-replicas|--scale-gateway|--gateway-replicas)
      CORE_REPLICAS_ARG="${2:?$1 需要副本数}"; require_pos_int "$1" "$CORE_REPLICAS_ARG"
      case "$1" in --scale-gateway|--gateway-replicas) [ -n "$ROLES_ARG" ] || ROLES_ARG=1 ;; esac
      shift 2 ;;
    --scale-core=*|--core-replicas=*|--scale-gateway=*|--gateway-replicas=*)
      CORE_REPLICAS_ARG="${1#*=}"; require_pos_int "${1%%=*}" "$CORE_REPLICAS_ARG"
      case "$1" in --scale-gateway=*|--gateway-replicas=*) [ -n "$ROLES_ARG" ] || ROLES_ARG=1 ;; esac
      shift ;;
    --scale-admin|--admin-replicas)
      ADMIN_REPLICAS_ARG="${2:?$1 需要副本数}"; require_pos_int "$1" "$ADMIN_REPLICAS_ARG"
      [ -n "$ROLES_ARG" ] || ROLES_ARG=1
      shift 2 ;;
    --scale-admin=*|--admin-replicas=*)
      ADMIN_REPLICAS_ARG="${1#*=}"; require_pos_int "${1%%=*}" "$ADMIN_REPLICAS_ARG"
      [ -n "$ROLES_ARG" ] || ROLES_ARG=1
      shift ;;
    --scale-worker|--worker-replicas)
      WORKER_REPLICAS_ARG="${2:?$1 需要副本数}"; require_pos_int "$1" "$WORKER_REPLICAS_ARG"
      [ -n "$ROLES_ARG" ] || ROLES_ARG=1
      shift 2 ;;
    --scale-worker=*|--worker-replicas=*)
      WORKER_REPLICAS_ARG="${1#*=}"; require_pos_int "${1%%=*}" "$WORKER_REPLICAS_ARG"
      [ -n "$ROLES_ARG" ] || ROLES_ARG=1
      shift ;;
    -h|--help) grep '^#' "$0" | sed 's/^# \{0,1\}//'; exit 0 ;;
    *) echo "未知参数：$1（--help 看用法）" >&2; exit 2 ;;
  esac
done

say() { printf '\033[1;36m▸ %s\033[0m\n' "$*"; }
warn() { printf '\033[1;33m! %s\033[0m\n' "$*"; }
die() { printf '\033[1;31m✗ %s\033[0m\n' "$*" >&2; exit 1; }

# ── 依赖检查 ──
command -v docker >/dev/null 2>&1 || die "未装 docker。参考 https://docs.docker.com/engine/install/"
command -v openssl >/dev/null 2>&1 || die "未装 openssl（生成密钥必需）：apt-get install -y openssl"
if docker compose version >/dev/null 2>&1; then
  COMPOSE="docker compose"
elif command -v docker-compose >/dev/null 2>&1; then
  COMPOSE="docker-compose"
else
  die "未装 docker compose 插件（docker compose v2 或 docker-compose）"
fi

# upsert_env KEY VALUE：安全项（domain/镜像 digest/构建源）写入 .env——存在则替换，否则追加。
# 只用于非密钥项；密钥仅在首次生成 .env 时一次性写入，绝不 upsert 覆盖。
upsert_env() {
  local key="$1" val="$2"
  if grep -q "^${key}=" "$ENV_FILE" 2>/dev/null; then
    # 用 | 作 sed 分隔符（digest 含 /，值不会含 |）
    sed -i "s|^${key}=.*|${key}=${val}|" "$ENV_FILE"
  else
    printf '%s=%s\n' "$key" "$val" >> "$ENV_FILE"
  fi
}

# ── 首次：生成全套密钥（幂等：.env 已存在则跳过，绝不重生成）──
if [ -f "$ENV_FILE" ]; then
  say "复用现有 .env（不重新生成密钥）"
else
  # 变砖保险丝（对抗 review CONFIRMED）：.env 不在但数据卷还在（服务器迁移/误删 .env）时，
  # 重新生成 DATA_KEYS 会让旧库里所有信封加密的渠道凭证永远解不开，且脚本还会"成功"启动。
  if docker volume ls -q 2>/dev/null | grep -qE '(^|_)postgres-data$'; then
    die "检测到已有数据卷 postgres-data，但 infra/.env 缺失。此时生成新密钥会让旧库里所有信封加密的渠道凭证永远无法解密（平台变砖）。
     → 正确做法：恢复原 .env 备份到 infra/.env 后重跑本脚本。
     → 确要丢弃旧数据重来：先 docker volume rm <project>_postgres-data（删卷）再跑。"
  fi
  # hex 密钥：纯 [0-9a-f]，在 DSN/YAML/命令行零转义麻烦
  POSTGRES_PASSWORD=$(openssl rand -hex 24)
  REDIS_PASSWORD=$(openssl rand -hex 24)
  LAIAI_AUTH_SECRET=$(openssl rand -hex 32)   # 64 hex ≥ 32 字符
  LAIAI_ADMIN_TOKEN=$(openssl rand -hex 32)
  # 信封加密密钥必须是 base64 的 32 字节（core 强制），格式 k1:<base64>
  DATA_KEY=$(openssl rand -base64 32)
  umask 077 # 确保 .env 只 owner 可读
  cat > "$ENV_FILE" <<EOF
# LAIAI-NEXT 部署配置 —— 由 deploy.sh 自动生成于首次部署。
# 🚨 妥善保管：LAIAI_DATA_KEYS 丢失 = 所有渠道凭证无法解密。绝不重新生成覆盖。
POSTGRES_USER=laiai
POSTGRES_DB=laiai
POSTGRES_PASSWORD=${POSTGRES_PASSWORD}
REDIS_PASSWORD=${REDIS_PASSWORD}
LAIAI_AUTH_SECRET=${LAIAI_AUTH_SECRET}
LAIAI_ADMIN_TOKEN=${LAIAI_ADMIN_TOKEN}
LAIAI_DATA_KEYS=k1:${DATA_KEY}
LAIAI_DATA_KEY_ACTIVE=k1
LAIAI_INVOCATION_RETENTION_DAYS=30
LAIAI_TRUSTED_PROXIES=
LAIAI_DOMAIN=:80
EOF
  chmod 600 "$ENV_FILE"
fi

# ── 域名（非密钥，可安全 upsert）──
if [ -n "${DOMAIN}" ]; then
  upsert_env LAIAI_DOMAIN "${DOMAIN}"
  say "域名 → ${DOMAIN}（Caddy 将自动签发 TLS）"
fi

# ── 国内镜像源加速构建（非密钥）──
if [ "$CN" = 1 ]; then
  upsert_env GOPROXY "https://goproxy.cn,direct"
  upsert_env NPM_REGISTRY "https://registry.npmmirror.com"
  say "构建源 → 国内镜像（goproxy.cn / npmmirror）"
fi

# ── 端口 / 多实例 / 角色拆分配置（非密钥，可安全持久化到 .env）──
if [ -n "$HTTP_PORT_ARG" ]; then
  require_pos_int "--http-port" "$HTTP_PORT_ARG"
  upsert_env HTTP_PORT "$HTTP_PORT_ARG"
  say "HTTP 端口 → $HTTP_PORT_ARG"
fi

get_env_val() {
  local key="$1" def="${2:-}"
  local val
  val=$(grep -E "^${key}=" "$ENV_FILE" 2>/dev/null | head -n 1 | cut -d= -f2- || true)
  if [ -n "$val" ]; then printf '%s' "$val"; else printf '%s' "$def"; fi
}

ROLES="${ROLES_ARG:-$(get_env_val LAIAI_ROLES_MODE 0)}"
EXTERNAL_PG="${EXTERNAL_PG_ARG:-$(get_env_val LAIAI_EXTERNAL_PG 0)}"
CORE_REPLICAS="${CORE_REPLICAS_ARG:-$(get_env_val LAIAI_CORE_REPLICAS 1)}"
ADMIN_REPLICAS="${ADMIN_REPLICAS_ARG:-$(get_env_val LAIAI_ADMIN_REPLICAS 1)}"
WORKER_REPLICAS="${WORKER_REPLICAS_ARG:-$(get_env_val LAIAI_WORKER_REPLICAS 1)}"

[ -n "$ROLES_ARG" ] && upsert_env LAIAI_ROLES_MODE "$ROLES"
[ -n "$EXTERNAL_PG_ARG" ] && upsert_env LAIAI_EXTERNAL_PG "$EXTERNAL_PG"
[ -n "$CORE_REPLICAS_ARG" ] && upsert_env LAIAI_CORE_REPLICAS "$CORE_REPLICAS"
[ -n "$ADMIN_REPLICAS_ARG" ] && upsert_env LAIAI_ADMIN_REPLICAS "$ADMIN_REPLICAS"
[ -n "$WORKER_REPLICAS_ARG" ] && upsert_env LAIAI_WORKER_REPLICAS "$WORKER_REPLICAS"

# ── 生产 digest 锁定：自动 pull 第三方镜像并取真实 digest 写入 .env ──
COMPOSE_FILES="-f docker-compose.yml"
if [ "$PROD" = 1 ]; then
  COMPOSE_FILES="$COMPOSE_FILES -f docker-compose.prod.yml"
  for spec in "POSTGRES_IMAGE postgres:16-alpine" "REDIS_IMAGE redis:7-alpine"; do
    var="${spec%% *}"; tag="${spec#* }"
    cur=$(grep "^${var}=" "$ENV_FILE" 2>/dev/null | cut -d= -f2- || true)
    if [ -z "$cur" ] || printf '%s' "$cur" | grep -q "REPLACE"; then
      say "锁定 ${tag} digest…"
      docker pull "$tag" >/dev/null 2>&1 || warn "拉取 ${tag} 失败，尝试用本地已有镜像"
      # set -e 下 inspect 对无 RepoDigest 的镜像会非零退出并提前中断——|| true 让友好的 die 能兜住
      digest=$(docker image inspect "$tag" --format '{{index .RepoDigests 0}}' 2>/dev/null || true)
      [ -n "$digest" ] || die "取 ${tag} digest 失败——本地无该镜像的 RepoDigest（离线/未成功拉取）。联网后重试，或手动在 .env 设 ${var}=<image>@sha256:<digest>。"
      upsert_env "$var" "$digest"
    fi
  done
fi

SCALE_ARGS="--scale core=${CORE_REPLICAS}"
CADDY_GW_UPSTREAM="core"
CADDY_ADMIN_UPSTREAM="core"
WAIT_SERVICES="core"

if [ "$ROLES" = 1 ]; then
  COMPOSE_FILES="$COMPOSE_FILES -f docker-compose.roles.yml"
  SCALE_ARGS="--scale core=${CORE_REPLICAS} --scale core-admin=${ADMIN_REPLICAS} --scale core-worker=${WORKER_REPLICAS}"
  CADDY_GW_UPSTREAM="core-gateway"
  CADDY_ADMIN_UPSTREAM="core-admin"
  WAIT_SERVICES="core core-admin core-worker"
  say "部署拓扑：多服务角色拆分（gateway×${CORE_REPLICAS} + admin×${ADMIN_REPLICAS} + worker×${WORKER_REPLICAS}）"
else
  say "部署拓扑：单角色实例（core×${CORE_REPLICAS}）"
fi

if [ "$EXTERNAL_PG" = 1 ]; then
  COMPOSE_FILES="$COMPOSE_FILES -f docker-compose.external-pg.yml"
  if [ "$ROLES" = 1 ]; then
    COMPOSE_FILES="$COMPOSE_FILES -f docker-compose.roles-external-pg.yml"
  fi
  say "数据库模式：外部 PostgreSQL（LAIAI_DSN）"
fi

# ── 离线校验 Caddyfile ──
DOM_CHECK=$(get_env_val LAIAI_DOMAIN ":80")
say "离线校验 Caddyfile…"
docker run --rm -v "${PWD}/Caddyfile:/etc/caddy/Caddyfile:ro" \
  -e "LAIAI_DOMAIN=${DOM_CHECK}" \
  -e "LAIAI_GATEWAY_UPSTREAM=${CADDY_GW_UPSTREAM}" \
  -e "LAIAI_ADMIN_UPSTREAM=${CADDY_ADMIN_UPSTREAM}" \
  caddy:2-alpine caddy validate --config /etc/caddy/Caddyfile --adapter caddyfile >/dev/null

# ── 起栈 ──
say "构建并启动（首次编译 core+caddy 约 2-3 分钟）…"
# shellcheck disable=SC2086
$COMPOSE $COMPOSE_FILES up -d --build --remove-orphans $SCALE_ARGS

# ── 等全部服务副本健康（直读容器健康态，不依赖 Caddy 路由）──
wait_service_healthy() {
  local svc="$1" expected="$2"
  say "等待 ${svc}（×${expected}）就绪…"
  local cids="" count=0
  for _ in $(seq 1 20); do
    # shellcheck disable=SC2086
    cids=$($COMPOSE $COMPOSE_FILES ps -q "$svc" || true)
    count=$(printf '%s\n' "$cids" | grep -c . || true)
    [ "$count" -ge "$expected" ] && break
    sleep 1
  done
  [ "$count" -ge "$expected" ] || die "${svc} 副本数不足（期望 ${expected}，实际 ${count}），查日志：$COMPOSE $COMPOSE_FILES logs ${svc}"

  for _ in $(seq 1 60); do
    local all_ok=1
    for cid in $cids; do
      local run status
      run=$(docker inspect --format '{{.State.Status}}' "$cid" 2>/dev/null || echo "?")
      case "$run" in
        exited|dead) die "${svc} 容器 ${cid} 启动失败。查日志：$COMPOSE $COMPOSE_FILES logs ${svc}" ;;
      esac
      status=$(docker inspect --format '{{if .State.Health}}{{.State.Health.Status}}{{end}}' "$cid" 2>/dev/null || echo "")
      if [ "$status" != "healthy" ]; then
        all_ok=0
      fi
    done
    if [ "$all_ok" = 1 ]; then
      return 0
    fi
    sleep 3
  done
  return 1
}

healthy=1
if ! wait_service_healthy core "$CORE_REPLICAS"; then healthy=0; fi
if [ "$ROLES" = 1 ]; then
  if ! wait_service_healthy core-admin "$ADMIN_REPLICAS"; then healthy=0; fi
  if ! wait_service_healthy core-worker "$WORKER_REPLICAS"; then healthy=0; fi
fi

# ── 汇报 ──
echo
if [ "$healthy" = 1 ]; then
  say "部署成功 ✅"
else
  warn "部分服务未在超时内报告健康——可能仍在迁移或构建。查日志：$COMPOSE $COMPOSE_FILES logs -f ${WAIT_SERVICES}"
fi

DOM=$(get_env_val LAIAI_DOMAIN ":80")
HTTP_PORT_VAL=$(get_env_val HTTP_PORT "80")
PORT_SUFFIX=""
if [ "$HTTP_PORT_VAL" != "80" ]; then PORT_SUFFIX=":${HTTP_PORT_VAL}"; fi
if [ -n "$DOM" ] && [ "$DOM" != ":80" ]; then
  echo "  门户首页：https://${DOM}/home   （首次访问 Caddy 签 TLS 需十几秒）"
  echo "  管理后台：https://${DOM}/admin  （首次进入可创建首个超级管理员）"
  echo "  API：     https://${DOM}/v1     （OpenAI 兼容）"
else
  ip=$(hostname -I 2>/dev/null | awk '{print $1}'); [ -n "$ip" ] || ip="<server-ip>"
  echo "  门户首页：http://${ip}${PORT_SUFFIX}/home     （裸 HTTP；配 --domain 后自动 TLS）"
  echo "  管理后台：http://${ip}${PORT_SUFFIX}/admin    （首次进入可创建首个超级管理员）"
  echo "  API：     http://${ip}${PORT_SUFFIX}/v1"
fi
ADMIN=$(grep '^LAIAI_ADMIN_TOKEN=' "$ENV_FILE" | cut -d= -f2-)
echo "  破玻璃管理员令牌（支持 X-Admin-Token 头调用运营接口，请妥善保存）："
echo "    ${ADMIN}"
echo
echo "  下一步：① 打开管理后台 /admin 创建首个超级管理员账号（或登录控制台）；"
echo "         ② 进入控制台配渠道/定价/支付。"
echo "  所有密钥在 infra/.env（chmod 600）。务必备份——尤其 LAIAI_DATA_KEYS，丢了渠道凭证永远解不开。"
