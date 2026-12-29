#!/bin/sh
# 一键部署 entrypoint：先应用迁移（带重试等数据库就绪），再启动 core。
# migrate 失败 30 次（约 60s）则退出 —— 宁可容器明确失败，不要静默跳过 schema。
set -e

# verify is for externally migrated installations. Never fall back to
# automatic DDL when an operator explicitly requests verification.
case "${LAIAI_MIGRATION_MODE-auto}" in
  verify)
    /app/schema-doctor -read-only -dir /app/migrations
    exec /app/core
    ;;
  auto) ;;
  *)
    echo "FATAL: LAIAI_MIGRATION_MODE must be auto or verify" >&2
    exit 2
    ;;
esac

i=0
until /app/migrate -dir /app/migrations; do
  i=$((i+1))
  if [ "$i" -ge 30 ]; then
    echo "FATAL: migrations failed after 30 attempts" >&2
    exit 1
  fi
  echo "migrate: database not ready, retrying ($i/30)..."
  sleep 2
done

exec /app/core
