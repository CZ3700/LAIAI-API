#!/usr/bin/env python3
"""Run short and sustained G4 outages against private Unix sockets."""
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
CASES = ("redis", "postgres", "redis-renewal", "postgres-renewal")
PREFIX = "G4_DEP "


def expected(name):
    def artifact(owner):
        case = f"deps-{name}-{owner}".encode()
        return sha256((b"g4-fixture-v1\0" + case) * 64).hexdigest()

    sustained = name.endswith("-renewal")
    count = 1 if sustained else 2
    fields = dict(
        name=name, reason="coordinator" if name.startswith("redis") else "database",
        initial=[200, 200], live=[200, 200], ready=[503, 503], recovered=[200, 200],
        blocked=[503] * (4 if sustained else 2), accepted=[202] * count,
        pg_usage=[1, 1, count], redis_usage=[1, 1, count], epoch_delta=1,
        leases=0, backlog=0, vendor_pending=0, wrong_signatures_rejected=count,
        status=["succeeded"] * count, effect=["accepted"] * count,
        posts=[1] * count, polls=[2] if sustained else [3, 1], events=[1] * count,
        captures=[1] * count, attempts=[1] * count, downloads=[1] * count, hooks=[1] * count,
        artifact=[artifact(owner) for owner in "ab"[:count]],
    )
    if sustained:
        fields.update(late_ready=[503, 503])
    else:
        fields.update(live_poll=1, stale_writes=0, revision_delta=0)
    if name.startswith("redis"):
        fields.update(reservation_epochs=[2, 4] if sustained else [2],
                      reservation_live=0, reservation_admitted=0, reservation_view=404,
                      reservation_resolution="expired" if sustained else "reused")
    if name == "postgres":
        pending = ["queued", "confirming", "acceptance_unknown"]
        fields.update(receipt_phase="confirming", receipt_reason="acceptance_unknown",
                      receipt_stored="dispatching", receipt_ready=[503, 503], receipt_recovered=[200, 200],
                      receipt_get=pending, receipt_retry=pending)
    return fields


def check_renewal(row):
    pg = row["name"] == "postgres-renewal"
    if row["pg_ttl_ms"] > 30000 or row["redis_ttl_ms"] > 15000:
        raise ValueError("unexpected initial TTL")
    lower, upper = (9000, 11500) if pg else (4000, 6500)
    if not lower <= row["cancel_ms"] <= upper:
        raise ValueError("missing cancellation at the lost renewal")
    times = [4000, 6500, 9000, 11500, 16500]
    if pg:
        times.append(30300)
        slots = ["original", "renewed", "renewed", "gone", "gone", "gone"]
        leases = ["held"] * 5 + ["expired"]
    else:
        slots = ["original"] * 4 + ["gone"]
        leases = ["held"] + ["released"] * 4
    samples = row["observations"]
    if not isinstance(samples, list) or len(samples) != len(times):
        raise ValueError("missing lease observations")
    for sample, at, slot, lease in zip(samples, times, slots, leases):
        if (not isinstance(sample, dict) or set(sample) != {"ms", "redis", "pg"}
                or type(sample["ms"]) is not int or not at <= sample["ms"] < at + 1000
                or sample["redis"] != slot or sample["pg"] != lease):
            raise ValueError(f"incorrect observation near {at} ms")
    if (samples[4]["ms"] > row["cut_ms"] or row["cut_ms"] >= row["pg_ttl_ms"]
            or samples[-1]["ms"] > row["cut_ms"] + row["recovery_ms"]):
        raise ValueError("samples inconsistent with outage and recovery")


