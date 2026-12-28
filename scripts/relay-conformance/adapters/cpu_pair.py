"""Isolated Linux replay of E02 under shared and separate logical CPU placement."""

import argparse
import hashlib
import json
import math
import os
import re
import subprocess
import sys
import tempfile
import time
from contextlib import ExitStack
from pathlib import Path
from urllib.parse import urlencode

HERE = Path(__file__).resolve().parent
ORDER = ("shared", "separate", "separate", "shared")
WIDTH_ORDER = ("shared", "wide_separate", "wide_shared", "separate",
               "separate", "wide_shared", "wide_separate", "shared")
DB = [0, 1]
# Each pair fixes both affinity masks. Only the gateway's allowed set grows.
# The worker and gateway retain their existing Go scheduling limits.
PLACEMENTS = {
    "shared": ([4, 5], [4, 5]),
    "separate": ([4, 5], [6, 7]),
    "wide_shared": ([2, 3, 4, 5], [4, 5]),
    "wide_separate": ([2, 3, 4, 5], [6, 7]),
}


def require(ok, why):
    if not ok:
        raise ValueError(why)


def counters(output):
    # Save only structured measurements, never client or database logs.
    return [line.strip() for line in output.splitlines() if re.fullmatch(
        r"\s*extension_pressure_test\.go:\d+: (?:completed \d+ rounds|"
        r"round=\d+ lane=\d+ verdict=(?:\w+|http-\d{3}) sends=\d+|rounds=[\w= :{}]+|"
        r"verified undelivered releases=\d+|"
        r"validated frames on partial streams=\d+|interruption diagnostics=\{[\w: ]+\})", line)]


def observations(raw):
    def unique(pattern):
        rows = re.findall(pattern, raw, re.M)
        require(len(rows) == 1, "missing or duplicate counters")
        return rows[0]

    def fields(pattern):
        line = unique(pattern)
        pairs = re.findall(r"(\w+)[:=](\d+)", line)
        require(len(pairs) == len(dict(pairs)), "duplicate field")
        return {k: int(v) for k, v in pairs}

    return dict(
        progress=list(map(int, re.findall(r"completed (\d+) rounds", raw))),
        failures=[dict(round=int(i), lane=int(lane), verdict=name, sends=int(n))
                  for i, lane, name, n in re.findall(r"round=(\d+) lane=(\d+) verdict=(\w+|http-\d{3}) sends=(\d+)", raw)],
        totals=fields(r"(rounds=\d+ paired=.*counters=\{.*\})$"),
        releases=int(unique(r"verified undelivered releases=(\d+)$")),
        partial_frames=int(unique(r"validated frames on partial streams=(\d+)$")),
        problems=fields(r"interruption diagnostics=\{(.*)\}$"))


def verdict(row, mode):
    gateway, background = PLACEMENTS[mode]
    require(row["server"] == gateway and row["postgres"] == DB and row["background"] == background,
            "changed CPU placement")
    elapsed, cpu = row["elapsed"], row["background_cpu"]
    require(math.isfinite(elapsed) and math.isfinite(cpu) and 0 < elapsed < 660 and
            0.5 * elapsed <= cpu <= 2.1 * elapsed, "unconfirmed background load")
    require(row["progress"] == list(range(100, 1001, 100)), "incomplete run")
    failures = row["failures"]
    require(len({(f["round"], f["lane"]) for f in failures}) == len(failures), "duplicate interruption")
    unsent = [f for f in failures if f["sends"] == 0]
    releases = len(unsent)
    require(row["releases"] == releases and all(f["verdict"] == "http-503" for f in unsent),
            "undispatched request lacks a verified release")
    for f in failures:
        require(1 <= f["round"] <= 1000 and f["lane"] in (0, 1) and f["sends"] in (0, 1)
                and f["verdict"] != "ok",
                "unexpected lane or dispatch count")
    lost = len(failures)
    streams = 2000 - lost
    # The original capture-only join matches no released hold. Each such
    # miss must be explained individually by the separate no-dispatch join.
    paired = 1000 - len({f["round"] for f in unsent})
    sent = 3000 - releases
    require(row["totals"] == dict(rounds=1000, paired=paired, streams=streams,
                                   complete_stream_frames=500 * streams, native=1000, dispatches=sent,
                                   exact=sent, drift=0, Holds=3000, Active=0, Captures=sent, Attempts=sent,
                                   Logs=3000, Successes=3000 - lost, Mismatches=releases),
            "dispatch, delivery or settlement mismatch")
    p = row["problems"]
    require(set(p) == {"Interrupted", "Timeout", "Partial", "Failed", "Invalid", "Unavailable"}
            and all(type(v) is int and v >= 0 for v in p.values()) and p["Interrupted"] == lost
            and sum(p[k] for k in ("Timeout", "Failed", "Invalid", "Unavailable")) <= lost - releases
            and p["Partial"] <= lost - releases and 0 <= row["partial_frames"] <= 500 * (lost - releases),
            "inconsistent diagnostics")
    require(row["exit"] == int(bool(lost)), "test status disagrees with counters")
    return dict(mode=mode, passed=not lost, streams=streams, interrupted=lost - releases, timeouts=p["Timeout"],
                releases=releases, paired=paired, dispatched=sent, captures=sent,
                partial=p["Partial"], unavailable=p["Unavailable"],
                invalid=p["Invalid"], failed=p["Failed"],
                delivered_frames=streams * 500 + row["partial_frames"],
                elapsed_seconds=elapsed, background_cpu_seconds=cpu)


