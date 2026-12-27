"""Independent, offline G4 soak evidence checks. Standard library only."""
import hashlib
import json
import sys
from pathlib import Path
from statistics import mean

DRAIN = ("redis_leases", "task_leases", "delivery_leases", "pending_deliveries",
         "holds", "held_accounts", "quota_mismatch", "unfinished", "bad_captures",
         "bad_tasks", "dropped", "attempt_drops", "bad_logs", "in_flight",
         "active", "queued", "dispatches_in_flight")


def require(test, why):
    if not test:
        raise ValueError(why)


def long_run(mode, seconds, elapsed):
    valid = {"smoke": 90, "24h": 86400, "72h": 259200}
    drill = mode == "drill" and 900 <= seconds <= 3600 and seconds % 60 == 0
    require(drill or valid.get(mode) == seconds, "invalid mode or duration")
    require(0 <= elapsed - seconds * 1000 < 5000, "truncated or suspended load")
    return mode in ("24h", "72h")


def clocks(manifest, load, drain):
    require(manifest["pid"] != load["pid"] and min(manifest["pid"], load["pid"]) > 0,
            "load driver must run in another process")
    elapsed = load["elapsed_ms"]
    wall = load["stop_ms"] - load["start_ms"]
    require(abs(elapsed - wall) < 5000 and 0 <= drain["elapsed_ms"] - elapsed < 5000,
            "inconsistent elapsed clocks or suspended host")
    return long_run(manifest["mode"], manifest["seconds"], elapsed)


def growth(means):
    # Flat plateaus are allowed in an otherwise non-decreasing series.
    rising = means[-1] > means[0] and all(a <= b for a, b in zip(means, means[1:]))
    over = means[-1] * 10 > means[0] * 11
    return dict(means=means, growth_pct=round((means[-1] / means[0] - 1) * 100, 4),
                monotonic=rising, above_limit=over, review=rising or over)


def resources(rows, seconds, long):
    interval = 30 if long else 5
    require(len(rows) == seconds // interval, "resource sample count")
    fields = ("heap_live", "goroutines", "fd")
    for i, row in enumerate(rows):
        require(0 <= row["at_ms"] - (2500 + i * interval * 1000) < 2000, "resource clock gap")
        require(all(type(row[k]) is int and row[k] > 0 for k in fields), "bad resource sample")
        require(row["leases"] > 0, "missing live shared lease")
    # Full profiles use complete UTC-independent elapsed hours. Six short
    # windows are diagnostics only and must never stand in for hourly means.
    width = 3600 // interval if long else len(rows) // 6
    return {k: growth([mean(r[k] for r in rows[i:i + width])
                       for i in range(0, len(rows), width)]) for k in fields}


def phases(rows):
    bands = [dict(slots=2 - i % 2, cycles=0, peak=0, waited=0) for i in range(7)]
    for i, row in enumerate(rows):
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
    require(len(orgs) == len(set(orgs)) == 2, "two organizations required")
    expected = {}
    session = None
    for i, (row, wire) in enumerate(zip(client, upstream)):
        require(i == row["seq"] == wire["seq"] and 0 <= row["at_ms"] - i * 5000 < 1000
                and row["at_ms"] < row["end_ms"] < (i + 1) * 5000, "late or skipped cycle")
        require(wire["unexpected"] == 0 and wire["json"] == wire["sse"] == wire["ws"] == 1,
                "unexpected upstream action")
        media = int(i % 2 == 0)
        require(wire["creates"] == wire["polls"] == wire["downloads"] == media,
                "upstream media replay or omission")

        def expect(key, org, op, stream, attempt=1, total=1, remote=None):
            log = row[key]
            prefix = "tsk_" if remote else "log_"
            require(isinstance(log, str) and log.startswith(prefix) and (log, attempt) not in expected,
                    "missing or repeated request identity")
            expected[log, attempt] = (org, op, stream, total, remote)

        expect("json", orgs[0], "chat", False)
        expect("sse", orgs[1], "chat", True)
        if i % 120 == 0:
            session = row["ws"]
        require(session == row["ws"], "unplanned socket replacement")
        expect("ws", orgs[(i // 120) % 2], "turn", True, 1 + i % 120, min(120, len(client) - i // 120 * 120))
        if media:
            tag = f"g4-{i:06d}"
            digest = hashlib.sha256((f"synthetic/{tag}\n" * 32).encode()).hexdigest()
            require(row["digest"] == digest and row["foreign"] == 404 and row["reads"] >= 2,
                    "wrong file, tenant or polling evidence")
            expect("task", orgs[(i // 2) % 2], "task_create", False, remote="remote-" + tag)
    return expected


def records(root, name):
    with (root / (name + ".jsonl")).open() as src:
        for line in src:
            yield json.loads(line)


def verify(root):
    manifest, load, drain = (json.loads((root / (name + ".json")).read_text())
                             for name in ("manifest", "load", "drain"))
    mode, seconds = manifest["mode"], manifest["seconds"]
    long = clocks(manifest, load, drain)
    drained(drain)
    cycles = seconds // 5
    client, upstream = [list(records(root, name)) for name in ("client", "upstream")]
    require(len(client) == len(upstream) == load["cycles"] == cycles, "cycle count")
    bands = phases(upstream)
    expected = actions(client, upstream, manifest["orgs"])
    tasks = cycles // 2
    sessions = (cycles + 119) // 120
    require(drain["tasks"] == drain["runs"] == drain["steps"] == drain["artifacts"] == tasks, "task count")
    require(drain["total_holds"] == len(expected) == 3 * cycles + tasks and
            drain["logs"] == 2 * cycles + sessions + tasks, "hold, log or attempt count")
    for row in records(root, "attempts"):
        key = row["log_id"], row["attempt"]
        want = expected.pop(key, None)
        require(want == (row["org_id"], row["operation"], row["stream"], row["attempts"], row["remote"]),
                "wrong gateway attempt, owner or remote binding")
        task = row["operation"] == "task_create"
        require(row["request_id"] and (task or row["request_id"] == row["log_id"]) and
                row["terminal"] == "completed" and row["delivery"] == ("available" if task else "delivered"),
                "missing gateway completion or delivery")
    require(not expected, "missing attempts")
    curves = resources(list(records(root, "samples")), seconds, long)
    review = [k for k, v in curves.items() if v["review"]]
    status = "SHORT_ONLY"
    if long:
        status = "REVIEW_AND_RERUN" if review else "PASS"
    return dict(profile=mode, seconds=seconds, elapsed_ms=load["elapsed_ms"], cycles=cycles,
                sessions=sessions, tasks=tasks, attempts=3 * cycles + tasks, phases=bands,
                window_seconds=3600 if long else seconds // 6, resources=curves,
                diagnostics=review, drain=drain, wrong_deliveries=0,
                status=status,
                long_soak_passed=long and not review)


if __name__ == "__main__":
    directory = Path(sys.argv[1])
    result = verify(directory)
    if sys.argv[2:] == ["--record"]:
        with (directory / "summary.json").open("x") as dst:
            json.dump(result, dst, indent=2)
    else:
        require(json.loads((directory / "summary.json").read_text()) == result, "summary mismatch")
    print(result["profile"], result["status"], result["cycles"], "cycles", result["diagnostics"])
    if result["status"] == "REVIEW_AND_RERUN":
        sys.exit(1)
