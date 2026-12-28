"""Transient connection exhaustion, limited to a fresh PostgreSQL Unix socket."""

from contextlib import ExitStack
from pathlib import Path
from urllib.parse import urlencode
import argparse
import json
import re
import shlex
import shutil
import subprocess
import sys
import tempfile

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE))
from pressure_burst import summarize_burst
from shared_pool import summarize_pair
sys.path.insert(0, str(HERE.parent))
from upgrade.run import ENV, clean_env, isolation, revision, run, spawn_pg, write_json, digest
from build import fingerprint, require

FIXTURE = HERE / "capacity_test.go.txt"
BURST = HERE / "pressure_burst_test.go.txt"
PAIR = HERE / "shared_pool_test.go.txt"
N = 3
WINDOWS = (175, 700, 1400, 2200)
KEY_MODES = ("single", "limited", "coalesced")


def summarize(rows):
    require(len(rows) == N, "incomplete fixture")
    complete = 0
    for r in rows:
        require(set(r) == {
            "Busy", "State", "Status", "Sends", "Delivered", "Paid", "Used", "Holds", "Active",
            "Captured", "Journal", "Logs", "Attempts", "Dropped", "AttemptDrops",
        }, "receipt schema")
        require(r["State"] == "53300" and 0 < r["Busy"] < 16, "capacity not reached")
        for k, v in r.items():
            if k in {"Delivered", "Paid", "Used"}:
                require(type(v) is bool, "invalid outcome")
            elif k != "State":
                require(type(v) is int and 0 <= v, "invalid count")
        require(r["Delivered"] and r["Sends"] == 1 and r["Status"] == 200 and r["Holds"] == 1, "delivery")
        complete += int(
            r["Paid"] and r["Used"] and r["Active"] == 0
            and r["Captured"] == r["Journal"] == r["Logs"] == r["Attempts"] == 1
            and r["Dropped"] == r["AttemptDrops"] == 0
        )
    return dict(samples=N, complete=complete, active=sum(x["Active"] for x in rows))


def summarize_study(rows, mode):
    require(mode in KEY_MODES and len(rows) == len(WINDOWS) * 2 * N, "incomplete study")
    by_arm = {(ms, reserve): [] for ms in WINDOWS for reserve in (False, True)}
    for row in rows:
        require(set(row) == {"result", "key_mode", "hold_ms", "observed_ms", "open_limit", "reserve", "used", "busy"},
                "study schema")
        ms, on = row["hold_ms"], row["reserve"]
        require(type(on) is bool and row["key_mode"] == mode and ms in WINDOWS and row["open_limit"] == 4,
                "unexpected profile")
        require(all(type(row[k]) is int and row[k] >= 0 for k in ("used", "busy", "hold_ms", "observed_ms", "open_limit"))
                and row["observed_ms"] >= ms, "invalid duration or count")
        require(row["used"] > 0 if on else row["used"] == row["busy"] == 0, "missing or unexpected reserve use")
        by_arm[ms, on].append(row["result"])
    groups = {str(ms): {"ordinary": summarize(by_arm[ms, False]), "reserved": summarize(by_arm[ms, True])}
              for ms in WINDOWS}
    return dict(key_mode=mode, samples=N * len(WINDOWS),
                complete=sum(v["reserved"]["complete"] for v in groups.values()), windows=groups)


def assess(rows, mode, trial):
    if trial == "pair":
        return summarize_pair(rows, mode, N)
    if trial == "burst":
        return summarize_burst(rows, mode, N)
    return summarize_study(rows, mode) if mode else summarize(rows)


