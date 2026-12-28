"""Audit the interleaved two-stream and four-stream worker trial."""

import argparse
import hashlib
import json
from pathlib import Path
import re
import sys

sys.path.insert(0, str(Path(__file__).resolve().parent))
import trial


def header_ok(header, rounds):
    fixed = dict(format=1, processors=2, rounds=rounds, events=500, budget_ns=10_000_000)
    return (
        type(header) is dict
        and set(header) == {*fixed, "worker", "go", "os", "arch"}
        and all(type(header[k]) is int and header[k] == v for k, v in fixed.items())
        and all(isinstance(header[k], str) and header[k] for k in ("worker", "go", "os", "arch"))
        and re.fullmatch("[0-9a-f]{64}", header["worker"]) is not None
    )


def summarize(rows, rounds=1000):
    if len(rows) != 1 + 2 * rounds or not header_ok(rows[0], rounds):
        raise ValueError("wrong run length or trial settings")
    streams = {"two": [], "four_primary": [], "four_extra": []}
    comparisons = dict.fromkeys(("both", "only_two", "only_four", "neither"), 0)
    status = {
        (True, True): "both",
        (True, False): "only_two",
        (False, True): "only_four",
        (False, False): "neither",
    }
    interruptions = []
    slow = dict.fromkeys(streams, 0)
    for i in range(1, rounds + 1):
        widths = (2, 4) if i % 2 else (4, 2)
        for index, width in enumerate(widths):
            group = rows[2 * i - 1 + index]
            if type(group) is not list or len(group) != width:
                raise ValueError("missing or reordered group")
            for lane, row in enumerate(group, start=1):
                if (
                    type(row) is not dict
                    or type(row.get("lane")) is not int
                    or row["lane"] != lane
                    or row.get("round") != i
                ):
                    raise ValueError("wrong stream")
                bucket = "two" if width == 2 else ("four_primary" if lane <= 2 else "four_extra")
                # The original independent two-lane verifier also applies to
                # lanes 3 and 4, after checking the original lane explicitly.
                sample = row if lane <= 2 else {**row, "lane": lane - 2}
                trial.validate(sample, len(streams[bucket]))
                streams[bucket].append(sample)
                ns = row["event_ns"]
                slow[bucket] += sum(x > rows[0]["budget_ns"] for x in ns)
                if row["verdict"] != "ok":
                    interruptions.append(
                        dict(
                            round=i,
                            width=width,
                            lane=lane,
                            step=len(ns),
                            verdict=row["verdict"],
                            ns=ns[-1] if ns else row["open_ns"],
                        )
                    )
        for j in (-2, -1):
            a = streams["two"][j]["verdict"] == "ok"
            b = streams["four_primary"][j]["verdict"] == "ok"
            comparisons[status[a, b]] += 1
    return dict(
        settings=rows[0],
        paired_streams=comparisons,
        passed=not interruptions,
        interruptions=interruptions,
        wall_over_budget=slow,
        **{key: trial.summarize(v, rounds=rounds) for key, v in streams.items()},
    )


if __name__ == "__main__":
    parser = argparse.ArgumentParser()
    parser.add_argument("file", type=Path)
    args = parser.parse_args()
    data = args.file.read_bytes()
    report = summarize([trial.decode(line) for line in data.splitlines()])
    report["sha256"] = hashlib.sha256(data).hexdigest()
    print(json.dumps(report, sort_keys=True))
    raise SystemExit(0 if report["passed"] else 1)
