#!/usr/bin/env python3
"""Run or re-evaluate a pinned, synthetic cross-gateway media comparison."""
import argparse
from collections import deque
from contextlib import ExitStack, contextmanager
import csv
import io
import json
import os
from pathlib import Path
import platform
import re
import select
import shutil
import subprocess
import sys
import tempfile
from threading import Thread

import evidence
import probe
import video_wire
import workload as w

HERE = Path(__file__).resolve().parent
ROOT = HERE.parents[2]
REPLAY = HERE.parent / "replay"
sys.path.insert(0, str(REPLAY))
import build  # noqa: E402 -- use the pinned sibling replay harness
import cluster  # noqa: E402
sys.path.pop(0)

BUILD_ENV = dict(build.ENV, GOMAXPROCS="2", GOVCS="*:off")
TEST = "TestG2MediaComparison"
TEST_MARKERS = [f"=== RUN   {TEST}", f"--- PASS: {TEST}"]


def harness_digest():
    inputs = [p for p in HERE.iterdir() if p.suffix in (".py", ".txt")]
    inputs += [REPLAY / name for name in ("build.py", "cluster.py")]
    return w.sha(w.encode({str(p.relative_to(HERE.parent)): build.digest(p) for p in inputs}))


def overlay(dest, source, product):
    reference = product == "new_api"
    folder = "router" if reference else "core/internal/server"
    package = "router" if reference else "server"
    shared = dest / (product + "_observer.go")
    adapter = HERE / ("newapi_test.go.txt" if reference else "laiai_test.go.txt")
    overrides = {source / folder / "g2_media_observer_test.go": shared,
                 source / folder / "g2_media_fixture_test.go": adapter}
    w.require(all(not x.exists() and not x.is_symlink() for x in overrides), "refusing to shadow a source file")
    shared.write_text((HERE / "gateway_test.go.txt").read_text().replace("package gateway", "package " + package))
    path = dest / (product + ".json")
    build.write_json(path, {"Replace": {str(k): str(v) for k, v in overrides.items()}})
    return path, "./" + folder


def build_gateways(dest, reference):
    roots = {"laiai": ROOT, "new_api": reference}
    compiler = build.run("go", "version")
    w.require(compiler.split()[2] == build.TOOLCHAIN, "Go 1.26.12 must be installed offline")
    meta = dict(schema=1, reference=build.revision(reference, "new_api"),
                candidate=build.revision(ROOT, "candidate"), go=compiler, binaries={},
                harness=harness_digest(), workload=probe.workload_hash())
    for product, source in roots.items():
        path, package = overlay(dest, source, product)
        binary = dest / (product + ".test")
        cmd = ["go", "test", "-c", "-p=1", "-mod=readonly", "-tags=sonic", "-buildvcs=false",
               "-overlay=" + str(path), "-o", binary, package]
        if platform.system() == "Darwin":
            # No module resolution online and no writes to either source tree.
            profile = ("(version 1)(allow default)(deny network*)"
                       f"(deny file-write* (subpath {json.dumps(str(source))}))")
            cmd[:0] = ["/usr/bin/sandbox-exec", "-p", profile]
        print(f"Building {product}", flush=True)
        subprocess.run(cmd, check=True, cwd=source, env=BUILD_ENV, timeout=600)
        meta["binaries"][product] = build.digest(binary)
    return meta


def check_inputs(meta):
    w.require(meta.get("reference") == build.NEW, "wrong reference release")
    w.require(meta["schema"] == 1 and re.fullmatch(r"[a-f0-9]{40}", meta["candidate"]) and
              meta["go"].split()[2] == build.TOOLCHAIN and meta["workload"] == probe.workload_hash() and
              meta["harness"] == harness_digest() and set(meta["binaries"]) == {"laiai", "new_api"} and
              all(evidence.DIGEST.fullmatch(v) for v in meta["binaries"].values()), "changed inputs")


