"""One exclusive arm at a time, with disposable PostgreSQL and Redis."""

from contextlib import ExitStack, contextmanager
import json
import gzip
import os
from pathlib import Path
import platform
import re
import shutil
import signal
import socket
import subprocess
import tempfile
import time

from build import require, write_json, fingerprint
from affinity import ISOLATED, child_placement, sample, service_masks

PG_WAL_MB = 256


def clean_env(home):
    # Never pass a user's session, credential, proxy, cloud or DB environment.
    return {
        "HOME": str(home),
        "TMPDIR": str(home),
        "XDG_CONFIG_HOME": str(home),
        "XDG_DATA_HOME": str(home),
        "PATH": "/usr/bin:/bin",
        "LANG": "C",
        "TZ": "UTC",
        "GOMAXPROCS": "2",
        "NO_PROXY": "127.0.0.1",
    }


def isolation(root, build, migrations):
    if platform.system() == "Linux":
        require(
            {name for _, name in socket.if_nameindex()} == {"lo"},
            "run in a private loopback-only network namespace",
        )
        return []
    require(platform.system() == "Darwin", "unsupported isolation host")

    def tree(p):
        return "(subpath " + json.dumps(str(p.resolve())) + ")"

    profile = (
        "(version 1)(allow default)(deny network*)"
        '(allow network-outbound (remote ip "localhost:*"))'
        '(allow network-bind (local ip "localhost:*"))'
        '(allow network-inbound (local ip "localhost:*"))'
        "(allow network-outbound (remote unix-socket " + tree(root / "sock") + "))"
        '(deny file-read-data (subpath "/Users"))'
        "(allow file-read-data " + tree(build) + tree(migrations) + tree(root) + ")"
        "(deny file-write*)(allow file-write* " + tree(root) + ' (literal "/dev/null"))'
    )
    return ["/usr/bin/sandbox-exec", "-p", profile]


def endpoint(path):
    url = path.read_text().strip()
    require(re.fullmatch(r"http://127\.0\.0\.1:[1-9][0-9]{3,4}", url), "invalid local server address")
    return url.split("//", 1)[1]


class Process:
    def __init__(self, name, cmd, cwd, env):
        self.name = name
        self.log = tempfile.TemporaryFile(dir=cwd)
        self.proc = subprocess.Popen(
            cmd,
            cwd=cwd,
            env=env,
            stdin=subprocess.DEVNULL,
            stdout=self.log,
            stderr=self.log,
            start_new_session=True,
        )

    def close(self):
        if self.proc.poll() is None:
            # Postgres handles SIGINT as fast shutdown of this private cluster.
            self.proc.send_signal(signal.SIGINT if self.name == "postgres" else signal.SIGTERM)
            try:
                self.proc.wait(timeout=10)
            except subprocess.TimeoutExpired:
                os.killpg(self.proc.pid, signal.SIGKILL)
                self.proc.wait()
        self.log.close()

    def check(self):
        if self.proc.returncode == 0:
            return
        # Deliberately exclude traces, payloads and native program output
        # from evidence. Include only a safe fixture name and failure class.
        self.log.seek(0)
        text = self.log.read(32768).decode("utf8", "replace")
        matches = re.findall(
            r"(?:r14_\w+_test\.go|\.go\.txt|\.go):[0-9]+|SQLSTATE [0-9A-Z]+|permission denied|operation not permitted|panic: [a-zA-Z ]{1,60}",
            text,
            re.I,
        )
        raise RuntimeError(f"{self.name} exit {self.proc.returncode} {matches[-5:]}")

    def ready(self, condition, timeout=30):
        end = time.monotonic() + timeout
        while time.monotonic() < end:
            if self.proc.poll() is not None:
                self.check()
                raise RuntimeError(f"{self.name} exited before readiness")
            if condition():
                return
            time.sleep(0.02)
        raise RuntimeError(f"{self.name} readiness timeout")

    def wait(self, timeout=15):
        self.proc.wait(timeout=timeout)
        self.check()


def gateway(arm, build, root, profile, migrations, memory, cpus):
    args = [build / (arm + ".test"), "-test.run=^TestReplayGateway$", "-test.timeout=24h"]
    env = {
        "R14_OWNED_ROOT": str(root),
        "R14_PROFILE": profile,
        "R14_MIGRATIONS": str(migrations),
        "GOMEMLIMIT": f"{memory}MiB",
        "GOMAXPROCS": str(cpus),
    }
    return args, env


