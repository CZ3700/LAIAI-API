"""Fixed entry for an approved web-only fast-forward on the split Compose stack.

The SSH launcher fetches origin/main, holds the release lock and pipes this file
to python3 -IB -. No shell commands, paths, project names or SQL are accepted.
"""
import fcntl
import hashlib
import importlib.util
import json
import os
from pathlib import Path
import re
import subprocess
import sys
import tempfile
import time

UPGRADE = "scripts/relay-conformance/upgrade/"
ENTRY = UPGRADE + "production.py"
TEST = UPGRADE + "test_production.py"


def require(condition, reason):
    if not condition:
        raise RuntimeError(reason)


def validate_request(mode, target):
    require(mode in ("check", "apply", "recover") and re.fullmatch("[a-f0-9]{40}", target),
            "expected check, apply or recover with one full commit")


def web_only(files):
    require(any(name.startswith("web-react/src/") for name in files), "no UI changes")
    require(all(name.startswith(("web-react/src/", "docs/ui-release/")) or name in (ENTRY, TEST)
                for name in files), "non-UI changes require a separate release")


def verify_assets(old, current, rescue):
    require(old and old.items() < current.items(), "old assets missing, changed or no new assets")
    require(current == rescue, "recovery image must retain both generations")


def command(*args):
    # Keep git output, repository locations and private configuration off SSH.
    result = subprocess.run(args, capture_output=True, timeout=90)
    require(not result.returncode, "source verification or extraction failed")
    return result.stdout


def stage_source(target, path):
    require(command("git", "rev-parse", "refs/remotes/origin/main").strip() == target.encode(),
            "expected exact origin/main")
    command("git", "merge-base", "--is-ancestor", "HEAD", target)
    archive = path / "source.tar"
    command("git", "archive", "--format=tar", "-o", archive, target, "--",
            "web-react", ".dockerignore", "infra", UPGRADE + "rollout_0029.py")
    command("tar", "-xf", archive, "-C", path)
    archive.unlink()
    # Load the approved helper from the immutable candidate, not the live checkout.
    spec = importlib.util.spec_from_file_location("rollout_0029", path / UPGRADE / "rollout_0029.py")
    tools = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(tools)
    return tools


