"""Recompute E10 evidence using only the Python standard library."""

import argparse
import json
import math
import re
from collections import defaultdict
from pathlib import Path
from statistics import median

MODES = ("proxy", "convert", "observe", "plugin")
TESTS = (
    "TestE10ByteParity", "TestE10EarlyResponseDoesNotRecycleLiveUpload",
    "TestE10RawControl", "TestE10ProfileContracts",
    *(f"TestE10ProfileContracts/{mode}" for mode in MODES),
)
SAMPLES = ("cpu", "alloc_space", "alloc_objects", "inuse_space")
BENCHMARKS = (
    "BenchmarkOpenAISSEPipe", "BenchmarkOpenAIBuildRequestRaw_32K",
    "BenchmarkOpenAIBuildRequestMarshal_32K", "BenchmarkSnapCacheReadParallel",
    "BenchmarkE10Allocation/copy", "BenchmarkE10Allocation/current",
    *(f"BenchmarkE10Profile/{mode}/{family}" for mode in MODES for family in ("SSE", "Cache", "Request32K")),
)


def run_sizes(smoke):
    if type(smoke) is not bool:
        raise ValueError("invalid run mode")
    return (1, 64) if smoke else (10, 4096)


def p95(values):
    ordered = sorted(values)
    return ordered[(95 * len(ordered) - 1) // 100]


def passed(path):
    lines = path.read_text().splitlines()
    if lines.count("PASS") != 1 or any("FAIL" in line or "SKIP" in line for line in lines):
        raise ValueError(f"{path.name}: missing PASS, failed or skipped")
    return lines


def benchmarks(path, names, repeats, pairs=0):
    rows = defaultdict(list)
    expected = {"ns/op", "B/op", "allocs/op"}
    if pairs:
        expected.update({"copy-p95-ns", "current-p95-ns"})
    for line in passed(path):
        if not line.startswith("Benchmark"):
            continue
        case, iterations, *tokens = line.split()
        name, _, cpu = case.rpartition("-")
        count = int(iterations)
        if cpu != "2" or name not in names or count < 1 or (pairs and count != pairs):
            raise ValueError(f"{case}: unexpected benchmark, CPU or iteration count")
        metrics = dict(zip(tokens[1::2], map(float, tokens[::2])))
        if (set(metrics) != expected or len(tokens) != 2 * len(expected)
                or not all(math.isfinite(x) and x >= 0 for x in metrics.values()) or not metrics["ns/op"]):
            raise ValueError(f"{case}: malformed measurements")
        rows[name].append(metrics)
    for name in names:
        if len(rows[name]) != repeats:
            raise ValueError(f"{name}: {len(rows[name])} rows, expected {repeats}")
    return rows


def check_profiles(root):
    for mode in MODES:
        cases = [case for case in BENCHMARKS if f"/{mode}/" in case]
        benchmarks(root / f"{mode}.txt", cases, 1)
        for suffix in ("cpu", "mem"):
            path = root / f"{mode}-{suffix}.pprof"
            if not path.stat().st_size:
                raise ValueError(f"{path.name}: empty profile")
        for kind in SAMPLES:
            path = root / f"{mode}-{kind}.txt"
            if f"Type: {kind}" not in path.read_text().splitlines():
                raise ValueError(f"{path.name}: wrong sample index")


def latency(root, repeats, pairs):
    paired = benchmarks(root / "paired.txt", ("BenchmarkE10Paired",), repeats, pairs)["BenchmarkE10Paired"]
    reported = [(row["copy-p95-ns"], row["current-p95-ns"]) for row in paired]
    pooled = [[], []]
    checked = []
    for path in root.glob("pairs-*.json"):
        data = json.loads(path.read_text())
        if (not isinstance(data, list) or len(data) != 2
                or any(not isinstance(side, list) or len(side) != pairs for side in data)
                or any(type(n) is not int or n <= 0 for side in data for n in side)):
            raise ValueError(f"{path.name}: invalid latency samples")
        checked.append((p95(data[0]), p95(data[1])))
        for total, side in zip(pooled, data):
            total.extend(side)
    if sorted(checked) != sorted(reported):
        raise ValueError("raw paired samples disagree with Go P95 values")

    return tuple(map(p95, pooled))


def analyze(root):
    config = json.loads((root / "run.json").read_text())
    smoke = config["smoke"]
    repeats, pairs = run_sizes(smoke)
    tests = [m[1] for line in passed(root / "tests.txt") if (m := re.match(r"\s*--- PASS: (\S+)", line))]
    for test in TESTS:
        if tests.count(test) != 1:
            raise ValueError(f"{test}: expected exactly one pass")

    if not smoke or config.get("profiles"):
        check_profiles(root)
    rows = benchmarks(root / "bench.txt", BENCHMARKS, repeats)
    medians = {name: {key: median(row[key] for row in series) for key in series[0]}
               for name, series in rows.items()}
    before = medians["BenchmarkE10Allocation/copy"]
    current = medians["BenchmarkE10Allocation/current"]
    if min(before["B/op"], current["B/op"], before["allocs/op"], current["allocs/op"]) <= 0:
        raise ValueError("empty allocation measurement")

    old_tail, new_tail = latency(root, repeats, pairs)
    enough = current["B/op"] * 5 <= before["B/op"] * 4
    status = "PASS" if enough and new_tail <= old_tail else "FAIL"
    return {
        "status": "SMOKE" if smoke else status,
        "repeats": repeats,
        "pairs_per_repeat": pairs,
        "bytes_reduction_pct": round(100 * (1 - current["B/op"] / before["B/op"]), 3),
        "allocs_reduction_pct": round(100 * (1 - current["allocs/op"] / before["allocs/op"]), 3),
        "copy_p95_ns": old_tail,
        "current_p95_ns": new_tail,
        "median": medians,
    }


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("directory", type=Path)
    args = parser.parse_args()
    report = analyze(args.directory)
    print(json.dumps(report, sort_keys=True, indent=2))
    raise SystemExit(report["status"] == "FAIL")
