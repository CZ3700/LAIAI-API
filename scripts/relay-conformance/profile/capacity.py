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
sys.path.insert(0, str(HERE.parent))
from upgrade.run import ENV, clean_env, isolation, revision, run, spawn_pg, write_json, digest
from build import fingerprint, require

FIXTURE = HERE / "capacity_test.go.txt"
N = 3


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


def capture(src, pg_bin, commit):
    with tempfile.TemporaryDirectory(prefix="pgr14-", dir="/tmp") as tmp, ExitStack() as stack:
        root = Path(tmp).resolve()
        dst = src / "core/internal/server/r14_capacity_test.go"
        require(not dst.exists(), "overlay collision")
        write_json(root / "overlay.json", {"Replace": {str(dst): str(FIXTURE)}})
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
        proc = subprocess.run(
            [*isolation(root, root, root), binary, "-test.v", f"-test.count={N}",
             "-test.run=^TestR14CapacityBoundary$", "-test.timeout=150s"],
            env=env, cwd=work, stdin=subprocess.DEVNULL, stdout=subprocess.PIPE, stderr=subprocess.STDOUT,
            timeout=160,
        )
        if proc.returncode or proc.stdout.count(b"--- PASS: TestR14CapacityBoundary (") != N:
            sites = re.findall(rb"[\w-]+\.go(?:\.txt)?:\d+", proc.stdout)
            raise RuntimeError(f"capacity fixture failure at {sites[-8:]}")
        rows = [json.loads(line) for line in re.findall(rb"R14_CAPACITY ([^\r\n]+)", proc.stdout)]
        return dict(probe=digest(binary), rows=rows, checksum=fingerprint(rows), summary=summarize(rows))


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--candidate", required=True, type=Path)
    parser.add_argument("--pg-bin", type=Path)
    parser.add_argument("--out", required=True, type=Path)
    parser.add_argument("--verify", action="store_true")
    parser.add_argument("--diagnose", action="store_true", help="keep baseline evidence even when incomplete")
    args = parser.parse_args()
    src = args.candidate.resolve()
    commit = revision(src, "candidate")
    files = [Path(__file__), FIXTURE, HERE.parent / "upgrade/run.py"]
    files.extend(HERE.parent / "replay" / x for x in ("build.py", "cluster.py", "affinity.py"))
    inputs = {str(p.relative_to(HERE.parent)): digest(p) for p in files}
    if not args.verify:
        require(not args.out.exists() and args.pg_bin, "need a new file and local PostgreSQL binaries")
        require(run("go", "env", "GOVERSION") == "go1.26.10", "use Go 1.26.10")
        pg_bin = args.pg_bin.resolve()
        postgres = run(pg_bin / "postgres", "--version")
        evidence = capture(src, pg_bin, commit)
        write_json(args.out, dict(go="go1.26.10", postgres=postgres, commit=commit, inputs=inputs, evidence=evidence))
    data = json.loads(args.out.read_bytes())
    require(data["go"] == "go1.26.10" and data["commit"] == commit and data["inputs"] == inputs, "sources")
    evidence = data["evidence"]
    require(evidence["checksum"] == fingerprint(evidence["rows"]), "changed data")
    summary = summarize(evidence["rows"])
    require(summary == evidence["summary"], "summary drift")
    print(json.dumps(summary, sort_keys=True))
    if not args.diagnose:
        require(summary["complete"] == N, "settlement or telemetry incomplete")


if __name__ == "__main__":
    main()