def gateway_env(root, origin, profile, fd):
    w.port(origin)
    extra = {}
    if profile not in ("default", "configured", "replicate"):
        plan = video_wire.PROFILES.get(profile.removeprefix("video_"))
        w.require(profile.startswith("video_") and plan is not None, "unknown media profile")
        extra["G2_VIDEO_BINDING"] = w.encode(plan.binding()).decode()
    w.require(fd >= 3, "invalid control parameters")
    return dict(cluster.clean_env(root), G2_ORIGIN=origin, G2_PROFILE=profile, G2_CONTROL_FD=str(fd),
                G2_MIGRATIONS=str(ROOT / "migrations"), GIN_MODE="release", **extra)


def safe_markers(line):
    return re.findall(r"(?:\w+\.go(?:\.txt)?):[0-9]+|SQLSTATE [0-9A-Z]+|operation not permitted|permission denied",
                      line.decode("utf-8", "replace"))


def check_test_output(markers):
    w.require(markers == TEST_MARKERS, "missing, failed or skipped media test")


class Gateway:
    """Use a private control pipe. Never put key material in arguments, files or logs."""
    def __init__(self, stack, binary, root, origin, profile):
        prefix = cluster.isolation(root, binary.parent, ROOT / "migrations")
        if prefix:
            # Restrict outbound TCP to this arm's single origin. Keep the
            # existing Unix socket, local listener and filesystem rules.
            rule = '(allow network-outbound (remote ip "localhost:*"))'
            w.require(rule in prefix[-1], "unrecognized process isolation profile")
            prefix[-1] = prefix[-1].replace(rule, rule.replace("*", str(w.port(origin))))
        read_fd, write_fd = os.pipe()
        self.reader = stack.enter_context(os.fdopen(read_fd, "rb"))
        try:
            cmd = [*prefix, binary, "-test.v", "-test.run=^" + TEST + "$", "-test.count=1", "-test.timeout=3m"]
            self.process = subprocess.Popen(cmd, pass_fds=(write_fd,), cwd=root, stdin=subprocess.PIPE,
                                            env=gateway_env(root, origin, profile, write_fd),
                                            stdout=subprocess.PIPE, stderr=subprocess.STDOUT)
        finally:
            os.close(write_fd)
        self.errors, self.markers = deque(maxlen=8), []
        self.thread = Thread(target=self.drain, daemon=True)
        self.thread.start()
        stack.callback(self.close)
        startup = self.read()
        self.url, self.tokens, self.settings = startup["url"], startup["keys"], startup["settings"]
        w.port(self.url)
        w.require(len(set(self.tokens)) == 2 and all(self.tokens), "two distinct synthetic identities required")

    def drain(self):
        for line in self.process.stdout:
            self.errors.extend(safe_markers(line))
            for prefix in (*TEST_MARKERS, "--- FAIL:", "--- SKIP:"):
                if line.startswith(prefix.encode()):
                    self.markers.append(prefix)

    def read(self):
        if not select.select([self.reader], [], [], 40)[0]:
            raise RuntimeError("gateway control timeout")
        line = self.reader.readline(1 << 20)
        if not line.endswith(b"\n"):
            self.thread.join(timeout=0.5)
            raise RuntimeError("incomplete gateway observation " + str(list(self.errors)))
        return w.parse(line)

    def control(self, command):
        self.process.stdin.write(w.encode(command) + b"\n")
        self.process.stdin.flush()
        response = self.read()
        if command == "poll":
            w.require(response is True, "native polling pass failed")
        return response

    def finish(self):
        native = self.control("finish")
        code = self.process.wait(timeout=20)
        self.thread.join(timeout=5)
        w.require(code == 0 and not self.thread.is_alive(), "gateway shutdown failed")
        check_test_output(self.markers)
        return native

    def close(self):
        if self.process.poll() is None:
            self.process.terminate()
            try:
                self.process.wait(timeout=5)
            except subprocess.TimeoutExpired:
                self.process.kill()
                self.process.wait()
        self.thread.join(timeout=5)
        self.process.stdin.close()
        self.process.stdout.close()


