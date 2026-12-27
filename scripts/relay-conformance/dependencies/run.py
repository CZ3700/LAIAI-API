#!/usr/bin/env python3
"""Run the two independent G4 outages against private Unix sockets."""
import argparse
from datetime import datetime, timezone
from hashlib import sha256
import json
import os
from pathlib import Path
import re
import subprocess
import sys

ROOT = Path(__file__).resolve().parents[3]
TEST = "TestG4Dependencies"
CASES = ("redis", "postgres")
PREFIX = "G4_DEP "


def expected(name):
    def artifact(owner):
        case = f"deps-{name}-{owner}".encode()
        return sha256((b"g4-fixture-v1\0" + case) * 64).hexdigest()

    fields = dict(
        name=name, reason={"redis": "coordinator", "postgres": "database"}[name],
        initial=[200, 200], live=[200, 200], ready=[503, 503],
        blocked=[503, 503], recovered=[200, 200], accepted=[202, 202],
        pg_usage=[1, 1, 2], redis_usage=[1, 1, 2], epoch_delta=1,
        live_poll=1, stale_writes=0, leases=0, backlog=0, status=["succeeded"] * 2,
        posts=[1, 1], polls=[3, 1], events=[1, 1], hooks=[1, 1],
        captures=[1, 1], attempts=[1, 1], downloads=[1, 1],
        artifact=[artifact("a"), artifact("b")],
    )
    if name == "postgres":
        fields.update(receipt_phase="confirming", receipt_reason="acceptance_unknown",
                      receipt_stored="dispatching", receipt_ready=[503, 503], receipt_recovered=[200, 200])
    return fields


def audit(rows):
    if not isinstance(rows, list) or len(rows) != len(CASES):
        raise ValueError("require both independent outages")
    seen = set()
    for name, row in zip(CASES, rows):
        want = expected(name)
        minima = dict(sockets=2, refused=2, cut_ms=0, recovery_ms=0)
        if name == "postgres":
            minima.update(receipt_sockets=2, receipt_refused=2, receipt_ms=0)
        if not isinstance(row, dict) or row.keys() != want.keys() | minima.keys() | {"event_hashes"}:
            raise ValueError(f"{name}: incomplete or unexpected evidence")
        for field, value in want.items():
            if json.dumps(row[field]) != json.dumps(value):
                raise ValueError(f"{name}: mismatch in {field}")
        for field, minimum in minima.items():
            if type(row[field]) is not int or row[field] < minimum:
                raise ValueError(f"{name}: invalid {field}")
        events = row["event_hashes"]
        if not isinstance(events, list) or len(events) != 2:
            raise ValueError(f"{name}: missing events")
        for event in events:
            if not isinstance(event, str) or not re.fullmatch(r"[0-9a-f]{64}", event) or event in seen:
                raise ValueError(f"{name}: invalid or repeated event")
            seen.add(event)
    return dict(dependencies=len(rows), outages=len(rows) + sum("receipt_phase" in r for r in rows),
                events=len(seen),
                captures=sum(sum(r["captures"]) for r in rows),
                rejected=sum(len(r["blocked"]) for r in rows),
                posts=sum(sum(r["posts"]) for r in rows))


def complete(events):
    expected_events = [("run", TEST)]
    for name in CASES:
        expected_events.extend((action, f"{TEST}/{name}") for action in ("run", "pass"))
    return events == expected_events + [("pass", TEST), ("pass", "")]


def run():
    # Never pass through application configuration, PG defaults or proxy settings.
    env = {k: os.environ[k] for k in ("PATH", "HOME", "TMPDIR", "GOPATH", "GOROOT",
           "GOCACHE", "GOMODCACHE", "SDKROOT", "DEVELOPER_DIR", "CC", "CXX") if k in os.environ}
    env.update(GOWORK=str(ROOT / "go.work"), GIN_MODE="release", GOPROXY="off", GOTOOLCHAIN="local",
               GOENV="off", GOMAXPROCS="2", PGPASSFILE=os.devnull)
    command = ["go", "test", "-tags=sonic,g4restart,g4deps", "-race", "-count=1", "-json",
               "-timeout=3m", "-run", f"^{TEST}$", "./core/internal/server"]
    process = subprocess.run(command, cwd=ROOT, env=env, stdout=subprocess.PIPE, text=True)
    events, output = [], {}
    for line in process.stdout.splitlines():
        event = json.loads(line)
        action, test = event["Action"], event.get("Test", "")
        if action in ("run", "pass", "skip", "fail"):
            events.append((action, test))
        if action == "output":
            output.setdefault(test, []).append(event["Output"])
    # test2json may split a single long t.Logf record over several events.
    rows = []
    for test, chunks in output.items():
        for message in "".join(chunks).splitlines():
            if test.startswith(TEST + "/") and PREFIX in message:
                row = json.loads(message.split(PREFIX, 1)[1])
                if test != TEST + "/" + row["name"]:
                    raise ValueError("wrong case attribution")
                rows.append(row)
            elif "G4_ERROR " in message or "DATA RACE" in message or "g4_dependencies" in message:
                print(message, file=sys.stderr)
    if process.returncode or not complete(events):
        raise ValueError(f"missing, failed or skipped Go test, exit={process.returncode}, events={events}")
    return rows


def verify(report):
    summary = audit(report["cases"])
    manifest = report["manifest"]
    if (report["summary"] != summary or manifest["race"] is not True
            or manifest["gateways"] != 2 or manifest["create_rpm"] != 2):
        raise ValueError("invalid summary or experiment configuration")
    return summary


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    mode = parser.add_mutually_exclusive_group(required=True)
    mode.add_argument("--out", type=Path)
    mode.add_argument("--verify", type=Path)
    args = parser.parse_args()
    if args.verify:
        print(json.dumps(verify(json.loads(args.verify.read_text(encoding="utf-8")))))
        return
    if not args.out.parent.is_dir() or args.out.exists():
        parser.error("choose a new --out file in an existing directory")

    def read(*cmd):
        return subprocess.check_output(cmd, cwd=ROOT, text=True).strip()

    manifest = dict(started=datetime.now(timezone.utc).isoformat(), race=True,
                    commit=read("git", "rev-parse", "HEAD"), dirty=bool(read("git", "status", "--porcelain")),
                    go=read("go", "version"), pg=read("postgres", "--version"),
                    redis=read("redis-server", "--version"), gateways=2, create_rpm=2)
    rows = run()
    summary = audit(rows)
    manifest["finished"] = datetime.now(timezone.utc).isoformat()
    with args.out.open("x", encoding="utf-8") as stream:
        json.dump(dict(manifest=manifest, cases=rows, summary=summary), stream, sort_keys=True)
        stream.write("\n")
    print(json.dumps(summary, sort_keys=True))


if __name__ == "__main__":
    try:
        main()
    except (KeyError, OSError, TypeError, ValueError, subprocess.CalledProcessError) as error:
        sys.exit(str(error))
