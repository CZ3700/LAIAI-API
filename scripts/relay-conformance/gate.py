#!/usr/bin/env python3
"""Enforce the signed-off relay test inventory against Go's JSON event stream."""
import argparse
import csv
from collections import Counter
from datetime import datetime, timezone
from hashlib import sha256
import json
import os
from pathlib import Path
import re
import subprocess
import sys

HERE = Path(__file__).resolve().parent
ROOT = HERE.parents[1]
MODULE = "github.com/laiai/laiai-next/core/internal/"
# Fixed 24 baseline selectors plus 89 kernel selectors. A renamed case
# requires review of the original assertion, even if its group size matches.
CASESET = "61783191863b4ed5d25456caecac6005ee7bbd1d92ca507edf42e9d8d383c33d"
GROUPS = {f"{prefix}{n:02}" for prefix, count in (("P", 13), ("R", 14), ("M", 14), ("E", 10))
          for n in range(1, count + 1)} | {"G1"}


def inventory():
    with (HERE / "cases.tsv").open(encoding="utf-8") as f:
        rows = list(csv.reader(f, delimiter="\t"))[1:]
    if (len(rows) != 113 or sum(row[0] == "G1" for row in rows) != 24
            or {row[0] for row in rows} != GROUPS
            or len({(p, t) for _, p, t in rows}) != len(rows)):
        raise ValueError("invalid test inventory (expected 24 baseline and 89 kernel cases)")
    for group, package, test in rows:
        if (not re.fullmatch("[a-z]+", package) or not re.fullmatch("Test[A-Za-z0-9_]+", test)
                or (group != "G1" and not test.startswith("Test" + group))):
            raise ValueError(f"invalid selector {group}/{package}/{test}")
    canonical = "".join("\t".join(row) + "\n" for row in sorted(rows))
    if sha256(canonical.encode()).hexdigest() != CASESET:
        raise ValueError("relay case inventory changed")
    return rows


def report(rows, events):
    wanted = {(p, test) for _, p, test in rows}
    runs, passes = Counter(), Counter()
    packages, blocked = Counter(), set()
    for event in events:
        package = event.get("Package", "")
        if not package.startswith(MODULE):
            continue
        p = package[len(MODULE):]
        action, test = event.get("Action"), event.get("Test", "")
        if not test:
            if action == "pass":
                packages[p] += 1
            if action in ("skip", "fail"):
                blocked.add(p)
            continue
        key = p, test.split("/", 1)[0]
        if key not in wanted:
            continue
        if action in {"run", "pass"} and (packages[p] or passes[key]):
            blocked.add(key)
        if action == "run":
            runs[p, test] += 1
        elif action == "pass":
            if runs[p, test] != 1 or runs[key] != 1:
                blocked.add(key)
            passes[p, test] += 1
        elif action in ("skip", "fail"):
            blocked.add(key)
    for p, test in runs.keys() | passes.keys():
        if runs[p, test] != 1 or passes[p, test] != 1:
            blocked.add((p, test.split("/", 1)[0]))
    checks = []
    for group, p, test in rows:
        state = "pass"
        if not runs[p, test]:
            state = "missing"
        elif (p, test) in blocked or not passes[p, test]:
            state = "failed-or-incomplete"
        elif p in blocked or packages[p] != 1:
            state = "package-incomplete"
        checks.append(dict(item=group, package=p, test=test, state=state))
    return dict(passed=bool(checks) and all(c["state"] == "pass" for c in checks), cases=checks)


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--items", nargs="+", choices=sorted(GROUPS))
    parser.add_argument("--out", type=Path, help="write only statuses and version, never raw test logs")
    parser.add_argument("--race", action="store_true")
    args = parser.parse_args()
    if not args.items and not os.getenv("LAIAI_PG_TEST_DSN"):
        parser.error("a full run needs a disposable LAIAI_PG_TEST_DSN")
    cases = [row for row in inventory() if not args.items or row[0] in args.items]
    packages = sorted({"./core/internal/" + p for _, p, _ in cases})
    names = "|".join(t for _, _, t in cases)
    cmd = ["go", "test", "-tags=sonic", "-count=1", "-timeout=20m", "-json",
           "-run", "^(" + names + ")$"]
    if args.race:
        cmd.append("-race")
    # Keep test keys and payloads out of CI artifacts. Client replays have
    # their own isolated environments. In particular never run live smoke.
    env = {k: v for k, v in os.environ.items()
           if not k.startswith("LAIAI_SMOKE_") and k not in
           {"LAIAI_DSN", "DATABASE_URL", "REDIS_URL", "LAIAI_LIVE_MUX_TEST"}}
    with subprocess.Popen(cmd + packages, cwd=ROOT, stdout=subprocess.PIPE, env=env) as proc:
        results = report(cases, (json.loads(line) for line in proc.stdout))
    results["passed"] = results["passed"] and proc.returncode == 0
    results.update(scope="selected" if args.items else "full",
                   inventory_sha256=CASESET, time=datetime.now(timezone.utc).isoformat(), race=args.race,
                   go=subprocess.check_output(["go", "version"], cwd=ROOT, text=True).strip())
    if (ROOT / ".git").exists():
        results["revision"] = subprocess.check_output(
            ["git", "rev-parse", "HEAD"], cwd=ROOT, text=True).strip()
        results["dirty"] = bool(subprocess.check_output(
            ["git", "status", "--porcelain"], cwd=ROOT))
    if args.out:
        args.out.write_text(json.dumps(results, indent=2) + "\n", encoding="utf-8")
    failures = [c for c in results["cases"] if c["state"] != "pass"]
    for case in failures:
        print("{item} {package}/{test} {state}".format(**case), file=sys.stderr)
    print(f"{results['scope']} {len(cases)-len(failures)}/{len(cases)} "
          f"{'PASS' if results['passed'] else 'FAIL'}")
    return 0 if results["passed"] else 1


if __name__ == "__main__":
    sys.exit(main())
