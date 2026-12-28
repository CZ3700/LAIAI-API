"""Recompute the fixed E02 stream trial, keeping failed and incomplete streams."""
import argparse
from collections import Counter
from hashlib import sha256
import json
from pathlib import Path


def decode(raw):
    def unique(items):
        obj = dict(items)
        if len(obj) != len(items):
            raise ValueError("duplicate event key")
        return obj
    return json.loads(raw, object_pairs_hook=unique)


def quantiles(ns):
    if not ns:
        return None
    ns.sort()
    return {key: ns[(len(ns) * per_mille - 1) // 1000]
            for key, per_mille in (("p50", 500), ("p95", 950), ("p99", 990), ("p999", 999), ("max", 1000))}


def validate(o, index):
    fields = {"round", "lane", "verdict", "open_ns", "event_ns", "delivered"}
    if type(o) is not dict or o.keys() != fields:
        raise ValueError("invalid sample fields")
    if (any(type(o[k]) is not int for k in ("round", "lane", "open_ns", "delivered"))
            or (o["round"], o["lane"]) != (index // 2 + 1, index % 2 + 1)
            or o["open_ns"] <= 0 or o["delivered"] < 0):
        raise ValueError("invalid stream identity or counts")
    events = o["event_ns"]
    if type(events) is not list or len(events) > 500 or any(type(n) is not int or n <= 0 for n in events):
        raise ValueError("invalid timings")
    verdict = o["verdict"]
    if verdict == "ok" and len(events) == o["delivered"] == 500:
        return
    if verdict == "open" and len(events) == o["delivered"] == 0:
        return
    if verdict in ("timeout", "transform", "mismatch") and len(events) == o["delivered"] + 1:
        return
    raise ValueError("inconsistent termination")


def summarize(rows, rounds=1000):
    if len(rows) != 2 * rounds:
        raise ValueError("incomplete or extended run")
    for index, o in enumerate(rows):
        validate(o, index)
    counts = Counter(o["verdict"] for o in rows)
    samples = [n for o in rows for n in o["event_ns"]]
    failed = [o["verdict"] != "ok" for o in rows]
    return {
        "rounds": rounds, "verdicts": dict(counts), "passed": not any(failed),
        "both_interrupted": sum(a and b for a, b in zip(failed[::2], failed[1::2])),
        "rounds_interrupted": sum(a or b for a, b in zip(failed[::2], failed[1::2])),
        "events_attempted": len(samples), "events_delivered": sum(o["delivered"] for o in rows),
        "elapsed_ns": quantiles(samples), "open_ns": quantiles([o["open_ns"] for o in rows]),
    }


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("file", type=Path)
    args = parser.parse_args()
    raw = args.file.read_bytes()
    summary = summarize([decode(line) for line in raw.splitlines()])
    summary["sha256"] = sha256(raw).hexdigest()
    print(json.dumps(summary, sort_keys=True))
    return 0 if summary["passed"] else 1


if __name__ == "__main__":
    raise SystemExit(main())
