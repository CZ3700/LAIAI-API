"""One fixed replay gateway in its own private cgroup v2 container.

Only the controlled loopback test guest is supported. The launcher and
gateway share a cgroup. The controller uses its own cgroup, a shared PID
namespace and a private Unix socket, with no container engine access.
"""

import argparse
import json
import os
from pathlib import Path
import re
import select
import socket
import subprocess

from build import ARMS, require
from cluster import Process, clean_env, gateway

SOURCES = {"candidate": "/candidate", "laiai_base": "/baseline", "new_api": "/new_api"}


def address(arm, nodes, slot):
    require(arm in ARMS and nodes in (1, 2) and 1 <= slot <= nodes, "invalid gateway slot")
    return f"/tmp/r14-{arm}-{nodes}-{slot}.sock"


def snapshot(pid):
    root = Path("/sys/fs/cgroup")

    def stat(name):
        return {key: int(value) for key, value in (line.split() for line in (root / name).read_text().splitlines())}

    quota, period = map(int, (root / "cpu.max").read_text().split())
    cpu, memory = stat("cpu.stat"), stat("memory.events")
    return dict(
        namespace=os.stat("/proc/self/ns/cgroup").st_ino,
        pid=pid, worker=os.getpid(), members=sorted(map(int, (root / "cgroup.procs").read_text().split())),
        quota_us=quota, period_us=period, memory_bytes=int((root / "memory.max").read_text()),
        swap_bytes=int((root / "memory.swap.max").read_text()),
        oom=memory["oom"], oom_kill=memory["oom_kill"],
        usage_us=cpu["usage_usec"], throttled=cpu["nr_throttled"],
        rss_cache_bytes=int((root / "memory.current").read_text()),
    )


def parse_request(data):
    # Accept only a fixture directory name and one of two profiles. No
    # executable, environment, PID or mount path comes from the controller.
    match = re.fullmatch(rb"(r14-[a-z0-9_]{8}) (default|tuned)", data)
    require(match, "invalid gateway request")
    return Path("/tmp") / match[1].decode(), match[2].decode()


def serve(conn, arm, nodes, slot):
    conn.settimeout(10)
    root, profile = parse_request(conn.recv(128))
    folder = root / f"node{slot}"
    require(folder.is_dir() and folder.resolve() == folder and not any(folder.iterdir()), "unexpected gateway folder")
    cmd, extra = gateway(arm, Path("/build"), root, profile, Path(SOURCES[arm]) / "migrations",
                         2048 // nodes, 2 // nodes)
    child = Process(arm, cmd, folder, {**clean_env(folder), **extra})
    try:
        conn.sendall(str(child.proc.pid).encode())
        while child.proc.poll() is None:
            if not select.select([conn], [], [], 0.25)[0]:
                continue
            request = conn.recv(8)
            if not request:
                return
            require(request == b"sample", "unknown gateway command")
            conn.sendall(json.dumps(snapshot(child.proc.pid)).encode())
        conn.sendall(str(child.proc.returncode).encode())
    finally:
        child.close()


class GatewayNode(Process):
    """Expose the real gateway PID and propagate exits to the normal run loop."""

    def __init__(self, arm, nodes, slot, root, profile):
        self.name = arm
        self.returncode = None
        self.channel = socket.socket(socket.AF_UNIX, socket.SOCK_SEQPACKET)
        try:
            self.channel.settimeout(10)
            self.channel.connect(address(arm, nodes, slot))
            self.channel.sendall(f"{root.name} {profile}".encode())
            self.pid = int(self.channel.recv(32))
            require(self.pid > 1, "missing gateway pid")
        except BaseException:
            self.close()
            raise

    @property
    def proc(self):
        return self

    def resources(self):
        self.channel.sendall(b"sample")
        result = json.loads(self.channel.recv(4096))
        require(isinstance(result, dict) and result["pid"] == self.pid, "incorrect gateway pid")
        return result

    def poll(self):
        if self.returncode is None and select.select([self.channel], [], [], 0)[0]:
            self.returncode = int(self.channel.recv(32))
        return self.returncode

    def check(self):
        require(self.returncode == 0, f"{self.name} gateway exit {self.returncode}")

    def wait(self, timeout=15):
        if self.poll() is None:
            if not select.select([self.channel], [], [], timeout)[0]:
                raise subprocess.TimeoutExpired(self.name, timeout)
            self.poll()
        self.check()

    def close(self):
        # EOF requests cancellation. Only the worker signals its own child.
        self.channel.close()


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("arm", choices=ARMS)
    parser.add_argument("nodes", type=int, choices=(1, 2))
    parser.add_argument("slot", type=int, choices=(1, 2))
    args = parser.parse_args()
    endpoint = address(args.arm, args.nodes, args.slot)
    require(os.getuid() != 0 and {name for _, name in socket.if_nameindex()} == {"lo"}, "isolated guest required")
    require(Path("/sys/fs/cgroup/cgroup.procs").read_text().split() == [str(os.getpid())],
            "dedicated gateway cgroup required")
    os.umask(0o077)
    with socket.socket(socket.AF_UNIX, socket.SOCK_SEQPACKET) as server:
        server.bind(endpoint)
        server.listen(1)
        while True:
            conn, _ = server.accept()
            with conn:
                serve(conn, args.arm, args.nodes, args.slot)


if __name__ == "__main__":
    main()
