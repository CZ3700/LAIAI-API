"""Run an E05 suite that does not natively save raw proof events."""
import argparse
import json
from pathlib import Path
import subprocess
import sys

from join import GROUPS, check_events, decode, module, require


def retain(events, marker):
    rows = []
    for event in events:
        row = {key: event[key] for key in ("Action", "Package", "Test") if key in event}
        if row["Action"] == "output" and marker in event["Output"]:
            row["Output"] = marker + json.dumps(decode(event["Output"].partition(marker)[2]))
        elif row["Action"] not in ("run", "pass", "skip", "fail"):
            continue
        rows.append(row)
    return rows


def collect(name, inventory, out):
    # Reuse the stricter loopback DSN check before calling either older collector.
    module("host").local_env()
    runner = module(name)
    report = runner.report
    retained = []

    def archive_report(routes, events):
        results = report(routes, events)
        retained.extend(retain(events, GROUPS[name][-1]))
        check_events(name, retained)
        require(report(routes, retained) == results, "filtered proof changed measured results")
        return results

    # This private import lives for one run. Preserve the collector's own Go
    # invocation, inventory checks, report, tables and summary without editing it.
    runner.report = archive_report
    runner.run(inventory, out)
    require(retained, f"{name} did not emit evidence")
    with (out / "events.jsonl").open("x", encoding="utf-8") as dst:
        for event in retained:
            dst.write(json.dumps(event) + "\n")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("group", choices=("creative", "alibaba"))
    parser.add_argument("inventory", type=Path)
    parser.add_argument("out", type=Path)
    args = parser.parse_args()
    try:
        collect(args.group, args.inventory, args.out)
    except (ValueError, KeyError, OSError, subprocess.CalledProcessError) as exc:
        sys.exit(str(exc))