def connected(addr):
    with socket.socket(socket.AF_UNIX if isinstance(addr, str) else socket.AF_INET) as s:
        s.settimeout(0.15)
        return s.connect_ex(addr) == 0 if not isinstance(addr, str) or Path(addr).exists() else False


def proxy_config(addr, targets):
    # Low-latency flushing for both JSON and SSE. No retry or health-check
    # selection at this layer. Admin and automatic HTTPS are always disabled.
    return """{
 admin off
 auto_https off
}
http://%s {
 bind 127.0.0.1
 reverse_proxy %s {
  lb_policy round_robin
  flush_interval -1
  transport http {
   versions 1.1
  }
 }
}
""" % (addr, " ".join(targets))


def preserve_record(src, dst, compress):
    # This runs after the client, upstream and gateway have all sealed the
    # window. Compression must not compete with any measurement traffic.
    if compress:
        with (
            src.open("rb") as source,
            gzip.GzipFile(str(dst) + ".gz", "wb", compresslevel=1, mtime=0) as target,
        ):
            shutil.copyfileobj(source, target)
    else:
        shutil.copyfile(src, dst)
    src.unlink()


class Session:
    def __init__(self, arm, root, nodes, services, compress, pinned, isolated=False):
        self.arm = arm
        self.root = root
        self.nodes = nodes
        self.services = services
        self.compress = compress
        self.pinned = pinned
        self.sequence = 0
        self.isolated = isolated

    def execute(self, block, out):
        out.mkdir(parents=True, mode=0o700)
        root, i = self.root, self.sequence
        before = sample(self.services) if self.pinned else None
        if self.isolated:
            groups = dict(controller=os.stat("/proc/self/ns/cgroup").st_ino,
                          before=[node.resources() for _, node in self.nodes])
        opened = time.monotonic_ns()
        write_json(root / f"plan-{i}.json", block)
        result = root / f"window-{i}.json"
        timeout = 120 + (block["warm_ns"] + block["inject_ns"] + 2 * block["drain_ns"]) / 1e9
        deadline = time.monotonic() + timeout
        while not result.is_file():
            for proc in self.services:
                if proc.proc.poll() is not None:
                    proc.check()
                    raise RuntimeError(f"{proc.name} exited during measurement")
            require(time.monotonic() < deadline, "window watchdog expired")
            time.sleep(0.05)
        window = json.loads(result.read_bytes())
        upstream = json.loads((root / f"captured-{i}").read_bytes())
        require(fingerprint(block) == upstream == window["workload_id"], "load signature mismatch")
        window.update(
            sequence=i,
            arm=self.arm,
            origin_workload_id=upstream,
            open_ns=opened,
            closed_ns=time.monotonic_ns(),
            processes=[p.proc.pid for p in self.services],
        )
        if self.pinned:
            window["affinity"] = dict(before=before, after=sample(self.services))
        if self.isolated:
            groups["after"] = [node.resources() for _, node in self.nodes]
            window["cgroups"] = groups
        write_json(out / "window.json", window)

        for folder, _ in self.nodes:
            preserve_record(folder / f"observations-{i}.jsonl", out / (folder.name + ".jsonl"), self.compress)
        for name in ("client", "upstream", "warm"):
            if name != "warm" or block["warm"]:
                preserve_record(root / f"{name}-{i}.jsonl", out / (name + ".jsonl"), self.compress)
        (root / f"plan-{i}.json").unlink()
        self.sequence += 1