def databases(stack, root, pg_bin, redis):
    # Like replay/cluster.py, provision fresh local-only servers per arm.
    # Do not consume an ambient DSN or a pre-existing database.
    sock, pg = root / "sock", root / "pg"
    sock.mkdir(mode=0o700)
    env = cluster.clean_env(root)
    subprocess.run([pg_bin / "initdb", "-D", pg, "-U", "g2media", "--auth-local=trust",
                    "--auth-host=reject", "--no-locale", "--encoding=UTF8", "--no-sync"],
                   check=True, cwd=root, env=env, stdout=subprocess.DEVNULL, timeout=30)
    postgres = cluster.Process("postgres", [
        pg_bin / "postgres", "-D", pg, "-k", sock, "-p", "55432", "-c", "listen_addresses=",
        "-c", "log_min_error_statement=panic", "-c", "log_statement=none"], root, env)
    stack.callback(postgres.close)
    postgres.ready(lambda: (pg / "postmaster.pid").exists()
                   and (pg / "postmaster.pid").read_text().rstrip().endswith("ready"))
    cache = cluster.Process("redis", [
        redis, "--port", "0", "--unixsocket", sock / "redis.sock", "--unixsocketperm", "700",
        "--daemonize", "no", "--save", "", "--appendonly", "no", "--dir", root], root, env)
    stack.callback(cache.close)
    cache.ready(lambda: cluster.connected(str(sock / "redis.sock")))
    return postgres, cache


@contextmanager
def isolated_arm(args, binary, profile, origin):
    with tempfile.TemporaryDirectory(prefix="g2media-", dir="/tmp") as tmp, ExitStack() as stack:
        root = Path(tmp).resolve()
        dbs = databases(stack, root, args.pg_bin, args.redis)
        gateway = Gateway(stack, binary, root, origin, profile)
        yield gateway
        w.require(all(x.proc.poll() is None for x in dbs), "private service exited early")


def table(report):
    buf = io.StringIO()
    writer = csv.writer(buf, delimiter="\t", lineterminator="\n")
    fields = ("result", "creates", "accepted", "tasks", "upstream", "http", "issues", "missing",
              "notes", "native_status", "native_terminal", "native_delivery")
    writer.writerow(["profile", "product", "case", *fields])
    for case in w.CASES:
        for arm in evidence.ARMS:
            row = report["matrix"][arm][case]
            writer.writerow([*arm.split("."), case, *[
                ",".join("-" if x is None else str(x) for x in row[key])
                if isinstance(row[key], list) else row[key] for key in fields]])
    return buf.getvalue().encode()


def check_media(media):
    w.require(media["images"] == list(map(w.sha, w.IMAGES)) and media["wave"] == w.sha(w.WAVE)
              and 200 < media["size"] < w.LIMIT and evidence.DIGEST.fullmatch(media["clip"])
              and evidence.DIGEST.fullmatch(media["range"]), "invalid fixture metadata")


def summarize(bundle):
    check_inputs(bundle["inputs"])
    media = bundle["media"]
    check_media(media)
    comparison = evidence.report(bundle["observations"], media)
    matrix = table(comparison)
    comparison.update(observations_sha256=w.sha(w.encode(bundle)), matrix_sha256=w.sha(matrix))
    return comparison, matrix


def verify(out, summarize_capture=summarize):
    bundle = w.parse((out / "observations.json").read_bytes())
    comparison, matrix = summarize_capture(bundle)
    w.require((out / "matrix.tsv").read_bytes() == matrix and
              w.encode(w.parse((out / "summary.json").read_bytes())) == w.encode(comparison),
              "saved summary or matrix differs from observations")
    return comparison


