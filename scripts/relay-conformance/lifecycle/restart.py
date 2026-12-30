#!/usr/bin/env python3
"""Run G4 media recovery against one disposable local PG16 socket."""
import argparse
from collections import Counter
from datetime import datetime, timezone
from hashlib import sha256
import json
import os
from pathlib import Path
import random
import re
import subprocess
import sys

ROOT = Path(__file__).resolve().parents[3]
TEST = "TestG4MediaRestart"
POINTS = ("reserved", "dispatching", "timeout", "unknown", "bound", "running",
          "materializing", "cancel_pending", "terminal", "delivering")
PREFIX = "G4_RESULT "


def plan(count, seed):
    if count not in (10, 1000):
        raise ValueError("expected 10 smoke cases or 1,000 measured cases")
    rng = random.Random(seed)
    return [case for _ in range(count // 10) for case in rng.sample(POINTS, 10)]


def plan_digest(points):
    return sha256(",".join(points).encode()).hexdigest()


def case_id(i):
    return f"g4-{i:04d}"


def expected(case, point):
    delivery = point not in ("reserved", "unknown")
    posts = int(point != "reserved")
    artifact = (b"g4-fixture-v1\0" + case.encode()) * 64
    return dict(
        phase={"timeout": "confirming", "unknown": "confirming",
               "delivering": "terminal"}.get(point, point),
        status="succeeded" if delivery else "failed",
        reason={"reserved": "undispatched", "unknown": "remote_unknown"}.get(point, ""),
        posts=posts,
        polls={"dispatching": 1, "bound": 1, "running": 2,
               "materializing": 2, "delivering": 1}.get(point, 0),
        hooks=2 if point == "delivering" else 1,
        events=1, captures=int(delivery), attempts=posts,
        effect="accepted" if delivery else ("unknown" if posts else "none"),
        downloads=int(delivery),
        artifact=sha256(artifact).hexdigest() if delivery else "",
    )


def audit(points, rows):
    if len(rows) != len(points) or len(points) not in (10, 1000):
        raise ValueError(f"incomplete case inventory: {len(rows)}/{len(points)}")
    if Counter(points) != {point: len(points) // len(POINTS) for point in POINTS}:
        raise ValueError("unbalanced crash matrix")
    events = set()
    for i, (point, row) in enumerate(zip(points, rows), 1):
        case = case_id(i)
        want = dict(case=case, point=point, kill="SIGKILL", **expected(case, point))
        if not isinstance(row, dict) or row.keys() != want.keys() | {"event_hash", "recovery_ms"}:
            raise ValueError(f"{case}: invalid evidence fields")
        for key, value in want.items():
            if type(row.get(key)) is not type(value) or row[key] != value:
                raise ValueError(f"{case}: mismatch in {key}")
        digest = row.get("event_hash")
        if (not isinstance(digest, str) or not re.fullmatch("[0-9a-f]{64}", digest)
                or digest in events):
            raise ValueError(f"{case}: invalid or duplicated event")
        events.add(digest)
        if type(row.get("recovery_ms")) is not int or row["recovery_ms"] < 0:
            raise ValueError(f"{case}: invalid recovery time")
    times = sorted(row["recovery_ms"] for row in rows)
    return dict(
        scope="media-restart-1000" if len(rows) == 1000 else "smoke",
        points=dict(Counter(points)), kills=len(rows), events=len(events),
        accepted=sum(r["posts"] for r in rows),
        delivered=sum(r["downloads"] for r in rows),
        captures=sum(r["captures"] for r in rows),
        unknown=sum(r["reason"] == "remote_unknown" for r in rows),
        undispatched=sum(r["reason"] == "undispatched" for r in rows),
        hooks=sum(r["hooks"] for r in rows),
        recovery_ms_p95=times[(len(times) * 95 + 99) // 100 - 1],
        recovery_ms_max=times[-1],
    )


def verify(report):
    manifest, rows = report["manifest"], report["cases"]
    points = plan(len(rows), manifest["seed"])
    if plan_digest(points) != manifest["plan_sha256"]:
        raise ValueError("plan digest mismatch")
    checked = audit(points, rows)
    if checked != report["summary"]:
        raise ValueError("summary mismatch")
    return checked


def complete(events):
    lifecycle = [(e["Action"], e.get("Test", "")) for e in events
                 if e["Action"] in ("run", "pass", "fail", "skip")]
    return lifecycle == [("run", TEST), ("pass", TEST), ("pass", "")]


def run(points, race):
    command = ["go", "test", "-count=1", "-tags=sonic,g4restart", "-json",
               "-timeout=30m", "-run", f"^{TEST}$"]
    if race:
        command.append("-race")
    command.append("./core/internal/server")
    # No inherited application or PG defaults in either process.
    env = {k: os.environ[k] for k in ("PATH", "HOME", "TMPDIR", "GOPATH", "GOROOT",
           "GOCACHE", "GOMODCACHE", "GOMAXPROCS", "GOTOOLCHAIN", "SDKROOT",
           "DEVELOPER_DIR", "CC", "CXX", "LAIAI_PG_TEST_DSN") if k in os.environ}
    env.update(GOWORK=str(ROOT / "go.work"), GIN_MODE="release", GOPROXY="off", PGPASSFILE=os.devnull,
               G4_POINTS=",".join(points))
    events, rows = [], []
    with subprocess.Popen(command, cwd=ROOT, env=env, stdout=subprocess.PIPE,
                          text=True) as process:
        for line in process.stdout:
            event = json.loads(line)
            if event["Action"] != "output":
                events.append(event)
            message = event.get("Output", "").strip()
            if event.get("Test") == TEST and PREFIX in message:
                rows.append(json.loads(message.split(PREFIX, 1)[1]))
                if len(rows) % 100 == 0:
                    print(f"checked {len(rows)}/{len(points)}", flush=True)
            elif "G4_ERROR " in message:
                print(message, file=sys.stderr)
        code = process.wait()
    if code or not complete(events):
        where = f"after {len(rows)}/{len(points)} cases"
        if len(rows) < len(points):
            where = f"at {case_id(len(rows) + 1)} ({points[len(rows)]})"
        raise ValueError(f"Go test failed or incomplete {where}, exit={code}")
    return rows


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--seed", type=int, default=20261227)
    parser.add_argument("--full", action="store_true", help="1,000 kills, default 10")
    parser.add_argument("--race", action="store_true")
    mode = parser.add_mutually_exclusive_group(required=True)
    mode.add_argument("--out", type=Path)
    mode.add_argument("--verify", type=Path, help="recheck a saved report offline")
    args = parser.parse_args()
    if args.verify:
        try:
            report = json.loads(args.verify.read_text(encoding="utf-8"))
            summary = verify(report)
            if args.full and summary["kills"] != 1000:
                raise ValueError("smoke report is not a full run")
            if args.race and report["manifest"]["race"] is not True:
                raise ValueError("report was not run under race detection")
        except (OSError, KeyError, TypeError, ValueError) as exc:
            sys.exit(f"invalid report: {exc}")
        print(json.dumps(summary, sort_keys=True))
        return
    if not os.getenv("LAIAI_PG_TEST_DSN"):
        parser.error("LAIAI_PG_TEST_DSN must select the isolated local test database")
    if not args.out.parent.is_dir() or args.out.exists():
        parser.error("--out must name a new file in an existing directory")
    points = plan(1000 if args.full else 10, args.seed)

    def read(*cmd):
        return subprocess.check_output(cmd, text=True, cwd=ROOT).strip()

    manifest = dict(
        started=datetime.now(timezone.utc).isoformat(), seed=args.seed, race=args.race,
        commit=read("git", "rev-parse", "HEAD"), dirty=bool(read("git", "status", "--porcelain")),
        go=read("go", "version"), pg="16/local-unix", vendor="loopback-fixture",
        plan_sha256=plan_digest(points),
    )
    try:
        rows = run(points, args.race)
        summary = audit(points, rows)
    except ValueError as exc:
        sys.exit(str(exc))
    manifest["finished"] = datetime.now(timezone.utc).isoformat()
    with args.out.open("x", encoding="utf-8") as stream:
        json.dump(dict(manifest=manifest, summary=summary, cases=rows), stream,
                  sort_keys=True, separators=(",", ":"))
        stream.write("\n")
    print(json.dumps(summary, sort_keys=True))


if __name__ == "__main__":
    main()
