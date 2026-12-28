"""Independent, offline G4 soak evidence checks. Standard library only."""
import argparse
import hashlib
import json
import re
import subprocess
import sys
from datetime import datetime, timezone
from pathlib import Path

DRAIN = ("redis_leases", "task_leases", "delivery_leases", "pending_deliveries",
         "holds", "held_accounts", "quota_mismatch", "unfinished", "bad_captures",
         "bad_tasks", "dropped", "attempt_drops", "bad_logs", "in_flight",
         "active", "queued", "dispatches_in_flight")
CAPACITY = dict(total=12, reserve_interactive=0, org=8, target=8, interactive=0, long=0,
                media=4, poll=2, ws_connections=2, ws_responses=2, queue_ms=0,
                shared=True, lease_ms=0, nodes=0, node=0)
SCOPE = "test server + gateway + worker + recorder + sampler"
MODELS = {"chat": "test-model", "turn": "gpt-realtime", "task_create": "seedance-test"}
IDENTITY = re.compile(r"(?:log|tsk)_[0-7][0-9a-hjkmnp-tv-z]{25}")
TASK_FIELDS = {"task", "task_request_id", "reads", "foreign", "digest"}


def require(test, why):
    if not test:
        raise ValueError(why)


def unique_fields(pairs):
    mapping = dict(pairs)
    require(len(mapping) == len(pairs), "duplicate JSON field")
    return mapping


def integers(row, *keys):
    # bool and integral floats compare equal to integers in Python.
    for key in keys:
        require(type(row.get(key)) is int and 0 <= row[key] < 2**63, "invalid count or time: " + key)


def valid_id(value, prefix):
    return isinstance(value, str) and value.startswith(prefix) and IDENTITY.fullmatch(value)


def check_manifest(manifest, load, expected_commit):
    if expected_commit is None:
        expected_commit = subprocess.check_output(
            ["git", "rev-parse", "HEAD"], cwd=Path(__file__).resolve().parent, text=True).strip()
    require(re.fullmatch("[a-f0-9]{40}", expected_commit) and expected_commit != "0" * 40
            and manifest["commit"] == expected_commit and manifest["dirty"] is False,
            "expected clean checkout of the specified commit")
    integers(manifest, "procs", "seconds")
    require(manifest["go"] == "go1.26.10" and manifest["procs"] == 2 and
            re.fullmatch(r"(darwin|linux)/(arm64|amd64)", manifest["platform"]) and
            manifest["scope"] == SCOPE, "unexpected toolchain or scope")
    capacity = manifest["capacity"]
    require(capacity == CAPACITY and all(type(capacity[k]) is type(v) for k, v in CAPACITY.items()),
            "unexpected gateway capacity")
    start = manifest["start"]
    require(re.fullmatch(r"\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(?:\.\d{1,9})?Z", start),
            "expected UTC start timestamp")
    # Go encodes between zero and nine fractional digits. Compare at the
    # driver's UnixMilli precision without rounding the manifest upward.
    stamp, _, fraction = start[:-1].partition(".")
    utc = datetime.strptime(stamp, "%Y-%m-%dT%H:%M:%S").replace(tzinfo=timezone.utc)
    start_ms = int(utc.timestamp()) * 1000 + int((fraction + "000")[:3])
    require(0 < start_ms <= load["start_ms"] < start_ms + 5000, "inconsistent server start")


def long_run(mode, seconds, elapsed):
    valid = {"smoke": 90, "24h": 86400, "72h": 259200}
    require(type(seconds) is int and type(elapsed) is int, "non-integer duration")
    drill = mode == "drill" and 900 <= seconds <= 3600 and seconds % 60 == 0
    require(drill or valid.get(mode) == seconds, "invalid mode or duration")
    require(0 <= elapsed - seconds * 1000 < 5000, "truncated or suspended load")
    return mode in ("24h", "72h")


def clocks(manifest, load, drain):
    integers(manifest, "pid")
    integers(load, "pid", "start_ms", "stop_ms", "elapsed_ms")
    integers(drain, "elapsed_ms")
    require(manifest["pid"] != load["pid"] and 0 < manifest["pid"] < 2**31 and 0 < load["pid"] < 2**31,
            "load driver must run in another process")
    elapsed = load["elapsed_ms"]
    wall = load["stop_ms"] - load["start_ms"]
    long_run(manifest["mode"], manifest["seconds"], wall)
    require(0 <= drain["elapsed_ms"] - elapsed < 5000, "inconsistent server clock")
    return long_run(manifest["mode"], manifest["seconds"], elapsed)