def compare(rows, order=ORDER):
    require(order in (ORDER, WIDTH_ORDER) and len(rows) == len(order), "need complete registered trials")
    trials = [verdict(row, mode) for row, mode in zip(rows, order)]
    return dict(passed=all(t["passed"] for t in trials), trials=trials)


def save(path, value):
    with path.open("x") as f:
        print(json.dumps(value, indent=2, sort_keys=True, allow_nan=False), file=f)


def digest(path):
    return hashlib.sha256(path.read_bytes()).hexdigest()


def version(root):
    def git(*args):
        return subprocess.check_output(["git", *args], cwd=root, text=True).strip()

    require(not git("status", "--porcelain"), "use a clean source checkout")
    return git("rev-parse", "HEAD")


def sample_cpu(pid):
    # Only inspect the benchmark child, whose process name may contain spaces.
    fields = Path(f"/proc/{pid}/stat").read_text().rsplit(")", 1)[1].split()
    return (int(fields[11]) + int(fields[12])) / os.sysconf("SC_CLK_TCK")


def placement(pid):
    return sorted(os.sched_getaffinity(pid))


def stop(proc):
    if proc.poll() is None:
        proc.terminate()
        try:
            proc.wait(5)
        except subprocess.TimeoutExpired:
            proc.kill()
            proc.wait()


