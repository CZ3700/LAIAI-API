"""Inspect the staged binaries and expand Compose offline with synthetic inputs."""

import json
import os
from pathlib import Path
import re
import shutil
import subprocess
import tempfile


INFRA = Path(__file__).resolve().parents[3] / "infra"
VALUES = {
    "LAIAI_PROTOCOL_PROBE": "loopback",
    "LAIAI_PROTOCOL_DISABLED": "prewarm,multiplex",
    "LAIAI_VENDOR_INGRESS": "doubao,vidu",
    "LAIAI_AFFINITY_RULES_JSON": '[{"path":"/v1/chat/completions","model":"team-chat",'
                                '"header":"X-Session-ID","ttl_seconds":300,"strict":true}]',
    "LAIAI_RELAY_MAX_DISPATCHES": "2",
    "LAIAI_RELAY_TELEMETRY": "private",
    "LAIAI_ADAPTIVE_MODE": "off",
    "LAIAI_ADMISSION_JSON": '{"shared":true,"total":16,"org":4}',
    "LAIAI_RATE_POLICY_JSON": '{"count_rpm":10,"strict_tpm":true}',
    "LAIAI_MEDIA_HOSTS": '[{"model":"demo","vendor":"doubao","operations":["image_edit"]}]',
    "LAIAI_ADAPTER_PUBLIC_KEYS": '{"test":"AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="}',
    "LAIAI_ADAPTER_GRANTS": '{"1":["trial"]}',
    "LAIAI_ADAPTER_WORKER": "/app/adapter-worker",
    "LAIAI_ADAPTER_WORKER_SHA256": "a" * 64,
}


def require(ok, reason):
    if not ok:
        raise ValueError(reason)


def image(source):
    build, runtime = source.split("FROM $" + "{ALPINE_IMAGE}")
    require("go build -tags=sonic -trimpath -buildvcs=false -ldflags=\"-s -w\" "
            "-o /out/adapter-worker ./cmd/adapter-worker" in build, "worker build missing")
    require(any(line.startswith("COPY --from=builder ") and line.endswith(" /app/") and
                "/out/adapter-worker" in line.split() for line in runtime.splitlines()),
            "worker not packaged")
    require("chmod 0555 /app/adapter-worker" in runtime and "\nUSER laiai\n" in runtime,
            "worker permissions or unprivileged runtime missing")
    require("LAIAI_ADAPTER_" not in source, "the image must not enable extensions")


def expand(folder, roles, overlay, supplied, *, pool_file=None):
    files = ["docker-compose.yml"]
    if roles:
        files.append("docker-compose.roles.yml")
    if overlay:
        files.append("docker-compose.kernel.yml")
        if roles:
            files.append("docker-compose.roles-kernel.yml")
    # Homebrew can install Compose as a standalone CLI. Do not inherit the
    # user's Docker config just to discover its plugin search path.
    compose = ["docker-compose"] if shutil.which("docker-compose") else ["docker", "compose"]
    command = [*compose, "--project-name", "relay-config-check",
               "--env-file", str(folder / "empty.env")]
    for file in files:
        command.extend(["-f", str(INFRA / file)])
    if pool_file is not None:
        command.extend(["-f", str(pool_file)])
    command.extend(["config", "--format", "json"])
    env = dict(PATH=os.environ["PATH"], HOME=str(folder), DOCKER_HOST="unix://" + str(folder / "absent"),
               POSTGRES_PASSWORD="fixture", REDIS_PASSWORD="fixture",
               LAIAI_AUTH_SECRET="configuration-check-never-used-01", **supplied)
    return json.loads(subprocess.check_output(command, env=env, cwd=folder))


def compare(baseline, rendered, roles, supplied):
    targets = ["core", "core-admin", "core-worker"] if roles else ["core"]
    for name in targets:
        env = rendered["services"][name]["environment"]
        for key in VALUES:
            require(key in env and env.pop(key) == supplied.get(key, ""), f"{name} did not preserve {key}")
    require(baseline == rendered, "kernel override changed an unrelated deployment setting")


def migration_mode(compose, roles, expected):
    """All application processes must use the same entrypoint policy."""
    targets = {"core", "core-admin", "core-worker"} if roles else {"core"}
    services = compose["services"]
    require(targets.issubset(services), "missing application role")
    for name, service in services.items():
        env = service.get("environment") or {}
        if name in targets:
            require(env.get("LAIAI_MIGRATION_MODE") == expected, f"{name} dropped migration policy")
        else:
            require("LAIAI_MIGRATION_MODE" not in env, f"migration policy leaked to {name}")


def fixture(digest):
    """Return just the new settings from a synthetic split-role expansion."""
    require(re.fullmatch("[a-f0-9]{64}", digest), "invalid worker digest")
    values = {**VALUES, "LAIAI_ADAPTER_WORKER_SHA256": digest}
    with tempfile.TemporaryDirectory() as tmp:
        folder = Path(tmp)
        (folder / "empty.env").touch()
        service = expand(folder, True, True, values)["services"]
        settings = {key: service["core"]["environment"][key] for key in values}
        for role in ("core", "core-admin", "core-worker"):
            env = service[role]["environment"]
            require(all(env.get(k) == v for k, v in values.items()), f"mismatched {role}")
        return "\n".join(f"{k}={v}" for k, v in settings.items())


def check_pool_overlays(folder, roles):
    """Expand synthetic pool limits last, both with and without kernel options."""
    import primary_pool

    pools = {"all": dict(peak=1, open=31, idle=9, completion_reserve=True)}
    if roles:
        pools = {
            "gateway": dict(peak=2, open=32, idle=12, completion_reserve=True),
            "admin": dict(peak=1, open=9, idle=0, completion_reserve=False),
            "worker": dict(peak=1, open=8, idle=3, completion_reserve=False),
        }
    plan = dict(server=dict(max_connections=100, superuser_reserved_connections=3, reserved_connections=2),
                other=8, margin=6, pools=pools)
    _, overlay = primary_pool.evaluate(plan)
    path = folder / "pools.json"
    path.write_text(json.dumps(overlay), encoding="utf-8")
    for kernel in (False, True):
        before = expand(folder, roles, kernel, VALUES)
        after = expand(folder, roles, kernel, VALUES, pool_file=path)
        for name, change in overlay["services"].items():
            env = after["services"][name]["environment"]
            for key, value in change["environment"].items():
                require(env.pop(key, None) == value, f"{name} did not preserve {key}")
        require(before == after, "pool overlay changed unrelated deployment settings")


def main():
    image((INFRA / "core.Dockerfile").read_text())
    with tempfile.TemporaryDirectory() as tmp:
        folder = Path(tmp)
        (folder / "empty.env").touch()
        for roles in (False, True):
            normal = expand(folder, roles, False, {})
            migration_mode(normal, roles, "auto")
            require(expand(folder, roles, False, VALUES) == normal, "implicit kernel configuration")
            for supplied in ({}, VALUES):
                compare(normal, expand(folder, roles, True, supplied), roles, supplied)
            # Explicit empty and unknown values must reach the entrypoint,
            # which rejects them without ever starting the migrator.
            for mode in ("verify", "auto", "", "verfy"):
                override = {"LAIAI_MIGRATION_MODE": mode}
                plain = expand(folder, roles, False, override)
                migration_mode(plain, roles, mode)
                rendered = expand(folder, roles, True, {**VALUES, **override})
                compare(plain, rendered, roles, VALUES)
            check_pool_overlays(folder, roles)
    print("Checked worker recipe and 24 offline Compose expansions")
    print("Checked 8 primary pool Compose expansions")


if __name__ == "__main__":
    main()
