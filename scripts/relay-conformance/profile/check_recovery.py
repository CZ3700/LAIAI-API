"""Require complete settlement and records on both sides of a capacity experiment."""

import argparse
import json
from pathlib import Path
import subprocess
import sys

CHECKER = Path(__file__).with_name("capacity.py")
MODES = ("limited", "single", "coalesced")
TRIALS = {"study": "--reserve-study", "burst": "--reserve-burst", "pair": "--gateway-pair"}


def counts(report, trial):
    if trial == "study":
        groups = report["windows"].values()
    else:
        groups = [report]
    return {arm: sum(g[arm]["complete"] for g in groups) for arm in ("ordinary", "reserved")}


def check(candidate, trial, prefix):
    # capacity.py re-derives all counters from raw observations, verifies
    # revision and fixture hashes, and rejects missing or repeated trials.
    result = {}
    for mode in MODES:
        command = [
            sys.executable,
            "-I",
            "-B",
            str(CHECKER),
            "--candidate",
            str(candidate),
            TRIALS[trial],
            mode,
            "--out",
            f"{prefix}-{mode}.json",
            "--verify",
            "--diagnose",
        ]
        summary = json.loads(subprocess.check_output(command))
        result[mode] = dict(samples=summary["samples"], **counts(summary, trial))
    return result


def passed(rows):
    return set(rows) == set(MODES) and all(
        x["ordinary"] == x["reserved"] == x["samples"] > 0 for x in rows.values()
    )


if __name__ == "__main__":
    parser = argparse.ArgumentParser()
    parser.add_argument("--candidate", required=True, type=Path)
    parser.add_argument("--trial", required=True, choices=TRIALS)
    parser.add_argument("--prefix", required=True, type=Path)
    args = parser.parse_args()
    rows = check(args.candidate, args.trial, args.prefix)
    print(json.dumps(dict(trial=args.trial, results=rows, passed=passed(rows)), sort_keys=True))
    if not passed(rows):
        raise SystemExit(1)
