"""Recheck E02 paired delivery and cgroup counters. Never runs or reconfigures a gateway."""

import argparse
import hashlib
import json
import re
from collections import Counter, defaultdict
from pathlib import Path

PACKAGE = "github.com/laiai/laiai-next/core/internal/server"
TOP = "TestE02AdapterBoundary"
WORKER = TOP + "/worker"
CHILDREN = (WORKER, TOP + "/missing-policy", TOP + "/grants")
STATS = ("usage_usec", "nr_periods", "nr_throttled", "throttled_usec")
LANE = re.compile(r"extensions_test\.go:\d+: adapter pair lane=org-([12]) status=([1-5]\d\d) "
                  r"sse=(true|false) verdict=(ok|invalid|incomplete|termination|mixed) prefix=(\d+)")


def require(condition, reason):
    if not condition:
        raise ValueError(reason)


def schedule():
    first = [dict(cpus=cpus, period_us=period, quota_us=2 * period, mode=mode)
             for cpus in ("0-15", "0-1") for period in (100000, 5000) for mode in ("normal", "race")]
    return first + first[::-1]


def read_pairs(raw, exit_code):
    """Consume the complete ordered event stream, including failures before any delivery."""
    require(type(exit_code) is int and exit_code in (0, 1), "invalid exit")
    pairs = []
    events = iter(json.loads(line) for line in raw.splitlines())
    lanes = {}

    def expect(name, actions):
        for row in events:
            require(row.get("Package") == PACKAGE, "unexpected package")
            action = row["Action"]
            if action == "output":
                line = row["Output"].strip()
                require("WARNING: DATA RACE" not in line, "race detector report")
                if "adapter pair lane=" in line:
                    match = LANE.fullmatch(line)
                    require(name == row.get("Test") == WORKER and match, "invalid worker observation")
                    lane, status, sse, verdict, prefix = match.groups()
                    prefix = int(prefix)
                    require(lane not in lanes and prefix <= 500, "duplicate lane or invalid prefix")
                    if verdict == "ok":
                        require((status, sse, prefix) == ("200", "true", 500), "inconsistent success")
                    lanes[lane] = (verdict, prefix)
                continue
            require(row.get("Test") == name and action in actions, "missing or unexpected test event")
            return action
        raise ValueError("truncated test stream")

    expect(None, ("start",))
    for _ in range(4):
        lanes.clear()
        expect(TOP, ("run",))
        states = {}
        for child in CHILDREN:
            expect(child, ("run",))
            states[child] = expect(child, ("pass", "fail"))
        passed = expect(TOP, ("pass", "fail")) == "pass"
        require(passed == all(s == "pass" for s in states.values()), "top-level verdict mismatch")
        complete = sum(verdict == "ok" for verdict, _ in lanes.values())
        require(states[WORKER] == "fail" or complete == 2, "successful worker lacks two full streams")
        # A failed worker can have delivered both streams and failed a later check.
        pairs.append(dict(passed=passed, complete=complete, states=states,
                          prefix=[lanes[k][1] if k in lanes else None for k in ("1", "2")],
                          verdict=[lanes[k][0] if k in lanes else None for k in ("1", "2")]))
    outcome = expect(None, ("pass", "fail"))
    require(not any(True for _ in events), "trailing events")
    require((outcome == "fail") == bool(exit_code) == any(not r["passed"] for r in pairs),
            "inconsistent package or exit status")
    return pairs


def cpu_delta(before, after):
    for sample in (before, after):
        require(set(sample) == set(STATS), "incomplete CPU counters")
        require(all(type(x) is int and x >= 0 for x in sample.values()), "invalid CPU counters")
    diff = {k: after[k] - before[k] for k in STATS}
    require(min(diff.values()) >= 0 and diff["usage_usec"] > 0, "CPU counters reset or inactive")
    return diff


def verify(folder, records):
    plan = schedule()
    require(len(records) == len(plan), "missing or extra commands")
    require({p.name for p in folder.glob("*.jsonl")} == {f"{i:02}.jsonl" for i in range(len(plan))},
            "unexpected raw log set")
    groups = defaultdict(Counter)
    seen = set()
    samples = []
    for i, (record, spec) in enumerate(zip(records, plan)):
        require(all(type(record[k]) is type(v) and record[k] == v for k, v in spec.items()), "CPU profile or order changed")
        raw = (folder / f"{i:02}.jsonl").read_bytes()
        digest = hashlib.sha256(raw).hexdigest()
        require(digest == record["sha256"] and digest not in seen, "log mismatch or reuse")
        seen.add(digest)
        delta = cpu_delta(record["before"], record["after"])
        rows = read_pairs(raw, record["exit"])
        samples.append(dict(index=i, sha256=digest, cpu=delta, rounds=rows))
        counts = groups["{cpus}/{period_us}/{mode}".format(**spec)]
        counts.update(delta)
        for row in rows:
            counts.update(pairs=int(row["passed"]), complete=row["complete"],
                          unobserved=row["prefix"].count(None), frames=sum(n for n in row["prefix"] if n is not None))
        counts["commands_passed"] += int(record["exit"] == 0)
    return dict(passed=all(v["pairs"] == 8 for v in groups.values()), groups=dict(groups), samples=samples)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    choice = parser.add_mutually_exclusive_group(required=True)
    choice.add_argument("--plan", action="store_true")
    choice.add_argument("--verify", type=Path)
    args = parser.parse_args()
    if args.plan:
        print(json.dumps(schedule()))
        return 0
    try:
        result = verify(args.verify, json.loads((args.verify / "manifest.json").read_bytes()))
    except (OSError, KeyError, ValueError, TypeError, AttributeError):
        parser.error("incomplete or inconsistent period trial")
    print(json.dumps(result, sort_keys=True))
    return 0 if result["passed"] else 1


if __name__ == "__main__":
    raise SystemExit(main())
