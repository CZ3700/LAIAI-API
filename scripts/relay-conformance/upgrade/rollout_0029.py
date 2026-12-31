"""One-time, guarded 0028 -> 0029 handoff for the PostgreSQL split stack.

Run from a separate, clean worktree. Never write the production env file.
See README.md for the release boundary, recovery instructions and test plan.
"""
import argparse
import fcntl
import hashlib
import json
import os
from pathlib import Path
import re
import subprocess
import sys
import tempfile
import time
from urllib.parse import urlsplit


HERE = Path(__file__).resolve().parent
ROOT = HERE.parents[2]
BASE = "9daf21e7e3b906351bcecf65c88530e811acf034"
PROJECT = "laiai-v2"
FILES = ("docker-compose.yml", "docker-compose.prod.yml", "docker-compose.roles.yml")
APP = {"core": "gateway", "core-admin": "admin", "core-worker": "worker"}
CONTAINERS = {
    "core": ("laiai-v2-core-1", "laiai-v2-core-2"),
    "core-admin": ("laiai-v2-core-admin-1",),
    "core-worker": ("laiai-v2-core-worker-1",),
    "caddy": ("laiai-caddy",),
    "postgres": ("laiai-postgres",),
    "redis": ("laiai-redis",),
}
EDGE = "laiai-caddy"
STUDIO_POSTS = ("assets/resolve-images", "prompt-optimize", "assets/persist", "relay/v1/chat/completions")
MAINTENANCE = """{$LAIAI_DOMAIN} {
    header Retry-After "60"
    header Cache-Control "no-store"
    respond "Brief maintenance. Please retry." 503
}
"""


def log(message):
    print(time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime()), message, flush=True)


def require(ok, reason):
    if not ok:
        raise RuntimeError(reason)


def run(*args, data=None, env=None, cwd=ROOT, timeout=120):
    # Command output can contain DSNs, credentials or customer data.
    label = str(args[0]) + (" " + str(args[1]) if args[0] in ("git", "docker", "bash") else "")
    child_env = {**os.environ, **(env or {})}
    if args[0] != "bash":
        child_env.pop("LAIAI_BACKUP_PASSPHRASE", None)
    try:
        result = subprocess.run(args, cwd=cwd, env=child_env,
                                input=data or b"", capture_output=True, timeout=timeout)
    except subprocess.TimeoutExpired:
        raise RuntimeError(label + " timed out") from None
    require(not result.returncode, f"{label} exited {result.returncode}")
    return result.stdout.decode().strip()


def git(path, *args):
    return run("git", *args, cwd=path)


def inspect(name):
    return json.loads(run("docker", "container", "inspect", name))[0]


def image_id(tag):
    return run("docker", "image", "inspect", "-f", "{{.Id}}", tag)


def tag(image, name):
    run("docker", "tag", image, name)
    require(image_id(name) == image_id(image), "tag mismatch")


def compose(root, project, dotenv, *args, **options):
    cmd = ["docker", "compose", "--project-name", project, "--env-file", dotenv]
    for name in FILES:
        cmd.extend(["-f", name])
    return run(*cmd, *args, cwd=root / "infra", **options)


def psql(sql, *variables):
    return run("docker", "exec", "-i", "-e", "PGOPTIONS=-cdefault_transaction_read_only=on",
               "laiai-postgres", "psql", "-XwqAt", "-U", "laiai", "-d", "laiai",
               "-v", "ON_ERROR_STOP=1", *variables, "-f", "-", data=sql)


def layout(version):
    log(f"checking PG16 layout {version}")
    psql((HERE / "pg-layout.sql").read_bytes(), "-v", f"expected={version}")
    if version == 28:
        count = psql(b"SELECT count(*) FROM pg_proc WHERE pronamespace='public'::regnamespace "
                     b"AND proname='laiai_poll_progress';")
        require(count == "0", "conflicting function")


def quiet():
    for file in ("pg-drain.sql", "pg-studio-drain.sql"):
        log("checking " + file)
        log(psql((HERE / file).read_bytes()))


def checksum(archive):
    digest = hashlib.sha256()
    with archive.open("rb") as src:
        for chunk in iter(lambda: src.read(1024 * 1024), b""):
            digest.update(chunk)
    return f"{digest.hexdigest()}  {archive.name}\n"


