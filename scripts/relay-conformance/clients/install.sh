#!/usr/bin/env bash
# Install pinned clients and compile loopback-only comparison gateways OUTSIDE the repository.
# Takes a clean, empty runtime directory and a local git checkout of QuantumNous/new-api.
set -euo pipefail
umask 077
fail() { printf 'BLOCKED: %s\n' "$*" >&2; exit 2; }
[[ $# == 2 ]] || fail 'usage: clients/install.sh EMPTY_RUNTIME_DIR NEW_API_CHECKOUT'
here=$(cd "$(dirname "$0")" && pwd -P)
root=$(cd "$here/../../.." && pwd -P)
[[ -d "$1" && ! -L "$1" && -z $(ls -A "$1") ]] || fail 'empty runtime directory required'
dest=$(cd "$1" && pwd -P)
[[ "$dest/" != "$root/"* ]] || fail 'runtime must be outside the source tree'
new=$(cd "$2" && pwd -P)
legacy=be8e3184b598534195252407383a43fe6a77b6ef
newapi=0143253591179419b6a1a374ee8e350018dd6c66
git -C "$root" cat-file -e "$legacy^{commit}" || fail 'missing LAIAI be8e318'
git -C "$new" cat-file -e "$newapi^{commit}" || fail 'missing New API rc.53'
python=$(command -v python3.12) || fail 'Python 3.12 required'
npm=$(command -v npm) || fail 'npm required'
command -v node >/dev/null || fail 'Node required'
go=$(command -v go) || fail 'Go 1.26.10 required'
benchgo=${LAIAI_BENCH_GO:-$go}
mkdir -m 700 "$dest"/{home,tmp,js,legacy-src,newapi-src}
# No user pip, npm, CLI or proxy configuration is inherited.
safe_env=(env -i "PATH=$PATH" "HOME=$dest/home" "TMPDIR=$dest/tmp")
"${safe_env[@]}" "$python" -I -m venv "$dest/venv"
"${safe_env[@]}" "$dest/venv/bin/python" -I -m pip --isolated --disable-pip-version-check \
  install --index-url https://pypi.org/simple --no-deps --only-binary=:all: -r "$here/requirements.txt"
"${safe_env[@]}" "$dest/venv/bin/python" -I -m pip --isolated --disable-pip-version-check check
cp "$here/package.json" "$here/package-lock.json" "$dest/js"
(cd "$dest/js" && "${safe_env[@]}" "$npm" ci --ignore-scripts --no-audit --no-fund)
git -C "$root" archive "$legacy" core relay migrations go.work go.work.sum | tar -xf - -C "$dest/legacy-src"
git -C "$new" archive "$newapi" | tar -xf - -C "$dest/newapi-src"
"$python" -I - "$here" "$dest" <<'PY'
from pathlib import Path
import json
import sys
here, dest = map(Path, sys.argv[1:])
for name, subdir in [("legacy", "core/internal/server"), ("newapi", "router")]:
    target = dest / (name + "-src") / subdir / "local_protocol_test.go"
    overlay = {"Replace": {str(target): str(here / (name + "_test.go.txt"))}}
    (dest / (name + ".overlay.json")).write_text(json.dumps(overlay))
PY
(cd "$dest/legacy-src" && "$go" test -c -tags=sonic -overlay="$dest/legacy.overlay.json" \
    -o "$dest/legacy.test" ./core/internal/server)
(cd "$dest/newapi-src" && GOWORK=off "$benchgo" test -c -overlay="$dest/newapi.overlay.json" \
    -o "$dest/newapi.test" ./router)
printf 'Installed local clients. Set LAIAI_CLIENT_RUNTIME=%q\n' "$dest"