def capture(src, pg_bin, commit, mode=None, trial="boundary"):
    with tempfile.TemporaryDirectory(prefix="pgr14-", dir="/tmp") as tmp, ExitStack() as stack:
        root = Path(tmp).resolve()
        fixtures = {"r14_capacity_test.go": FIXTURE}
        if trial == "pair":
            fixtures["r14_shared_pool_test.go"] = PAIR
        if trial == "burst":
            fixtures["r14_pressure_burst_test.go"] = BURST
        overlay = {str(src / "core/internal/server" / name): str(path) for name, path in fixtures.items()}
        require(not any(Path(p).exists() for p in overlay), "overlay collision")
        write_json(root / "overlay.json", {"Replace": overlay})
        binary = root / "capacity.test"
        subprocess.run(
            ["go", "test", "-c", "-tags=sonic", "-overlay", root / "overlay.json",
             "-o", binary, "./core/internal/server"],
            cwd=src, env=ENV, check=True, timeout=600,
        )
        work = root / "core/internal/server"
        work.mkdir(parents=True)
        shutil.copytree(src / "migrations", root / "migrations")
        require(revision(src, "candidate") == commit, "source changed during build")
        private = root / "bin"
        private.mkdir(mode=0o700)
        (private / "initdb").symlink_to(pg_bin / "initdb")
        launcher = private / "postgres"
        server = shlex.quote(str(pg_bin / "postgres"))
        launcher.write_text(f'#!/bin/sh\nexec {server} "$@" -c max_connections=16\n')
        launcher.chmod(0o700)
        spawn_pg(root, private, stack)
        params = urlencode(dict(host=str(root / "sock"), port=55432, sslmode="disable"))
        env = {**clean_env(root), "GIN_MODE": "release", "LAIAI_PG_TEST_DSN": "postgres://cutover@/postgres?" + params}
        env["R14_CAPACITY_KEY_MODE"] = mode or ""
        limit = 480 if mode else 150
        test = "TestR14Capacity" + trial.title()
        proc = subprocess.run(
            [*isolation(root, root, root), binary, "-test.v", f"-test.count={N}",
             f"-test.run=^{test}$", f"-test.timeout={limit}s"],
            env=env, cwd=work, stdin=subprocess.DEVNULL, stdout=subprocess.PIPE, stderr=subprocess.STDOUT,
            timeout=limit + 10,
        )
        if proc.returncode or proc.stdout.count(f"--- PASS: {test} (".encode()) != N:
            sites = re.findall(rb"[\w-]+\.go(?:\.txt)?:\d+", proc.stdout)
            raise RuntimeError(f"capacity fixture failure at {sites[-8:]}")
        rows = [json.loads(line) for line in re.findall(rb"R14_CAPACITY ([^\r\n]+)", proc.stdout)]
        summary = assess(rows, mode, trial)
        return dict(probe=digest(binary), rows=rows, checksum=fingerprint(rows), summary=summary)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--candidate", required=True, type=Path)
    parser.add_argument("--pg-bin", type=Path)
    parser.add_argument("--out", required=True, type=Path)
    parser.add_argument("--verify", action="store_true")
    parser.add_argument("--diagnose", action="store_true", help="keep baseline evidence even when incomplete")
    group = parser.add_mutually_exclusive_group()
    group.add_argument("--reserve-study", choices=KEY_MODES, help="paired normal and reserved capacity windows")
    group.add_argument("--reserve-burst", choices=KEY_MODES, help="synchronized requests with normal and full slots")
    group.add_argument("--gateway-pair", choices=KEY_MODES, help="two gateway processes sharing the same private cluster")
    args = parser.parse_args()
    mode = args.reserve_study or args.reserve_burst or args.gateway_pair
    trial = "pair" if args.gateway_pair else "burst" if args.reserve_burst else "boundary"
    src = args.candidate.resolve()
    commit = revision(src, "candidate")
    files = [Path(__file__), FIXTURE, HERE / "pressure_burst.py", HERE / "shared_pool.py", HERE.parent / "upgrade/run.py"]
    if trial == "pair":
        files.append(PAIR)
    if trial == "burst":
        files.append(BURST)
    files.extend(HERE.parent / "replay" / x for x in ("build.py", "cluster.py", "affinity.py"))
    inputs = {str(p.relative_to(HERE.parent)): digest(p) for p in files}
    if not args.verify:
        require(not args.out.exists() and args.pg_bin, "need a new file and local PostgreSQL binaries")
        require(run("go", "env", "GOVERSION") == "go1.26.10", "use Go 1.26.10")
        pg_bin = args.pg_bin.resolve()
        postgres = run(pg_bin / "postgres", "--version")
        evidence = capture(src, pg_bin, commit, mode, trial)
        write_json(args.out, dict(go="go1.26.10", postgres=postgres, commit=commit, inputs=inputs, evidence=evidence))
    data = json.loads(args.out.read_bytes())
    require(data["go"] == "go1.26.10" and data["commit"] == commit and data["inputs"] == inputs, "sources")
    evidence = data["evidence"]
    require(evidence["checksum"] == fingerprint(evidence["rows"]), "changed data")
    summary = assess(evidence["rows"], mode, trial)
    require(summary == evidence["summary"], "summary drift")
    print(json.dumps(summary, sort_keys=True))
    if not args.diagnose:
        require(summary["complete"] == summary["samples"], "settlement or telemetry incomplete")


if __name__ == "__main__":
    main()