class WebRelease:
    def __init__(self, live, target, tools):
        self.live = live
        self.target = target
        self.r = tools
        self.record = live / ".git" / ("web-" + target + ".json")
        self.op = tools.Rollout(live, target, None)

    def read(self):
        if not self.record.exists():
            return None
        saved = json.loads(self.record.read_bytes())
        require(saved["target"] == self.target, "release record mismatch")
        return saved

    def save(self, state, phase):
        state["phase"] = phase
        with tempfile.NamedTemporaryFile(dir=self.record.parent, delete=False) as temp:
            temp.write(json.dumps(state, sort_keys=True).encode())
            temp.flush()
            os.fsync(temp.fileno())
        os.replace(temp.name, self.record)
        directory = os.open(self.record.parent, os.O_RDONLY)
        try:
            os.fsync(directory)
        finally:
            os.close(directory)

    def revision(self):
        git = self.r.git
        require(git(self.live, "branch", "--show-current") == "main", "wrong branch")
        require(git(self.live, "rev-parse", "origin/main") == self.target, "origin/main changed")
        require(not git(self.live, "status", "--porcelain", "-uno"), "tracked changes")
        return git(self.live, "rev-parse", "HEAD")

    def advance(self, base):
        head = self.revision()
        require(head in (base, self.target), "checkout changed during switch")
        if head != self.target:
            self.r.git(self.live, "merge", "--no-overwrite-ignore", "--ff-only", self.target)
        require(self.revision() == self.target, "fast-forward failed")

    def compose_hashes(self):
        # Match rollout_0029.start_apps. Only the read-only Compose config
        # command needs the override. Never reconfigure the running roles.
        output = self.op.dc("config", "--hash=*", env={"LAIAI_MIGRATION_MODE": "verify"})
        return dict(row.split() for row in output.splitlines())

    def env_digest(self):
        return hashlib.sha256(self.op.env.read_bytes()).hexdigest()

    def stack(self):
        # No database queries, service environment dumps, migrations or restarts.
        r = self.r
        active = set(self.op.dc("ps", "--all", "--format", "{{.Name}}").splitlines())
        require(active == {n for names in r.CONTAINERS.values() for n in names}, "unexpected topology")
        hashes = self.compose_hashes()
        ids, apps = {}, {}
        for service, names in r.CONTAINERS.items():
            if service == "caddy":
                continue
            for name in names:
                item = r.inspect(name)
                require(item["Config"]["Labels"]["com.docker.compose.config-hash"] == hashes[service],
                        f"{service} configuration drift")
                require(item["State"]["Running"] and item["State"]["Health"]["Status"] == "healthy",
                        "unhealthy dependency")
                ids[name] = item["Id"] + ":" + item["State"]["StartedAt"]
                if service in r.APP:
                    require(r.environment(item).get("LAIAI_MIGRATION_MODE") == "verify",
                            f"{service} migration mode drift")
                    require(apps.setdefault(service, item["Image"]) == item["Image"], "mixed replicas")
        r.app_ready(apps)
        return {"instances": ids, "config": hashes, "env": self.env_digest()}

    def edge(self):
        r = self.r
        found = r.run("docker", "ps", "-aq", "--filter", "name=^/" + r.EDGE + "$")
        if not found:
            return None
        item = r.inspect(r.EDGE)
        labels = item["Config"]["Labels"]
        require(labels.get("com.docker.compose.project") == r.PROJECT
                and labels.get("com.docker.compose.service") == "caddy", "unknown edge")
        return item["Image"]

    def confirm(self, image, entries):
        r = self.r
        item = r.inspect(r.EDGE)
        require(item["Image"] == image == r.image_id(r.PROJECT + "-caddy"), "unexpected edge image")
        require(item["State"]["Running"] and item["HostConfig"]["RestartPolicy"]["Name"] == "unless-stopped",
                "edge state mismatch")
        labels = item["Config"]["Labels"]
        hashes = self.compose_hashes()
        require(labels["com.docker.compose.config-hash"] == hashes["caddy"], "edge configuration drift")
        expected = hashlib.sha256((self.live / "infra/Caddyfile").read_bytes()).hexdigest()
        bound = r.run("docker", "exec", r.EDGE, "sha256sum", "/etc/caddy/Caddyfile").split()[0]
        require(expected == bound, "unexpected Caddyfile mount")
        r.check_caddy_config()
        domain = r.environment(item)["LAIAI_DOMAIN"]
        index = r.run("docker", "exec", r.EDGE, "cat", "/srv/console/index.html")
        require(entries[0] in index, "unexpected entry script")
        for path in ("/", "/home/models", "/docs", "/healthz", "/readyz", *entries):
            r.check_http(r.EDGE, domain, path, 200)
        after = r.inspect(r.EDGE)
        require(after["Id"] == item["Id"] and after["State"]["Running"]
                and after["RestartCount"] == item["RestartCount"], "unstable edge")

    def assets(self, image):
        files = self.r.run("docker", "run", "--rm", "--pull=never", "--network=none",
                           "--entrypoint", "sh", image, "-ec",
                           "cd /srv/console/assets && find . -type f -exec sha256sum {} +")
        return {name: digest for digest, name in (row.split(None, 1) for row in files.splitlines())}

    def prepare(self, base):
        r, op = self.r, self.op
        changed = command("git", "diff", "--no-renames", "--name-only", "-z", base, self.target)
        web_only(changed.decode().rstrip("\0").split("\0"))
        stack = self.stack()
        old = self.edge()
        require(old, "no live edge")
        previous = r.entry(old)
        self.confirm(old, [previous])

        # Reuse the exact live Caddy runtime. COPY only overlays the new dist.
        # The rescue keeps the old index and adds all new lazy-loaded modules.
        before = op.stage + "-previous"
        candidate = op.stage + "-caddy"
        r.tag(old, before)
        r.compose(r.ROOT, op.stage, op.env, "build", "--build-arg", "CADDY_IMAGE=" + before,
                  "caddy", timeout=1800)
        new = r.image_id(candidate)
        rescue = op.layer("rescue", f"""FROM {candidate} AS current
FROM {before}
COPY --from=current /srv/console/assets/ /srv/console/assets/
""")
        entries = [previous, r.entry(new)]
        require(entries[0] != entries[1] and r.entry(rescue) == previous, "incompatible web entries")
        verify_assets(self.assets(old), self.assets(new), self.assets(rescue))
        for image, pair in ((new, entries), (rescue, entries[::-1])):
            op.next["caddy"], op.entries = image, pair
            op.probe(False)
        require(self.revision() == base and self.stack() == stack, "stack changed during build")
        self.confirm(old, [previous])
        self.save({"target": self.target, "base": base, "old": old, "new": new, "rescue": rescue,
                   "entries": entries, "stack": stack}, "ready")

    def switch(self, image):
        self.op.switch_edge(image)

    def verify_switch(self, state, restore=False):
        image = state["rescue" if restore else "new"]
        entries = state["entries"] if restore else state["entries"][::-1]
        for attempt in range(6):
            try:
                self.confirm(image, entries)
                break
            except RuntimeError:
                if attempt == 5:
                    raise
                time.sleep(1)
        require(self.stack() == state["stack"], "service state changed")

    def restore(self, state):
        require(state["phase"] in ("switching", "active", "restored"), "nothing to recover")
        # A missing edge can be rebuilt, but never with an unrelated Compose file or env.
        require(self.revision() in (state["base"], self.target), "checkout drift before recovery")
        require(self.env_digest() == state["stack"]["env"]
                and self.compose_hashes() == state["stack"]["config"], "configuration drift before recovery")
        current = self.edge()
        require(current in (None, state["old"], state["new"], state["rescue"]), "unknown edge image")
        restored = current == state["rescue"] and state["phase"] == "restored"
        if not restored or not self.r.inspect(self.r.EDGE)["State"]["Running"]:
            self.save(state, "switching")
            self.switch(state["rescue"])
        self.verify_switch(state, restore=True)
        self.save(state, "restored")

    def check_prepared(self, state):
        require(state["phase"] in ("active", "ready", "restored"), "recover interrupted release first")
        require(self.stack() == state["stack"], "preflight no longer matches services")
        image = state[{"ready": "old", "restored": "rescue", "active": "new"}[state["phase"]]]
        require(self.edge() == image, "preflight no longer matches live image")
        entries = state["entries"]
        if state["phase"] == "ready":
            entries = entries[:1]
        elif state["phase"] == "active":
            entries = entries[::-1]
        self.confirm(image, entries)

    def deploy(self, state):
        # Both images must still exist before taking the first live step.
        for image in (state["new"], state["rescue"]):
            require(self.r.image_id(image) == image, "prepared image unavailable")
        self.save(state, "switching")
        try:
            self.switch(state["new"])
            self.verify_switch(state)
            self.advance(state["base"])
            self.save(state, "active")
        except Exception:
            self.restore(state)
            raise

    def execute(self, mode):
        state = self.read()
        head = self.revision()
        if mode == "check" and (not state or state["phase"] == "ready"):
            require(head != self.target, "no earlier live revision")
            self.prepare(head)
            state = self.read()
        else:
            require(state and head in (state["base"], self.target), "missing or stale preflight")
            if mode == "recover":
                self.restore(state)
            else:
                self.check_prepared(state)
                if mode == "apply" and state["phase"] != "active":
                    self.deploy(state)
        serving = self.target if state["phase"] == "active" else state["base"]
        self.r.log(f"web {state['phase']} target={self.target} serving={serving} entries={state['entries']}")


def main():
    require(len(sys.argv) == 3, "expected mode and commit")
    mode, target = sys.argv[1:]
    validate_request(mode, target)
    os.umask(0o077)
    live = Path.cwd()
    with (live / ".git" / "web-release.lock").open("a") as lock:
        fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
        with tempfile.TemporaryDirectory(prefix=".web-stage-", dir=live.parent) as folder:
            tools = stage_source(target, Path(folder))
            WebRelease(live, target, tools).execute(mode)


if __name__ == "__main__":
    try:
        main()
    except RuntimeError as error:
        sys.exit("web release stopped: " + str(error))
    except Exception as error:
        sys.exit("web release stopped: " + type(error).__name__)
