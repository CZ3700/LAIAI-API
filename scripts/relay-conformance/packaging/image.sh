#!/usr/bin/env bash
# Run only on a disposable, local Linux Docker host. No pulls or host ports.
set -euo pipefail
umask 077
if [[ "$(uname -s)" != Linux || "$#" != 3 || "$1" != --isolated-linux ]]; then
  echo 'usage: bash image.sh --isolated-linux LOCAL_IMAGE RELEASE_FIXTURES' >&2
  exit 64
fi
artifacts=$(cd "$3" && pwd -P)
cd "$(dirname "$0")"
here=$PWD
test -s "$artifacts/SHA256SUMS"
test -x "$artifacts/adapterhost.test"
test -s "$here/../../../infra/Caddyfile"
# Do not consult host Docker contexts, credentials or plugins from HOME.
sandbox=$(mktemp -d)
export HOME=$sandbox DOCKER_CONFIG=$sandbox
unset DOCKER_CONTEXT DOCKER_HOST DOCKER_TLS_VERIFY DOCKER_CERT_PATH
d() { docker --host=unix:///var/run/docker.sock "$@"; }
declare -a names=()
network_created=false
cleanup() {
  local rc=$? id
  for id in "${names[@]}"; do d rm -fv "$id" >/dev/null || rc=1; done
  if "$network_created"; then d network rm "$net" >/dev/null || rc=1; fi
  rm -f "$sandbox/extra.env" "$sandbox/worker.log"
  rmdir "$sandbox" 2>/dev/null || :
  exit "$rc"
}
trap cleanup EXIT
img=$(d image inspect --format '{{.Id}}' -- "$2")
for i in "$img" postgres:16-alpine redis:7-alpine caddy:2-alpine; do
  d image inspect --format '{{.Id}} {{.Architecture}} {{.Size}}' "$i"
done
test "$(d image inspect --format '{{.Config.User}}' "$img")" = laiai
lock=(--read-only --cap-drop=ALL --security-opt=no-new-privileges:true)
d run --pull=never --rm --network none "${lock[@]}" --entrypoint sh -v "$artifacts/SHA256SUMS:/release:ro" "$img" -ec '
  id; test "$(id -u)" -ne 0; cd /app
  stat -c "%a %U %G" adapter-worker; test ! -w adapter-worker
  test "$(wc -l < /release)" -eq 5
  for name in core migrate adapter-worker schema-doctor smoke; do
    grep -Eq "^[a-f0-9]{64}  ${name}$" /release
  done
  sha256sum -c /release; sh -n entrypoint.sh
  ./schema-doctor -dir ./migrations -lint
'
digest=$(awk '$2=="adapter-worker"{print $1}' "$artifacts/SHA256SUMS")
test "${#digest}" = 64
d run --rm --pull=never --network none "${lock[@]}" -v "$artifacts/adapterhost.test:/testbin:ro" \
  -e LAIAI_TEST_WORKER=/app/adapter-worker -e LAIAI_TEST_WORKER_SHA256="$digest" --entrypoint /testbin "$img" \
  -test.count=20 -test.v -test.run '^TestPackagedWorker$' -test.timeout=120s | tee "$sandbox/worker.log"
test "$(grep -c '^--- PASS: TestPackagedWorker (' "$sandbox/worker.log")" = 20
python3 -B -c 'import sys, check; print(check.fixture(sys.argv[1]))' "$digest" > "$sandbox/extra.env"
net="relay-check-$(openssl rand -hex 7)"
d network create --internal "$net" >/dev/null
network_created=true
start() {
  local alias=$1 id
  shift
  id=$(d run --pull=never -d --network "$net" --network-alias "$alias" --name "$net-$alias" "$@")
  names+=("$id")
}
pw=$(openssl rand -hex 24)
start pg --tmpfs /var/lib/postgresql/data:rw,size=256m -e POSTGRES_PASSWORD="$pw" -e POSTGRES_DB=relay -e POSTGRES_USER=relaytest postgres:16-alpine
start cache redis:7-alpine redis-server --requirepass "$pw" --save "" --appendonly no
for n in {1..50}; do
  if d exec "$net-pg" pg_isready -U relaytest -d relay -h 127.0.0.1 >/dev/null 2>&1; then break; fi
  sleep .3
done
d exec "$net-pg" pg_isready -U relaytest -d relay -h 127.0.0.1
dsn="postgres://relaytest:$pw@pg:5432/relay?sslmode=disable"
cfg=(-e LAIAI_DSN="$dsn" -e LAIAI_AUTH_SECRET="$(openssl rand -hex 32)" -e LAIAI_REDIS_ADDR=cache:6379 -e LAIAI_REDIS_PASSWORD="$pw"
  -e LAIAI_DATA_KEYS="local:$(openssl rand -base64 32)" -e LAIAI_DATA_KEY_ACTIVE=local -e LAIAI_SHUTDOWN_GRACE=20s -e GOMAXPROCS=2)
service() { start "$1" "${lock[@]}" --tmpfs /tmp:rw,size=64m "${cfg[@]}" -e LAIAI_ROLE="$1" "$img"; }
ready() {
  local alias=$1 addr=$2 role=$3 status=""
  for n in {1..75}; do
    status=$(d exec "$net-$alias" wget -qO- "http://$addr/readyz" 2>/dev/null) || :
    if [[ "$status" == *'"role":"'"$role"'"'* && "$status" == *'"status":"ready"'* ]]; then
      echo "$alias -> $addr $status"
      d exec "$net-$alias" wget -qO- "http://$addr/healthz" | grep -q '"status":"ok"'
      return 0
    fi
    [[ "$(d inspect --format '{{.State.Running}}' "$net-$alias")" == true ]] || break
    sleep .2
  done
  echo "$alias $addr readiness failed"
  d inspect --format '{{.State.Status}} exit={{.State.ExitCode}}' "$net-$alias"
  return 1
}
stop_core() {
  local exitcode
  d stop -t 25 "$net-$1" >/dev/null
  exitcode=$(d inspect --format '{{.State.ExitCode}}' "$net-$1")
  echo "$1 shutdown $exitcode"
  test "$exitcode" = 0
}
schema() {
  d run --pull=never --rm "${lock[@]}" --network "$net" -e LAIAI_DSN="$dsn" --entrypoint /app/schema-doctor "$img" -dir /app/migrations
}
check_endpoint() {
  local role=$1 host=$2 path=$3 want=$4 result
  result=$(d exec "$net-$role" wget -S -O- --post-data='{}' --header='Content-Type: application/json' "http://$host$path" 2>&1 || :)
  if ! grep -Eq "HTTP/1[.][01] $want " <<<"$result"; then
    echo "$host$path expected HTTP $want" >&2
    return 1
  fi
  echo "$host$path HTTP $want"
}
vendor=/doubao/api/v3/contents/generations/tasks
# Only the disposable internal database is in scope. Check the observed
# failure and the absence of initialized tables, not just the exit status.
reject_start() {
  local alias=$1 mode=$2 want=$3 marker=$4 rc
  start "$alias" "${lock[@]}" --tmpfs /tmp:rw,size=64m "${cfg[@]}" \
    -e LAIAI_ROLE=all -e LAIAI_MIGRATION_MODE="$mode" "$img"
  rc=$(timeout 20 docker --host=unix:///var/run/docker.sock wait "$net-$alias")
  test "$rc" = "$want"
  d logs "$net-$alias" 2>&1 | grep -F "$marker" >/dev/null
  test "$(d exec "$net-pg" psql -XqwAt -U relaytest -d relay \
    -c "SELECT count(*) FROM pg_tables WHERE schemaname='public'")" = 0
  echo "PASS startup $alias rejected exit=$rc tables=0"
}
reject_start previous verify 1 'FAIL: read-only schema check rejected the target'
reject_start unknown invalid 2 'FATAL: LAIAI_MIGRATION_MODE must be auto or verify'
reject_start empty '' 2 'FATAL: LAIAI_MIGRATION_MODE must be auto or verify'
service all
ready all 127.0.0.1:8080 all
schema
check_endpoint all 127.0.0.1:8080 "$vendor" 404
stop_core all
start verified "${lock[@]}" --tmpfs /tmp:rw,size=64m "${cfg[@]}" \
  -e LAIAI_ROLE=all -e LAIAI_MIGRATION_MODE=verify "$img"
ready verified 127.0.0.1:8080 all
d logs "$net-verified" 2>&1 | grep -Fx 'OK: read-only PostgreSQL schema check passed' >/dev/null
echo "PASS startup verified read-only head"
stop_core verified
cfg+=(--env-file "$sandbox/extra.env")
for role in gateway admin worker; do service "$role"; done
for role in gateway admin worker; do ready "$role" 127.0.0.1:8080 "$role"; done
schema
start edge -e LAIAI_DOMAIN=:80 -e LAIAI_GATEWAY_UPSTREAM=gateway -e LAIAI_ADMIN_UPSTREAM=admin -v "$here/../../../infra/Caddyfile:/etc/caddy/Caddyfile:ro" caddy:2-alpine
ready gateway edge admin
check_endpoint gateway edge /v1/chat/completions 401
check_endpoint gateway edge "$vendor" 401
check_endpoint gateway edge /vidu/ent/v2/text2video 401
for role in gateway worker admin; do stop_core "$role"; done
echo "PASS image, worker, migrations, 4 roles, edge, shutdown"
