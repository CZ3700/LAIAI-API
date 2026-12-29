"""Summarize a closed four-group R14 archive without running another gateway."""

import argparse
from collections import Counter, defaultdict
from hashlib import sha256
import json
import math
import os
from pathlib import Path
import subprocess
import sys

import suite
from suite import GROUPS, replay, require

sys.path.insert(0, str(suite.ROOT))
import benchmark_gate as gate

DELAYS = ("first_ms", "first_byte_ms", "last_byte_ms", "completed_ms", "interframe_ms", "lag_ms")
QUANTILES = ("50", "95", "99")
COSTS = ("cpu_seconds_per_10k", "allocations_per_request", "bytes_per_request")
PEAKS = ("peak_rss", "peak", "goroutines", "fds")
RATES = ("goodput_per_second", "target_correct")
OUTCOMES = {"on_time", "late_valid", "http_error", "invalid_content", "no_response", "not_started"}
TOTALS = ("attempts", "upstream_received", "rejected", "lag_violations", "bad_writes")
# Never reduce the simultaneous interval family when a field is unavailable.
CELLS = len(GROUPS) * len(replay.SCENES) * len(replay.PHASES) * len(replay.ARMS)
FAMILY = CELLS * (len(DELAYS) * len(QUANTILES) + len(COSTS) + len(PEAKS) + len(RATES))


def measures(stats, nodes, missing):
    values = {f"{key}_p{q}": stats[key][q] for key in DELAYS for q in QUANTILES}
    res = stats["resources"]
    if res is not None:
        require(len(res["nodes"]) == nodes, "node count changed")
    # A counter reset invalidates deltas, even if the sum across nodes is positive.
    for key in COSTS:
        values[key] = res[key] if res and "resource clock or counter reset" not in missing else None
    for key in PEAKS:
        samples = [r[key] for r in res["nodes"]] if res else []
        values["max_node_" + key] = max(samples) if samples and None not in samples else None
    for key in RATES:
        values[key] = stats[key]
    for key, v in values.items():
        require(v is None or type(v) in (int, float) and math.isfinite(v) and v >= 0,
                f"invalid measurement {key}")
    rate = values["target_correct"]
    require((rate is None and stats["upstream_received"] == 0) or
            (rate is not None and rate <= 1 and stats["upstream_received"] > 0),
            "invalid target ratio")
    return values


def summarize(items, nodes):
    require(len(items) == 20 and nodes in (1, 2), "expected twenty windows on one or two nodes")
    samples = defaultdict(list)
    totals = Counter()
    complete = Counter()
    known = missing = 0
    for item in items:
        row, stats = item["row"], item["stats"]
        require(row["requests"] == 1000 and row["p95_ms"] == stats["first_ms"]["95"],
                "changed denominator or first content timing")
        missing += bool(item["missing"])
        delivery = stats["completion"]
        if delivery is not None:
            require(set(delivery) == OUTCOMES and
                    all(type(n) is int and n >= 0 for n in delivery.values()) and
                    sum(delivery.values()) == row["requests"] and delivery["on_time"] == row["successes"],
                    "client completion mismatch")
            complete.update(delivery)
            known += 1
        for key in TOTALS:
            require(type(stats[key]) is int and stats[key] >= 0, f"invalid counter {key}")
            totals[key] += stats[key]
        for key, v in measures(stats, nodes, item["missing"]).items():
            series = samples[key]
            if v is not None:
                series.append(v)
    metrics = {}
    for key, values in samples.items():
        result = dict(observed=len(values))
        if len(values) == len(items):
            result.update(gate.interval(values, FAMILY))
        metrics[key] = result
    return dict(**totals, offered=sum(i["row"]["requests"] for i in items),
                completion_windows=known, completion=complete if known == len(items) else None,
                missing_windows=missing, metrics=metrics)