def growth(totals, width=1):
    # Compare integer totals for equal-length windows. Rounded means can
    # incorrectly turn growth of exactly 10% into a threshold violation.
    rising = totals[-1] > totals[0] and all(a <= b for a, b in zip(totals, totals[1:]))
    over = totals[-1] * 10 > totals[0] * 11
    return dict(means=[n / width for n in totals], growth_pct=round((totals[-1] / totals[0] - 1) * 100, 4),
                monotonic=rising, above_limit=over, review=rising or over)


def resources(rows, seconds, long):
    interval = 30 if long else 5
    require(len(rows) == seconds // interval, "resource sample count")
    fields = ("heap_live", "goroutines", "fd")
    for i, row in enumerate(rows):
        integers(row, "at_ms", "leases", *fields)
        require(0 <= row["at_ms"] - (2500 + i * interval * 1000) < 2000, "resource clock gap")
        require(all(row[k] > 0 for k in fields), "bad resource sample")
        require(0 < row["leases"] <= CAPACITY["total"], "invalid live shared lease count")
    # Full profiles use complete UTC-independent elapsed hours. Six short
    # windows are diagnostics only and must never stand in for hourly means.
    width = 3600 // interval if long else len(rows) // 6
    return {k: growth([sum(r[k] for r in rows[i:i + width])
                       for i in range(0, len(rows), width)], width) for k in fields}


def phases(rows):
    bands = [dict(slots=2 - i % 2, cycles=0, peak=0, waited=0) for i in range(7)]
    for i, row in enumerate(rows):
        integers(row, "seq", "limit", "peak", "waited")
        p = sum(i * 100 >= x * len(rows) for x in (20, 30, 45, 55, 70, 80))
        band = bands[p]
        require(row["seq"] == i and row["limit"] == band["slots"], "capacity schedule")
        require(1 <= row["peak"] <= row["limit"] and row["waited"] in (0, 1), "upstream capacity")
        band["cycles"] += 1
        band["peak"] = max(band["peak"], row["peak"])
        band["waited"] += row["waited"]
    for band in bands:
        require(band["slots"] == band["peak"], "no observed recovery")
        require((band["slots"] == 1) == (band["waited"] > 0), "no observed cut")
    return bands


def drained(row):
    for key in DRAIN:
        require(type(row.get(key)) is int and row[key] == 0, "drain " + key)


def actions(client, upstream, orgs):
    require(isinstance(orgs, list) and len(orgs) == 2 and orgs[0] != orgs[1] and
            all(type(org) is int and 0 < org < 2**63 for org in orgs), "two organizations required")
    expected = {}
    task_ids = set()
    session = None
    for i, (row, wire) in enumerate(zip(client, upstream)):
        integers(row, "seq", "at_ms", "end_ms")
        integers(wire, "seq", "unexpected", "json", "sse", "ws", "creates", "polls", "downloads")
        require(i == row["seq"] == wire["seq"] and 0 <= row["at_ms"] - i * 5000 < 1000
                and row["at_ms"] < row["end_ms"] <= i * 5000 + 4500, "late or skipped cycle")
        require(wire["unexpected"] == 0 and wire["json"] == wire["sse"] == wire["ws"] == 1,
                "unexpected upstream action")
        media = int(i % 2 == 0)
        require(wire["creates"] == wire["polls"] == wire["downloads"] == media,
                "upstream media replay or omission")

        def expect(key, org, op, stream, attempt=1, total=1, remote=None):
            log = row[key]
            require(valid_id(log, "tsk_" if remote else "log_") and (log, attempt) not in expected,
                    "missing or repeated request identity")
            request = log
            if remote:
                request = row.get("task_request_id")
                require(valid_id(request, "tsk_") and log != request
                        and log not in task_ids and request not in task_ids,
                        "missing, repeated or conflated task identity")
                task_ids.update((log, request))
            expected[log, attempt] = (org, op, stream, total, remote, MODELS[op], request)

        expect("json", orgs[0], "chat", False)
        expect("sse", orgs[1], "chat", True)
        if i % 120 == 0:
            session = row["ws"]
        require(session == row["ws"], "unplanned socket replacement")
        expect("ws", orgs[(i // 120) % 2], "turn", True, 1 + i % 120, min(120, len(client) - i // 120 * 120))
        if media:
            integers(row, "reads", "foreign")
            tag = f"g4-{i:06d}"
            digest = hashlib.sha256((f"synthetic/{tag}\n" * 32).encode()).hexdigest()
            require(row["digest"] == digest and row["foreign"] == 404 and
                    2 <= row["reads"] <= 1 + (row["end_ms"] - row["at_ms"]) // 250,
                    "wrong file, tenant or polling evidence")
            expect("task", orgs[(i // 2) % 2], "task_create", False, remote="remote-" + tag)
        else:
            require(TASK_FIELDS.isdisjoint(row), "unexpected task on non-media cycle")
    return expected


def records(root, name, hashes):
    path = root / (name + ".jsonl")
    digest = hashlib.sha256()
    with path.open("rb") as src:
        for line in src:
            digest.update(line)
            yield json.loads(line, object_pairs_hook=unique_fields)
    hashes[path.name] = digest.hexdigest()


def verify(root, expected_commit=None):
    require(not (root / "failed.json").exists(), "interrupted soak driver")
    hashes = {}

    def document(name):
        path = root / (name + ".json")
        raw = path.read_bytes()
        hashes[path.name] = hashlib.sha256(raw).hexdigest()
        return json.loads(raw, object_pairs_hook=unique_fields)

    manifest, load, drain = (document(name) for name in ("manifest", "load", "drain"))
    unexpected = document("unexpected")
    integers(unexpected, "count")
    require(unexpected == {"count": 0, "samples": []}, "unexpected origin activity")
    mode, seconds = manifest["mode"], manifest["seconds"]
    long = clocks(manifest, load, drain)
    check_manifest(manifest, load, expected_commit)
    drained(drain)
    integers(load, "cycles")
    integers(drain, "tasks", "runs", "steps", "artifacts", "total_holds", "logs")
    cycles = seconds // 5
    client, upstream = [list(records(root, name, hashes)) for name in ("client", "upstream")]
    require(len(client) == len(upstream) == load["cycles"] == cycles, "cycle count")
    bands = phases(upstream)
    expected = actions(client, upstream, manifest["orgs"])
    tasks = cycles // 2
    sessions = (cycles + 119) // 120
    require(drain["tasks"] == drain["runs"] == drain["steps"] == drain["artifacts"] == tasks, "task count")
    require(drain["total_holds"] == len(expected) == 3 * cycles + tasks and
            drain["logs"] == 2 * cycles + sessions + tasks, "hold, log or attempt count")
    for row in records(root, "attempts", hashes):
        integers(row, "org_id", "attempt", "attempts")
        key = row["log_id"], row["attempt"]
        want = expected.pop(key, None)
        require(type(row["stream"]) is bool and
                want == (row["org_id"], row["operation"], row["stream"], row["attempts"],
                         row["remote"], row["model"], row["request_id"]),
                "wrong gateway attempt, owner, model or request binding")
        task = row["operation"] == "task_create"
        require(row["terminal"] == "completed" and row["delivery"] == ("available" if task else "delivered"),
                "missing gateway completion or delivery")
    require(not expected, "missing attempts")
    curves = resources(list(records(root, "samples", hashes)), seconds, long)
    review = [k for k, v in curves.items() if v["review"]]
    status = "SHORT_ONLY"
    if long:
        status = "REVIEW_AND_RERUN" if review else "PASS"
    return dict(profile=mode, seconds=seconds, elapsed_ms=load["elapsed_ms"], cycles=cycles,
                commit=manifest["commit"], sha256=hashes,
                sessions=sessions, tasks=tasks, attempts=3 * cycles + tasks, phases=bands,
                window_seconds=3600 if long else seconds // 6, resources=curves,
                diagnostics=review, drain=drain, wrong_deliveries=0,
                status=status, long_soak_passed=long and not review)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("directory", type=Path)
    parser.add_argument("--record", action="store_true")
    parser.add_argument("--expected-commit", help="full trusted Git SHA, defaults to the verifier checkout HEAD")
    args = parser.parse_args()
    result = verify(args.directory, args.expected_commit)
    summary = args.directory / "summary.json"
    if args.record:
        with summary.open("x") as dst:
            json.dump(result, dst, indent=2)
    else:
        recorded = json.loads(summary.read_bytes(), object_pairs_hook=unique_fields)
        require(json.dumps(recorded, sort_keys=True) == json.dumps(result, sort_keys=True), "summary mismatch")
    print(result["profile"], result["status"], result["cycles"], "cycles", result["diagnostics"])
    if result["status"] == "REVIEW_AND_RERUN":
        sys.exit(1)