@contextmanager
def launch(arm, args, info):
    with tempfile.TemporaryDirectory(prefix="r14-", dir="/tmp") as temp, ExitStack() as stack:
        root = Path(temp).resolve()
        sock = root / "sock"
        sock.mkdir(mode=0o700)
        db = root / "pg"
        subprocess.run(
            [
                args.pg_bin / "initdb",
                "-D",
                db,
                "-U",
                "r14",
                "--auth-local=trust",
                "--auth-host=reject",
                "--no-locale",
                "--encoding=UTF8",
                "--no-sync",
            ],
            check=True,
            cwd=root,
            env=clean_env(root),
            stdout=subprocess.DEVNULL,
            timeout=30,
        )

        masks = iter(service_masks(args.cpu_partition, args.nodes)) if args.cpu_partition else None

        def start(name, cmd, cwd=root, extra=None):
            env = clean_env(cwd)
            env.update(extra or {})
            with child_placement(next(masks) if masks else None):
                proc = Process(name, cmd, cwd, env)
                stack.callback(proc.close)
            return proc

        pg = start(
            "postgres",
            [
                args.pg_bin / "postgres",
                "-D",
                db,
                "-k",
                sock,
                "-p",
                "55432",
                "-c",
                "listen_addresses=",
                "-c",
                "max_connections=160",
                "-c",
                f"max_wal_size={PG_WAL_MB}MB",
                "-c",
                "log_min_error_statement=panic",
                "-c",
                "log_statement=none",
            ],
        )
        pg.ready(
            lambda: (
                (db / "postmaster.pid").exists()
                and (db / "postmaster.pid").read_text().rstrip().endswith("ready")
            )
        )
        redis = start(
            "redis",
            [
                args.redis,
                "--port",
                "0",
                "--unixsocket",
                sock / "redis.sock",
                "--unixsocketperm",
                "700",
                "--daemonize",
                "no",
                "--save",
                "",
                "--appendonly",
                "no",
                "--dir",
                root,
            ],
        )
        redis.ready(lambda: connected(str(sock / "redis.sock")))
        migrations = Path(info["roots"][arm]) / "migrations"
        prefix = isolation(root, args.build, migrations if arm != "new_api" else root)
        origin = start(
            "origin",
            [
                *prefix,
                args.build / "driver",
                "-mode=origin",
                "-d-cap",
                str(args.d_cap),
                "-delay",
                f"{args.base_ms}ms",
            ],
        )
        origin.ready((root / "upstreams.json").is_file)
        nodes, targets = [], []
        for i in range(1, args.nodes + 1):
            folder = root / f"node{i}"
            folder.mkdir(mode=0o700)
            if args.cpu_partition == ISOLATED:
                from gateway_node import GatewayNode

                next(masks)  # The node's own cgroup sets its CPU mask.
                proc = GatewayNode(arm, args.nodes, i, root, args.profile)
                stack.callback(proc.close)
            else:
                cmd, extra = gateway(
                    arm, args.build, root, args.profile, migrations,
                    args.memory_mib // args.nodes, args.cpu // args.nodes,
                )
                proc = start(arm, [*prefix, *cmd], cwd=folder, extra=extra)
            proc.ready(lambda: (folder / "ready").is_file() and (folder / "ready").stat().st_size > 0)
            nodes.append((folder, proc))
            targets.append(endpoint(folder / "ready"))
        with socket.socket() as temp_socket:
            temp_socket.bind(("127.0.0.1", 0))
            address = temp_socket.getsockname()
        addr = "%s:%d" % address
        (root / "Caddyfile").write_text(proxy_config(addr, targets))
        # Caddy can reside outside the build directory.
        caddy = start(
            "Caddy",
            [
                *isolation(root, args.caddy.parent, root),
                args.caddy,
                "run",
                "--config",
                "Caddyfile",
                "--adapter",
                "caddyfile",
            ],
        )
        caddy.ready(lambda: connected(address))
        drive = start(
            "driver",
            [
                *prefix,
                args.build / "driver",
                "-mode=drive",
                "-gateway",
                "http://" + addr,
                "-limit",
                str(args.limit),
                "-nodes",
                str(args.nodes),
                "-fixed=" + str(args.mode == "study").lower(),
            ],
            extra={"GOMAXPROCS": "2" if args.cpu_partition else "4"},
        )
        services = [pg, redis, origin, *[p for _, p in nodes], caddy, drive]
        yield Session(arm, root, nodes, services, args.compress, masks is not None, args.cpu_partition == ISOLATED)
        (root / "stop").touch()
        for folder, process in nodes:
            (folder / "stop").touch()
        drive.wait()
        origin.wait()
        for folder, process in nodes:
            process.wait(30)
        for service in (pg, redis, caddy):
            require(service.proc.poll() is None, f"{service.name} exited during measurement")