def trial(root, pg, binaries, env, mode, destination):
    from upgrade.run import spawn_pg

    saved = placement(0)
    with tempfile.TemporaryDirectory(dir="/tmp") as work, ExitStack() as cleanup:
        cleanup.callback(os.sched_setaffinity, 0, saved)
        db = Path(work)
        os.sched_setaffinity(0, DB)
        spawn_pg(db, pg, cleanup)
        postgres = int((db / "pg/postmaster.pid").read_text().splitlines()[0])
        gateway, background = PLACEMENTS[mode]
        os.sched_setaffinity(0, background)
        bench = subprocess.Popen(
            [binaries / "relay.test", "-test.run=^$", "-test.bench=^BenchmarkSnapCacheReadParallel$",
             "-test.benchtime=12m", "-test.timeout=15m"], cwd=root / "core/internal/relay",
            env=env, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
        cleanup.callback(stop, bench)
        time.sleep(1)
        require(bench.poll() is None and sample_cpu(bench.pid) > 0.25, "background did not start")
        os.sched_setaffinity(0, gateway)
        dsn = "postgres://cutover@/postgres?" + urlencode(
            dict(host=str(db / "sock"), port=55432, sslmode="disable"))
        start = time.monotonic()
        before = sample_cpu(bench.pid)
        proc = subprocess.Popen(
            [binaries / "server.test", "-test.v", "-test.timeout=10m", "-test.count=1",
             "-test.run=^TestE02MixedGateway$"], cwd=root / "core/internal/server",
            env=dict(env, LAIAI_PG_TEST_DSN=dsn, LAIAI_E02_GATEWAY="full"),
            text=True, stdout=subprocess.PIPE, stderr=subprocess.STDOUT)
        cleanup.callback(stop, proc)
        data = dict(server=placement(proc.pid), background=placement(bench.pid), postgres=placement(postgres))
        output = proc.communicate(timeout=650)[0]
        data.update(elapsed=time.monotonic() - start, exit=proc.returncode,
                    background_cpu=sample_cpu(bench.pid) - before)
        require(bench.poll() is None and placement(bench.pid) == data["background"]
                and placement(postgres) == data["postgres"], "placement or workload changed")
        lines = counters(output)
        save(destination, dict(raw=lines, output_sha256=hashlib.sha256(output.encode()).hexdigest(), data=data))
        return {**data, **observations("\n".join(lines))}


def capture(out, root, pg, order):
    import socket

    require(sys.platform == "linux" and os.geteuid() != 0, "run unprivileged on Linux")
    require({name for _, name in socket.if_nameindex()} == {"lo"}, "use a loopback-only namespace")
    require(set(range(8)).issubset(placement(0)), "need logical CPUs 0 through 7")
    require(root not in out.resolve().parents, "store evidence outside the source tree")
    rev = version(root)
    out.mkdir(mode=0o700, parents=True, exist_ok=False)
    env = {k: os.environ[k] for k in ("GOPATH", "GOCACHE", "GOMODCACHE", "PATH") if k in os.environ}
    with tempfile.TemporaryDirectory(dir="/tmp") as work:
        binaries = Path(work)
        env.update(HOME=work, LANG="C.UTF-8", GOMAXPROCS="2", GOWORK=str(root / "go.work"),
                   GOPROXY="off", GOSUMDB="off", GOENV="off", GOTOOLCHAIN="local", GIN_MODE="release")
        for name in ("relay", "server"):
            subprocess.run(["go", "test", "-c", "-tags=sonic,relaypressure",
                            "-o", binaries / f"{name}.test", f"./core/internal/{name}"],
                           env=env, cwd=root, check=True, timeout=420)
        save(out / "plan.json", dict(order=order, revision=rev, script=digest(Path(__file__)),
             database=subprocess.check_output([pg / "postgres", "--version"], text=True, env=env).strip(),
             go=subprocess.check_output(["go", "version"], cwd=root, text=True, env=env).strip(),
             binaries={name: digest(binaries / f"{name}.test") for name in ("relay", "server")}))
        for i, mode in enumerate(order):
            print(i + 1, mode, "started", flush=True)
            row = trial(root, pg, binaries, env, mode, out / f"{i + 1}.json")
            print(verdict(row, mode), flush=True)
    require(version(root) == rev, "source changed")


def recompute(out, root, order):
    plan = json.loads((out / "plan.json").read_text())
    require(plan["revision"] == version(root) and plan["order"] == list(order)
            and plan["script"] == digest(Path(__file__)), "plan or version changed")
    rows, checks = [], {"plan.json": digest(out / "plan.json")}
    for i in range(1, len(order) + 1):
        path = out / f"{i}.json"
        inputs = json.loads(path.read_text())
        require(counters("\n".join(inputs["raw"])) == inputs["raw"]
                and re.fullmatch(r"[0-9a-f]{64}", inputs["output_sha256"]), "invalid counter record")
        rows.append({**inputs["data"], **observations("\n".join(inputs["raw"]))})
        checks[path.name] = digest(path)
    return dict(**compare(rows, order), revision=plan["revision"], checksums=checks)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("out", type=Path)
    parser.add_argument("--pg-bin", type=Path)
    parser.add_argument("--verify", action="store_true")
    parser.add_argument("--width", action="store_true",
                        help="cross two- and four-CPU gateway affinity with both pressure placements")
    args = parser.parse_args()
    order = WIDTH_ORDER if args.width else ORDER
    root = HERE.parents[2]
    sys.path.insert(0, str(HERE.parent))
    os.umask(0o077)
    if not args.verify:
        if not args.pg_bin:
            parser.error("--pg-bin required for capture")
        capture(args.out, root, args.pg_bin.resolve(), order)
    result = recompute(args.out, root, order)
    report = args.out / "report.json"
    if args.verify:
        require(result == json.loads(report.read_text()), "result differs from raw trials")
    else:
        save(report, result)
    print(json.dumps(result, sort_keys=True))
    return int(not result["passed"])


if __name__ == "__main__":
    sys.exit(main())