def role_ready(name, role, image):
    meta = inspect(name)
    require(meta["Image"] == image and meta["State"]["Health"]["Status"] == "healthy",
            f"{name} image or health mismatch")
    reply = run("docker", "exec", name, "wget", "-T", "5", "-qO-",
                "http://127.0.0.1:8080/readyz")
    ready = json.loads(reply)
    require(ready.get("role") == role and ready.get("status") == "ready",
            f"{name} wrong role or readiness")


def app_ready(images):
    for service, role in APP.items():
        for name in CONTAINERS[service]:
            role_ready(name, role, images[service])
    log("ready: gateway x2, admin, worker")


def entry(image):
    html = run("docker", "run", "--rm", "--pull=never", "--network", "none",
               "--entrypoint", "cat", image, "/srv/console/index.html")
    match = re.search(r'src="(/assets/[A-Za-z0-9_.-]+\.js)"', html)
    require(match, "missing web entry")
    return match.group(1)


def environment(meta):
    return dict(setting.split("=", 1) for setting in meta["Config"]["Env"] if "=" in setting)


def verify_db_target(dsn):
    # Reject service overrides, alternate hosts, option-based search paths and replicas.
    url = urlsplit(dsn)
    require(url.scheme in ("postgres", "postgresql") and url.hostname == "postgres"
            and url.port in (5432, None) and url.username == "laiai"
            and url.path == "/laiai" and url.query in ("", "sslmode=disable")
            and not url.fragment, "database target differs from backup and layout checks")


def check_primary():
    pg = environment(inspect("laiai-postgres"))
    require(pg.get("POSTGRES_DB") == pg.get("POSTGRES_USER") == "laiai",
            "nonstandard postgres container, review primary first")
    require(psql(b"SELECT current_schema(),current_database(),current_user,pg_is_in_recovery();")
            == "public|laiai|laiai|f", "unexpected database context")
    for service in APP:
        for name in CONTAINERS[service]:
            verify_db_target(environment(inspect(name)).get("LAIAI_DSN", ""))


def check_caddy_config(data=None):
    active = run("docker", "exec", EDGE, "wget", "-qO-", "-T", "4", "http://127.0.0.1:2019/config/")
    expected = run("docker", "exec", "-i", EDGE, "caddy", "adapt", "--adapter", "caddyfile",
                   "--config", "-" if data else "/etc/caddy/Caddyfile", data=data)
    require(json.loads(active) == json.loads(expected), "loaded Caddy config mismatch")


def check_http(name, domain, path, status, post=False):
    # Verify the actual local TLS listener with its configured host, never a cached CDN response.
    if domain == ":80":
        call = run("docker", "exec", name, "sh", "-ec",
                   'wget -T 4 -S -O /dev/null "$@" 2>&1 | grep -E "HTTP/1[.]1 [0-9]{3} " | head -1',
                   "probe", *(["--post-data={}"] if post else []), "http://127.0.0.1" + path)
        require(f"HTTP/1.1 {status} " in call, f"HTTP {path} expected {status}")
        return
    require(re.fullmatch(r"(?:https://)?[A-Za-z0-9.-]+", domain), "unsupported edge domain")
    host = domain.split("//")[-1]
    code = run("curl", "-q", "-sS", "--noproxy", "*", "--max-time", "8",
               "--resolve", f"{host}:443:127.0.0.1", "-o", "/dev/null", "-w", "%{http_code}",
               *(["--data", "{}"] if post else []), "https://" + host + path)
    require(code == str(status), f"local TLS {path} expected {status}")


def check_live_edge(expected_image, entries):
    item = inspect(EDGE)
    require(item["Image"] == expected_image and item["State"]["Running"], "wrong live edge")
    check_caddy_config()
    domain = environment(item)["LAIAI_DOMAIN"]
    for path in ("/", "/readyz", "/healthz", *entries):
        check_http(EDGE, domain, path, 200)
    for path in STUDIO_POSTS:
        check_http(EDGE, domain, "/api/v1/playground-2026/" + path, 401, post=True)
    current = inspect(EDGE)
    require(current["Id"] == item["Id"] and current["RestartCount"] == item["RestartCount"]
            and current["State"]["Running"], "unstable live edge")
    log("live origin, health, both assets and split authentication verified")