def summarize_group(reg, pairs):
    settings = reg["settings"]
    plans = suite.plans(settings)
    require(reg["plans"] == plans and len(pairs) == len(plans), "incomplete or reordered group")
    require(len({p["workload_id"] for p in pairs}) == len(pairs), "reused workload")
    cells = defaultdict(list)
    for plan, pair in zip(plans, pairs):
        require(set(pair["arms"]) == set(replay.ARMS), "missing or additional arm")
        for arm, item in pair["arms"].items():
            row = item["row"]
            require(row["arm"] == arm and row["workload_id"] == pair["workload_id"] and
                    all(row[k] == plan[k] for k in ("scene", "phase", "round")), "pair mismatch")
            cells[row["scene"], row["phase"], arm].append(item)
    return [dict(scene=s, phase=p,
                 arms={arm: summarize(cells[s, p, arm], settings["nodes"]) for arm in replay.ARMS})
            for s in replay.SCENES for p in replay.PHASES]


def code(results):
    require(set(results) == set(GROUPS), "expected four results")
    require(all(v["verdict"] in ("lead", "parity", "failed", "insufficient") for v in results.values()),
            "unknown verdict")
    if any(v["violations"] or v["verdict"] == "failed" for v in results.values()):
        return 1
    if any(v["missing"] or v["verdict"] == "insufficient" for v in results.values()):
        return 2
    return 0


def snapshot(folder):
    return [replay.digest(folder / "blocks" / f"{i:04d}" / "pair.json") for i in range(200)]


def read_group(folder, before, registration):
    reg = suite.read_registration(folder)
    require(replay.fingerprint(reg) == registration, "registration changed during verification")
    pairs = []
    for i, expected in enumerate(before):
        data = (folder / "blocks" / f"{i:04d}" / "pair.json").read_bytes()
        require(sha256(data).hexdigest() == expected, "pair changed during verification")
        pairs.append(json.loads(data))
    return summarize_group(reg, pairs)


def report(out, cal):
    subprocess.run([sys.executable, "-B", suite.ladder.__file__, "--out", cal, "--verify"], check=True)
    meta = suite.sealed_suite(out, cal)
    require(all(suite.read_registration(out / g)["revisions"] == meta["revisions"] for g in GROUPS),
            "different revisions across groups")
    seal = replay.fingerprint(meta)
    require(replay.fingerprint(suite.read(out / "suite.json")) == seal, "changed study seal")
    groups = {}
    results = {}
    for name in GROUPS:
        folder = out / name
        before = snapshot(folder)
        results[name] = suite.verified_result(out, name)
        rows = read_group(folder, before, meta["groups"][name]["registration"])
        groups[name] = dict(windows=replay.fingerprint(before), strata=rows)
    require(replay.fingerprint(suite.sealed_suite(out, cal)) == seal, "seal changed during verification")
    review = dict(suite=seal, results=results, scope=suite.SCOPE)
    require(suite.read(out / "review.json") == review, "original review differs")
    return dict(schema="r14-observations-v1", revisions=meta["revisions"],
                review=review, exit=code(results), family=FAMILY, groups=groups)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--out", required=True, type=Path, help="existing short study directory")
    parser.add_argument("--calibration", required=True, type=Path)
    parser.add_argument("--report", required=True, type=Path, help="new JSON file outside both archives")
    a = parser.parse_args()
    os.umask(0o077)
    require(not any(a.report.resolve().is_relative_to(p.resolve()) for p in (a.out, a.calibration)),
            "report must be outside the evidence")
    result = report(a.out, a.calibration)
    payload = json.dumps(result, sort_keys=True, allow_nan=False, separators=(",", ":")) + "\n"
    with a.report.open("x", encoding="utf-8") as output:
        output.write(payload)
    print("Observed", CELLS, "cells. Original review exit", result["exit"])
    return result["exit"]


if __name__ == "__main__":
    try:
        sys.exit(main())
    except (OSError, ValueError, RuntimeError, KeyError, TypeError, subprocess.CalledProcessError) as e:
        print("Archive check could not complete:", e, file=sys.stderr)
        sys.exit(3)
