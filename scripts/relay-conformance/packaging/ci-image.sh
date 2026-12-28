#!/usr/bin/env bash
# Manual check on a fresh GitHub-hosted Linux VM. Never push or export an image.
set -euo pipefail
[[ "$#" == 0 && "$GITHUB_ACTIONS" == true && "$(uname -sm)" == "Linux x86_64" ]]
cd "$(git rev-parse --show-toplevel)"
[[ "$(git rev-parse HEAD)" == "$GITHUB_SHA" ]]
git diff --quiet HEAD
sh scripts/check-go-toolchain.sh
printf 'Source commit %s compiler %s\n' "$GITHUB_SHA" "$(go env GOVERSION)"
out=$(mktemp -d "$RUNNER_TEMP/image-verify.XXXXXXXX")
trap 'rm -rf -- "$out"' EXIT

# Independent compiler and module resolution, with the release build flags.
(
    cd core
    export GOWORK=off GOOS=linux GOARCH=amd64 CGO_ENABLED=0 GOFLAGS=-mod=readonly
    for name in core adapter-worker migrate schema-doctor smoke; do
        go build -tags=sonic -trimpath -buildvcs=false -ldflags="-s -w" -o "$out/$name" "./cmd/$name"
    done
    go test -c -tags=sonic,packagedworker -trimpath -o "$out/adapterhost.test" ./internal/adapterhost
)
(cd "$out" && sha256sum core adapter-worker migrate schema-doctor smoke > SHA256SUMS)
sha256sum infra/entrypoint.sh migrations/*.sql migrations/versions.txt | sed 's|  infra/|  |' >"$out/runtime.sha256"
chmod 0444 "$out/SHA256SUMS" "$out/runtime.sha256"
chmod 0555 "$out/adapterhost.test"
cat "$out/SHA256SUMS"
sha256sum "$out/runtime.sha256"
git diff --quiet HEAD

# Pin the resolved runtime image for this build, and log the fixtures by ID.
compiler=$(sed -n 's/^ARG GO_IMAGE=//p' infra/core.Dockerfile)
runtime=$(sed -n 's/^ARG ALPINE_IMAGE=//p' infra/core.Dockerfile)
[[ "$compiler" =~ ^docker.io/library/golang@sha256:[0-9a-f]{64}$ ]]
[[ "$runtime" =~ ^alpine:[0-9]+\.[0-9]+$ ]]
for base in "$runtime" "$compiler" postgres:16-alpine redis:7-alpine caddy:2-alpine; do
    docker pull --platform linux/amd64 "$base"
    docker image inspect --format 'Base {{.Id}} {{.Architecture}} {{json .RepoDigests}}' "$base"
done
alpine=$(docker image inspect --format '{{index .RepoDigests 0}}' "$runtime")
[[ "$alpine" =~ ^(docker.io/library/)?alpine@sha256:[0-9a-f]{64}$ ]]
docker build --progress=plain --platform linux/amd64 --iidfile "$out/image" \
    --build-arg "ALPINE_IMAGE=$alpine" --file infra/core.Dockerfile .
image=$(cat "$out/image")
[[ "$image" =~ ^sha256:[0-9a-f]{64}$ ]]
printf 'Local image %s\n' "$image"
docker run --pull=never --rm --network none --read-only --cap-drop ALL \
    --security-opt no-new-privileges --entrypoint sh \
    --mount "type=bind,source=$out/runtime.sha256,target=/expected,readonly" "$image" -ec '
    test "$(id -u)" = 10001
    cd /app
    test "$(find migrations -type f | wc -l)" -eq "$(($(wc -l </expected) - 1))"
    sha256sum -c /expected
'
bash scripts/relay-conformance/packaging/image.sh --isolated-linux "$image" "$out"
