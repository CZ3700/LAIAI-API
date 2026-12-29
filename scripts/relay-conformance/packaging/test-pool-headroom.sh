#!/bin/sh
# Run from the Go workspace root, as a non-root user in an isolated
# PostgreSQL 16 Linux container. The compiler and modules must be present.
set -eu
umask 077
[ "$(id -u)" != 0 ] && [ -f core/internal/dberr/completion.go ] || exit 2
dir=$(CDPATH="" cd "$(dirname "$0")" && pwd)
lab=$(mktemp -d /tmp/relay-pool.XXXXXXXX)
trap 'rm -rf "$lab"' EXIT
tool() { env -i PATH="$PATH" LANG=C HOME="$lab" "$@"; }
tool python3 -I -B "$dir/primary_pool.py" --write "$lab/pools.json" < "$dir/pool-headroom.json" > "$lab/plan"
tool python3 -I -B - "$lab" "$dir" <<'PY'
from pathlib import Path
import json, sys
lab, src = map(Path, sys.argv[1:])
assert json.loads((lab/'plan').read_text()) == dict(available=80, planned=80, remaining=0, completion=2, idle=32)
fixture = src / 'pool_headroom_test.go.txt'
target = Path('core/internal/dberr/pool_headroom_test.go').absolute()
assert fixture.is_file() and not target.exists()
(lab/'files.json').write_text(json.dumps(dict(Replace={str(target):str(fixture)})))
PY

# Build both executables before the first cluster is started.
for variant in normal race; do
    set --
    if [ "$variant" = race ]; then set -- -race; fi
    go test -c -p=2 -tags=sonic -overlay="$lab/files.json" "$@" -o "$lab/$variant" ./core/internal/dberr
done
tool initdb -D "$lab/data" -U pool_owner --auth-host=reject --auth-local=trust -E UTF8 --no-locale >/dev/null
stop() {
    tool pg_ctl -D "$lab/data" -m fast -w stop >/dev/null || return 1
    rm -rf "$lab"
}
tool pg_ctl -D "$lab/data" -l "$lab/server.log" -w start \
    -o "-c listen_addresses= -c unix_socket_directories=$lab -c max_connections=100 -c superuser_reserved_connections=3 -c reserved_connections=0 -c shared_buffers=32MB" >/dev/null
trap stop EXIT
db() { tool psql -X -w -qAt -v ON_ERROR_STOP=1 -h "$lab" -p 5432 -U pool_owner -d "$1" -c "$2"; }
db postgres "CREATE ROLE relay_sample LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE"
for variant in normal race; do
    name=relay_pool_$variant
    db postgres "CREATE DATABASE $name OWNER relay_sample"
    db "$name" "CREATE TABLE pool_check(enabled boolean, gateway integer, phase text, PRIMARY KEY(enabled,gateway,phase));
                ALTER TABLE pool_check OWNER TO relay_sample"
    tool RELAY_POOL_LAB="$lab" RELAY_POOL_BUILD="$variant" GOMAXPROCS=2 "$lab/$variant" \
        -test.v -test.run '^TestPoolHeadroom$' -test.timeout 2m
    [ "$(db "$name" "SELECT count(*) FROM pool_check")" = 6 ]
    [ "$(db postgres "SELECT count(*) FROM pg_stat_activity WHERE datname='$name' AND backend_type='client backend'")" = 0 ]
    echo "PASS primary recovery $variant rows=6 clients=0"
done