def stop_clean(name, since):
    state = inspect(name)["State"]
    require(not state["Running"] and state["ExitCode"] == 0 and not state["OOMKilled"],
            f"unclean stop {name}")
    # Inspect the shutdown markers locally. Never echo application logs.
    result = subprocess.run(["docker", "logs", "--since", since, name],
                            env={k: v for k, v in os.environ.items() if k != "LAIAI_BACKUP_PASSPHRASE"},
                            stdout=subprocess.PIPE, stderr=subprocess.STDOUT, timeout=30)
    output = result.stdout
    require(result.returncode == 0 and b"bye" in output
            and b"key usage drain incomplete" not in output and b"shutdown incomplete" not in output,
            f"shutdown evidence incomplete for {name}")


class Rollout:
    def __init__(self, live, target, archive):
        self.live = live
        self.env = live / "infra/.env"
        self.target = target
        self.archive = archive
        self.dotenv = hashlib.sha256(self.env.read_bytes()).digest()
        self.stage = "laiai-stage-" + target[:12]
        self.old = {}
        self.next = {}
        self.fallback = {}
        self.data = {}
        self.original = (live / "infra/Caddyfile").read_text()

    def dc(self, *args, **kw):
        return compose(self.live, PROJECT, self.env, *args, **kw)

    def check_app_config(self):
        # Compose interpolation can differ from both the live containers and the shell.
        spec = json.loads(self.dc("config", "--format", "json"))["services"]
        for service in APP:
            dsn = spec[service]["environment"]["LAIAI_DSN"]
            verify_db_target(dsn)
            for name in CONTAINERS[service]:
                require(environment(inspect(name))["LAIAI_DSN"] == dsn,
                        "effective database target changed")
        require(hashlib.sha256(self.env.read_bytes()).digest() == self.dotenv, "live env changed")

    def check(self):
        require(self.live != ROOT and self.env.is_file(), "missing separate live tree or env")
        require(git(self.live, "branch", "--show-current") == "main", "unexpected live branch")
        require(re.fullmatch("[0-9a-f]{40}", self.target) and self.target != BASE, "invalid target")
        for tree, revision in ((ROOT, self.target), (self.live, BASE)):
            require(git(tree, "rev-parse", "HEAD") == revision, "revision changed")
            require(not git(tree, "status", "--porcelain", "-uno"), "tracked edits")
        git(self.live, "merge-base", "--is-ancestor", BASE, self.target)
        git(self.live, "diff", "--exit-code", BASE, self.target, "--",
            *["infra/" + f for f in FILES])
        require(not git(ROOT, "ls-files", "--others", "--directory"), "candidate has untracked or ignored files")
        log("checking compose topology and service configuration")
        active = set(self.dc("ps", "--all", "--format", "{{.Name}}").splitlines())
        require(active == {n for names in CONTAINERS.values() for n in names},
                "unexpected or missing project containers")
        hashes = dict(line.split() for line in self.dc("config", "--hash=*").splitlines())
        for service, names in CONTAINERS.items():
            for name in names:
                item = inspect(name)
                labels = item["Config"]["Labels"]
                require(labels["com.docker.compose.service"] == service
                        and labels["com.docker.compose.config-hash"] == hashes[service],
                        f"{service} compose settings drift")
                require(item["State"]["Running"], f"{name} down")
                if service in ("postgres", "redis"):
                    require(item["State"]["Health"]["Status"] == "healthy", f"{service} down")
                    require(self.data.setdefault(service, item["Id"]) == item["Id"], "data service changed")
                    continue
                require(self.old.setdefault(service, item["Image"]) == item["Image"]
                        and image_id(f"{PROJECT}-{service}") == item["Image"], f"{service} image drift")
        bound = run("docker", "exec", EDGE, "sha256sum", "/etc/caddy/Caddyfile").split()[0]
        require(bound == hashlib.sha256(self.original.encode()).hexdigest(), "edge mount drift")
        meta = inspect(EDGE)
        require(meta["HostConfig"]["RestartPolicy"]["Name"] == "unless-stopped", "unexpected restart policy")
        check_caddy_config()
        check_http(EDGE, environment(meta)["LAIAI_DOMAIN"], "/readyz", 200)
        check_primary()
        self.check_app_config()
        app_ready(self.old)
        layout(28)
        quiet()
        log("preflight passed")

    def build(self):
        log("building core and web in a separate project")
        compose(ROOT, self.stage, self.env, "build", "core", "caddy", timeout=2400)

    def layer(self, suffix, recipe):
        ref = self.stage + "-" + suffix
        run("docker", "build", "--pull=false", "--network=none", "-q", "-t", ref,
            "-", data=recipe.encode(), timeout=300)
        return image_id(ref)

    def prepare(self):
        self.build()
        core = self.stage + "-core"
        web = self.stage + "-caddy"
        for service, old in self.old.items():
            tag(old, self.stage + "-prev-" + service)
        for service in APP:
            self.next[service] = image_id(core)
            # The former executable needs the new verification manifest on 0029.
            self.fallback[service] = self.layer("rescue-" + service, f"""FROM {core} AS tools
FROM {self.stage}-prev-{service}
COPY --from=tools /app/migrations/ /app/migrations/
COPY --from=tools /app/migrate /app/schema-doctor /app/entrypoint.sh /app/
""")
        self.next["caddy"] = self.layer("dual-web", f"""FROM {self.stage}-prev-caddy AS previous
FROM {web} AS current
FROM {web}
COPY --from=previous /srv/console/assets/ /srv/console/assets/
COPY --from=current /srv/console/ /srv/console/
""")
        self.entries = (entry(self.old["caddy"]), entry(self.next["caddy"]))
        require(self.entries[0] != self.entries[1], "unexpected unchanged web bundle")
        self.probe(False)
        log("staged new assets and compatible fallback")
        manifest = {"base": BASE, "target": self.target, "previous": self.old,
                    "next": self.next, "rescue": self.fallback, "data": self.data, "config": self.dotenv.hex()}
        (self.archive / "images.json").write_text(json.dumps(manifest, indent=2))

    def probe(self, split):
        # No host ports, writeable data volumes, production certificates or credentials.
        network, = inspect(EDGE)["NetworkSettings"]["Networks"]
        handle = run("docker", "run", "-d", "--pull=never", "--network", network,
                     "--mount", f"type=bind,src={ROOT}/infra/Caddyfile,dst=/etc/caddy/Caddyfile,readonly",
                     "-e", "LAIAI_DOMAIN=:80", "-e", "LAIAI_GATEWAY_UPSTREAM=core-gateway",
                     "-e", "LAIAI_ADMIN_UPSTREAM=core-admin", self.next["caddy"])
        try:
            for _ in range(12):
                try:
                    self.probe_http(handle, split)
                    break
                except RuntimeError:
                    time.sleep(1)
            else:
                raise RuntimeError("private web probe failed")
        finally:
            run("docker", "rm", "-f", "-v", handle)

    def probe_http(self, name, split):
        base = "http://127.0.0.1"
        index = run("docker", "exec", name, "wget", "-T", "3", "-qO-", base + "/")
        require(self.entries[1] in index, "wrong index")
        for path in (*self.entries, "/healthz", "/readyz"):
            run("docker", "exec", name, "wget", "-T", "4", "-qO", "/dev/null", base + path)
        if not split:
            return
        for path in STUDIO_POSTS:
            check_http(name, ":80", "/api/v1/playground-2026/" + path, 401, post=True)
        log("private edge: both bundles, health, admin and gateway auth verified")

    def backup(self, version):
        for directory in self.archive.glob(f"backup-{version}-*"):
            receipt = directory / "SHA256SUMS"
            if receipt.is_file():
                saved = list(directory.glob("laiai-*.sql.gz.enc"))
                if len(saved) == 1 and receipt.read_text() == checksum(saved[0]):
                    log(f"verified backup receipt {version}")
                    return
        require(os.environ.get("LAIAI_BACKUP_PASSPHRASE"), "backup passphrase required")
        directory = Path(tempfile.mkdtemp(prefix=f"backup-{version}-", dir=self.archive))
        variables = {"BACKUP_DIR": str(directory), "POSTGRES_CONTAINER": "laiai-postgres",
                     "POSTGRES_USER": "laiai", "POSTGRES_DB": "laiai", "RETAIN": "1",
                     "LAIAI_BACKUP_EXPECTED": str(version),
                     "POSTGRES_IMAGE": inspect("laiai-postgres")["Image"]}
        run("bash", "infra/backup.sh", env=variables, timeout=300)
        archive, = directory.glob("laiai-*.sql.gz*")
        run("bash", "infra/backup-verify.sh", archive, env=variables, timeout=300)
        require(archive.suffix == ".enc", "unencrypted release backup")
        (directory / "SHA256SUMS").write_text(checksum(archive))
        log(f"verified encrypted backup {version} via isolated restore")

    def select_apps(self, images):
        for service in APP:
            tag(images[service], f"{PROJECT}-{service}")

    def start_apps(self, images):
        self.select_apps(images)
        self.dc("up", "--detach", "--force-recreate", "--no-deps", "--no-build", "--pull", "never",
                "--scale", "core=2", "--wait", "--wait-timeout", "110", *APP,
                env={"LAIAI_MIGRATION_MODE": "verify"}, timeout=220)
        app_ready(images)
        for service, identity in self.data.items():
            require(inspect(CONTAINERS[service][0])["Id"] == identity, "data service changed")

    def stop_apps(self):
        since = run("docker", "exec", EDGE, "date", "+%s")
        self.dc("stop", "core", "core-admin", timeout=1400)
        self.dc("stop", "core-worker", timeout=140)
        for service in APP:
            for name in CONTAINERS[service]:
                stop_clean(name, since)

    def migrate(self):
        self.check_app_config()
        self.select_apps(self.next)
        log("single 0029 migrator")
        self.dc("run", "--rm", "-T", "--no-deps", "--pull", "never",
                "-e", "PGOPTIONS=-clock_timeout=3s -cstatement_timeout=60s",
                "--entrypoint", "/app/migrate", "core", "-dir", "/app/migrations")
        layout(29)

    def verify_roles(self):
        # Each main entrypoint has already checked the schema before starting.
        # Recheck in those exact containers, without unrelated Compose run jobs.
        for service in APP:
            for name in CONTAINERS[service]:
                require(environment(inspect(name))["LAIAI_MIGRATION_MODE"] == "verify",
                        "unexpected migration mode")
                run("docker", "exec", name, "/app/schema-doctor", "-read-only",
                    "-dir", "/app/migrations")
        log("read-only verification passed in each running replica")

    def fence(self):
        meta = inspect(EDGE)
        self.original_id = meta["Id"]
        self.restarts = meta["RestartCount"]
        # A hot-reload alone would revert to a serving config after an unexpected restart.
        run("docker", "update", "--restart=no", self.original_id)
        run("docker", "exec", "-i", EDGE, "caddy", "reload", "--adapter", "caddyfile",
            "--config", "-", data=MAINTENANCE.encode())
        self.fenced()

    def fenced(self):
        meta = inspect(EDGE)
        require(meta["Id"] == self.original_id and meta["RestartCount"] == self.restarts
                and meta["State"]["Running"] and meta["HostConfig"]["RestartPolicy"]["Name"] == "no",
                "maintenance edge changed")
        check_caddy_config(MAINTENANCE.encode())
        check_http(EDGE, environment(meta)["LAIAI_DOMAIN"], "/readyz", 503)

    def switch_edge(self, image):
        tag(image, PROJECT + "-caddy")
        self.dc("up", "-d", "--force-recreate", "--no-deps", "--no-build", "--pull", "never",
                "caddy", timeout=160)

    def restore_edge(self):
        try:
            run("docker", "exec", EDGE, "caddy", "reload", "--config", "/etc/caddy/Caddyfile")
            run("docker", "update", "--restart=unless-stopped", EDGE)
            check_caddy_config()
        except RuntimeError:
            self.switch_edge(self.old["caddy"])
        check_http(EDGE, environment(inspect(EDGE))["LAIAI_DOMAIN"], "/readyz", 200)
        (self.archive / "restored").touch()

    def recover(self):
        log("recovering previous application before live handoff")
        # A queue that blocked migration must not also prevent workers from resuming.
        require(not run("docker", "ps", "-q", "--filter", "label=com.docker.compose.oneoff=True",
                        "--filter", "label=com.docker.compose.project=" + PROJECT), "one-off still active")
        version = int(psql(b"SELECT count(*) FROM public.schema_migrations;"))
        require(version in (28, 29), "unexpected schema, stop for review")
        layout(version)
        self.start_apps(self.fallback if version == 29 else self.old)
        self.restore_edge()
        log(f"previous application restored, database preserved at {version}")

    def resume(self):
        live_commit = git(self.live, "rev-parse", "HEAD")
        require(live_commit in (BASE, self.target) and git(ROOT, "rev-parse", "HEAD") == self.target
                and not git(self.live, "status", "--porcelain", "-uno"), "unexpected recovery tree")
        manifest = json.loads((self.archive / "images.json").read_text())
        require(manifest["base"] == BASE and manifest["target"] == self.target
                and manifest["config"] == self.dotenv.hex(), "wrong recovery manifest or env")
        self.old, self.next = manifest["previous"], manifest["next"]
        self.data, self.fallback = manifest["data"], manifest["rescue"]
        for service in ("postgres", "redis"):
            require(inspect(CONTAINERS[service][0])["Id"] == self.data[service], "data service changed")
        if live_commit == BASE:
            require((self.archive / "fencing").is_file(), "no cutover to recover")
            if (self.archive / "restored").exists():
                log("previous application already restored")
                return
            tag(self.old["caddy"], PROJECT + "-caddy")
            if (self.archive / "stopping").is_file():
                self.recover()
            else:
                self.restore_edge()
            return
        self.forward()
        self.backup(29)

    def forward(self):
        layout(29)
        check_primary()
        app_ready(self.next)
        entries = (entry(self.old["caddy"]), entry(self.next["caddy"]))
        exists = run("docker", "ps", "-aq", "--filter", "name=^/" + EDGE + "$")
        item = inspect(EDGE) if exists else None
        if not item or item["Image"] != self.next["caddy"] or not item["State"]["Running"]:
            require(not item or item["Image"] in (self.old["caddy"], self.next["caddy"]),
                    "unrecognized edge during recovery")
            log("restoring approved new edge")
            self.switch_edge(self.next["caddy"])
        # Do not tear down a live edge when a backend is briefly unavailable.
        for attempt in range(5):
            try:
                check_live_edge(self.next["caddy"], entries)
                return
            except RuntimeError:
                if attempt == 4:
                    raise
                time.sleep(2)

    def deploy(self):
        self.prepare()
        self.check()
        stopping = False
        (self.archive / "fencing").touch(exist_ok=False)
        log("begin maintenance")
        try:
            self.fence()
            time.sleep(2)
            quiet()
            (self.archive / "stopping").touch(exist_ok=False)
            stopping = True
            self.stop_apps()
            self.fenced()
            layout(28)
            quiet()
            self.backup(28)
            self.fenced()
            self.migrate()
            self.start_apps(self.next)
            self.verify_roles()
            self.probe(True)
            layout(29)
            self.fenced()
            require(git(self.live, "rev-parse", "HEAD") == BASE
                    and not git(self.live, "status", "--porcelain", "-uno"), "live git changed")
            tag(self.next["caddy"], PROJECT + "-caddy")
            git(self.live, "merge", "--ff-only", self.target)
            require(git(self.live, "rev-parse", "HEAD") == self.target, "live FF failed")
            log("edge cutover, forward recovery from this point")
            self.switch_edge(self.next["caddy"])
            check_live_edge(self.next["caddy"], self.entries)
        except (Exception, KeyboardInterrupt):
            live_commit = git(self.live, "rev-parse", "HEAD")
            if live_commit == self.target:
                log("retrying forward handoff, keeping database and services")
                self.forward()
            elif live_commit == BASE:
                tag(self.old["caddy"], PROJECT + "-caddy")
                if stopping:
                    self.recover()
                else:
                    self.restore_edge()
                raise
            else:
                raise RuntimeError("unexpected live tree, verify before proceeding")
        log("edge switched, checking service state")
        app_ready(self.next)
        layout(29)
        self.backup(29)
        log(f"handoff complete: {self.target}. Verify public HTTPS independently.")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("live", type=Path)
    parser.add_argument("target", help="approved exact git SHA of this clean, separate worktree")
    mode = parser.add_mutually_exclusive_group()
    mode.add_argument("--apply", type=Path, metavar="NEW_PRIVATE_BACKUP_DIRECTORY")
    mode.add_argument("--resume", type=Path, metavar="PRIVATE_BACKUP_DIRECTORY")
    args = parser.parse_args()
    os.umask(0o077)
    release = Rollout(args.live.resolve(), args.target, args.apply or args.resume)
    if not release.archive:
        release.check()
        return
    require(release.archive.is_absolute(), "backup directory must be absolute")
    with (release.live / ".git" / "rollout-0029.lock").open("a") as lock:
        fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
        if args.resume:
            release.resume()
            return
        require(os.environ.get("LAIAI_BACKUP_PASSPHRASE"),
                "load the backup passphrase from the operator environment first")
        release.check()
        args.apply.mkdir(mode=0o700)
        release.deploy()


if __name__ == "__main__":
    try:
        main()
    except RuntimeError as exc:
        sys.exit(f"STOP: {exc}")
    except Exception as exc:
        sys.exit("STOP: " + type(exc).__name__)