def audit(rows):
    if not isinstance(rows, list) or len(rows) != len(CASES):
        raise ValueError("require short and sustained outages for both stores")
    seen = set()
    for name, row in zip(CASES, rows):
        want = expected(name)
        minima = dict(sockets=2, refused=2, cut_ms=0, recovery_ms=0)
        extra = {"event_hashes"}
        if name == "postgres":
            minima.update(receipt_sockets=2, receipt_refused=2, receipt_ms=0)
        if name.endswith("-renewal"):
            minima.update(cut_ms=16500, pg_ttl_ms=28000, redis_ttl_ms=13000, cancel_ms=4000)
            extra.add("observations")
        if not isinstance(row, dict) or row.keys() != want.keys() | minima.keys() | extra:
            raise ValueError(f"{name}: incomplete or unexpected evidence")
        for field, value in want.items():
            if json.dumps(row[field]) != json.dumps(value):
                raise ValueError(f"{name}: mismatch in {field}")
        for field, minimum in minima.items():
            if type(row[field]) is not int or row[field] < minimum:
                raise ValueError(f"{name}: invalid {field}")
        if name == "postgres" and row["receipt_ms"] > row["recovery_ms"]:
            raise ValueError("receipt outage extends beyond observed recovery")
        if "observations" in row:
            check_renewal(row)
        events = row["event_hashes"]
        if not isinstance(events, list) or len(events) != len(row["posts"]):
            raise ValueError(f"{name}: missing events")
        for event in events:
            if not isinstance(event, str) or not re.fullmatch(r"[0-9a-f]{64}", event) or event in seen:
                raise ValueError(f"{name}: invalid or repeated event")
            seen.add(event)
    return dict(dependencies=len({r["reason"] for r in rows}),
                outages=len(rows) + sum("receipt_phase" in r for r in rows), events=len(seen),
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


def read(*cmd):
    return subprocess.check_output(cmd, cwd=ROOT, text=True).strip()


def check_manifest(manifest, commit):
    if not isinstance(manifest, dict) or set(manifest) != {
            "commit", "dirty", "go", "pg", "redis", "started", "finished",
            "gateways", "race", "create_rpm"}:
        raise ValueError("missing or unexpected manifest fields")
    if (manifest["dirty"] is not False or manifest["race"] is not True
            or any(type(manifest[k]) is not int or manifest[k] != 2 for k in ("gateways", "create_rpm"))):
        raise ValueError("dirty build or invalid experiment settings")
    patterns = {
        "commit": r"[a-f0-9]{40}",
        "go": r"go version go1\.26\.10 [a-z0-9]+/[a-z0-9]+",
        "pg": r"postgres \(PostgreSQL\) 16\.[0-9]+(?: \([^\r\n]+\))?",
        "redis": (r"Redis server v=7\.[0-9]+\.[0-9]+ sha=[a-f0-9]{8,40}:[01] "
                  r"malloc=[a-zA-Z0-9_.-]+ bits=(?:32|64) build=[a-f0-9]{1,16}"),
    }
    for key, pattern in patterns.items():
        if not isinstance(manifest[key], str) or not re.fullmatch(pattern, manifest[key]):
            raise ValueError(f"invalid {key} identity")
    if manifest["commit"] == "0" * 40 or manifest["commit"] != commit:
        raise ValueError("report does not match the requested Git commit")
    times = []
    for key in ("started", "finished"):
        stamp = manifest[key]
        if not isinstance(stamp, str) or not re.fullmatch(r"[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}\.[0-9]{6}\+00:00", stamp):
            raise ValueError(f"invalid UTC field: {key}")
        times.append(datetime.fromisoformat(stamp))
    if times[1] <= times[0]:
        raise ValueError("timestamps out of order")
    return (times[1] - times[0]).total_seconds()


def verify(report, commit=None):
    if not isinstance(report, dict) or set(report) != {"cases", "summary", "manifest"}:
        raise ValueError("invalid report fields")
    if commit is None:
        commit = read("git", "rev-parse", "HEAD")
    seconds = check_manifest(report["manifest"], commit)
    summary = audit(report["cases"])
    if (json.dumps(report["summary"], sort_keys=True) != json.dumps(summary, sort_keys=True)
            or seconds * 1000 < sum(r["cut_ms"] + r["recovery_ms"] for r in report["cases"])):
        raise ValueError("invalid summary or impossible run duration")
    return summary


def decode_report(raw):
    def unique(pairs):
        fields = dict(pairs)
        if len(fields) != len(pairs):
            raise ValueError("duplicate report field")
        return fields

    return json.loads(raw, object_pairs_hook=unique)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    mode = parser.add_mutually_exclusive_group(required=True)
    mode.add_argument("--out", type=Path)
    mode.add_argument("--verify", type=Path)
    parser.add_argument("--commit", help="independent expected 40-hex Git revision for --verify (default HEAD)")
    args = parser.parse_args()
    if args.verify:
        report = decode_report(args.verify.read_text(encoding="utf-8"))
        print(json.dumps(verify(report, args.commit)))
        return
    if args.commit is not None:
        parser.error("--commit applies only to --verify")
    if not args.out.parent.is_dir() or args.out.exists():
        parser.error("choose a new --out file in an existing directory")

    if read("git", "status", "--porcelain", "--untracked-files=all"):
        parser.error("require a clean test checkout")
    manifest = dict(started=datetime.now(timezone.utc).isoformat(timespec="microseconds"), race=True,
                    commit=read("git", "rev-parse", "HEAD"), dirty=False,
                    go=read("go", "version"), pg=read("postgres", "--version"),
                    redis=read("redis-server", "--version"), gateways=2, create_rpm=2)
    rows = run()
    summary = audit(rows)
    manifest["finished"] = datetime.now(timezone.utc).isoformat(timespec="microseconds")
    manifest["dirty"] = bool(read("git", "status", "--porcelain", "--untracked-files=all"))
    report = dict(manifest=manifest, cases=rows, summary=summary)
    verify(report)
    with args.out.open("x", encoding="utf-8") as stream:
        json.dump(report, stream, sort_keys=True)
        stream.write("\n")
    print(json.dumps(summary, sort_keys=True))


if __name__ == "__main__":
    try:
        main()
    except (KeyError, OSError, TypeError, ValueError, subprocess.CalledProcessError) as error:
        sys.exit(str(error))
