#!/usr/bin/env bash
set -euo pipefail
umask 077
blocked() { printf 'BLOCKED: %s\n' "$*" >&2; exit 2; }
here=$(cd "$(dirname "$0")/clients" && pwd -P)
root=$(cd "$here/../../.." && pwd -P)
gateway= workdir=
while [[ $# -gt 0 ]]; do
    [[ $# -ge 2 ]] || blocked 'missing argument'
    case "$1" in
        --gateway) gateway=$2 ;;
        --workdir) workdir=$2 ;;
        *) blocked "unknown option $1" ;;
    esac
    shift 2
done
[[ "$gateway" =~ ^http://127[.]0[.]0[.]1:([1-9][0-9]{3,4})$ ]] || blocked '127.0.0.1 and a high port required'
port=${BASH_REMATCH[1]}
(( port >= 1024 && port <= 65535 )) || blocked 'invalid gateway port'
[[ -d "$workdir" && ! -L "$workdir" && -z $(ls -A "$workdir") ]] || blocked 'workdir must be a new empty directory'
workdir=$(cd "$workdir" && pwd -P)
runtime=${LAIAI_CLIENT_RUNTIME:-}
[[ -n "$runtime" && -x "$runtime/venv/bin/python" ]] || blocked 'install the pinned clients and set LAIAI_CLIENT_RUNTIME'
runtime=$(cd "$runtime" && pwd -P)
node=$(command -v node) || blocked 'node missing'
for name in legacy.test newapi.test; do
    [[ -x "$runtime/$name" ]] || blocked "missing comparison gateway $name"
done
"$runtime/venv/bin/python" -I - "$port" <<'PY' || blocked 'gateway port occupied'
import socket, sys
with socket.socket() as server:
    try:
        server.bind(("127.0.0.1", int(sys.argv[1])))
    except OSError:
        raise SystemExit(2)
PY
mkdir -m 700 "$workdir/build" "$workdir/home"
(cd "$root" && GOPROXY=off go test -c -tags=sonic -o "$workdir/build/fixture.test" ./core/internal/server) || blocked 'gateway fixture build failed'
args=("$runtime/venv/bin/python" -I "$here/run.py" "$runtime" "$workdir" "$gateway" "$node")
clean=(env -i "PATH=/usr/bin:/bin:/usr/sbin:/sbin:$(dirname "$node")" "HOME=$workdir/home" "TMPDIR=$workdir/home")
case "$(uname -s)" in
    Darwin)
        [[ -x /usr/bin/sandbox-exec ]] || blocked 'macOS loopback sandbox unavailable'
        exec "${clean[@]}" "${args[@]}"
        ;;
    Linux)
        # Never fall back to the host network. Gateways and clients all share
        # an empty user/network namespace with its own loopback interface.
        command -v unshare >/dev/null && command -v ip >/dev/null || blocked 'unshare and ip required'
        unshare --user --map-root-user --net true || blocked 'private network namespace unavailable'
        exec "${clean[@]}" unshare --user --map-root-user --net /bin/sh -ec \
            'ip link set lo up; exec "$@"' sh "${args[@]}"
        ;;
    *) blocked 'no loopback isolation available' ;;
esac