def build_comparison(args, dest):
    cluster.isolation(dest, dest, ROOT / "migrations")
    meta = build_gateways(dest, args.new_api)
    meta.update(host=platform.system() + "/" + platform.machine(), python=platform.python_version(),
                tools={k: build.digest(p) for k, p in {
                    "postgres": args.pg_bin / "postgres", "initdb": args.pg_bin / "initdb",
                    "redis": args.redis, "ffmpeg": args.ffmpeg}.items()})
    return meta


@contextmanager
def gateway_builds(args):
    """Bind all captures to a clean pair of sources and two immutable test executables."""
    with tempfile.TemporaryDirectory(prefix="g2build-", dir="/tmp") as temp:
        dest = Path(temp).resolve()
        meta = build_comparison(args, dest)

        def binary_for(product):
            binary = dest / (product + ".test")
            w.require(build.digest(binary) == meta["binaries"][product], "gateway binary changed")
            return binary

        yield meta, binary_for
        w.require(build.revision(ROOT, "candidate") == meta["candidate"]
                  and build.revision(args.new_api, "new_api") == meta["reference"], "source changed during comparison")


def save_capture(out, bundle, summarize_capture):
    comparison, matrix = summarize_capture(bundle)
    out.mkdir(mode=0o700, parents=True)
    build.write_json(out / "observations.json", bundle)
    build.write_json(out / "summary.json", comparison)
    (out / "matrix.tsv").write_bytes(matrix)
    return verify(out, summarize_capture)


def collect(args):
    out = args.out
    w.require(not out.exists(), "output directory must not exist")
    clip = w.make_clip(args.ffmpeg)
    media = w.media_manifest(clip)
    with probe.origin(clip) as origin:
        direct = probe.exercise(origin)
    evidence.check_controls(direct, media)
    print(f"Direct controls checked ({len(direct)} workflows)", flush=True)
    with gateway_builds(args) as (meta, binary_for):
        observations = {"direct": direct}
        for arm in evidence.ARMS:
            profile, product = arm.split(".")
            binary = binary_for(product)
            print(f"Recording {arm}", flush=True)
            with probe.origin(clip) as origin, isolated_arm(args, binary, profile, origin.url) as gateway:
                evidence.check_settings(arm, gateway.settings)
                trace = probe.exercise(origin, gateway)
                observations[arm] = dict(settings=gateway.settings, trace=trace, native=gateway.finish())
    return save_capture(out, dict(inputs=meta, media=media, observations=observations), summarize)


def arguments(description):
    p = argparse.ArgumentParser(description=description)
    p.add_argument("out", type=Path)
    p.add_argument("--verify", action="store_true", help="check recorded projections without starting services")
    p.add_argument("--new-api", type=Path)
    p.add_argument("--pg-bin", type=Path)
    p.add_argument("--redis", type=Path, default=shutil.which("redis-server"))
    p.add_argument("--ffmpeg", type=Path, default=shutil.which("ffmpeg"))
    p.add_argument("--fail-on-difference", action="store_true", help="also fail on differences or missing evidence")
    args = p.parse_args()
    if not args.verify:
        for key in ("new_api", "pg_bin", "redis", "ffmpeg"):
            if not getattr(args, key):
                p.error("missing --" + key.replace("_", "-"))
            path = Path(getattr(args, key))
            # Ubuntu's redis-server is a symlink. Resolving it selects redis-check-rdb via argv[0].
            setattr(args, key, path.absolute() if key == "redis" else path.resolve())
    return args


def main():
    args = arguments(__doc__)
    summary = verify(args.out) if args.verify else collect(args)
    print("Capture integrity verified. Workflow outcomes follow.")
    for arm, counts in summary["counts"].items():
        print(arm, json.dumps(counts, sort_keys=True))
    if args.fail_on_difference and any(set(c) - {"met", "partial", "unconfirmed"} for c in summary["counts"].values()):
        sys.exit(2)


if __name__ == "__main__":
    try:
        main()
    except (ValueError, KeyError, OSError, RuntimeError, subprocess.SubprocessError) as exc:
        sys.exit(str(exc))
