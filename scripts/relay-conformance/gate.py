#!/usr/bin/env python3
"""Enforce the signed-off relay test inventory against Go's JSON event stream."""
import argparse
import csv
from collections import Counter, defaultdict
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
POLL_SAMPLE = re.compile(r"[ \t]*media_m03_test\.go:[1-9][0-9]{0,6}: POLL_SAMPLE "
                         r"p95_ns=([1-9][0-9]{0,10}) max_ns=([1-9][0-9]{0,10})\n?")
# Fixed 24 baseline selectors plus 89 kernel selectors. A renamed case
# requires review of the original assertion, even if its group size matches.
CASESET = "61783191863b4ed5d25456caecac6005ee7bbd1d92ca507edf42e9d8d383c33d"
GROUPS = {f"{prefix}{n:02}" for prefix, count in (("P", 13), ("R", 14), ("M", 14), ("E", 10))
          for n in range(1, count + 1)} | {"G1"}
# These regressions need a real, disposable database. Keep their results and
# digest independent of the original 24 + 89 comparison cases.
PG_REGRESSIONS = (
    ("usage", "server", "TestPGDailyRecoveryScopes"),
    ("usage", "server", "TestPGRecorderDailyVisibility"),
    ("usage", "server", "TestPGRecorderDailyRepairAfterWriteFailure"),
    ("migration", "server", "TestPGMigrationSession"),
    ("migration", "server", "TestPGVerifyStartupDoesNotMigrate"),
    ("scheduler", "server", "TestM03PollMaintenance"),
    ("ownership", "server", "TestM02AdmissionAfterWait"),
    ("ownership", "server", "TestM03PollCommitAfterWait"),
    ("ownership", "server", "TestM03RenewAfterWait"),
    ("ownership", "server", "TestM05DeliveryAfterWait"),
    ("ownership", "server", "TestP04ResponseAfterWait"),
    ("ownership", "server", "TestM07AssetDispatchAfterWait"),
    ("ownership", "server", "TestM05DeliveryBeforeSend"),
    ("scheduler", "server", "TestM03LockedSibling"),
    ("scheduler", "server", "TestM03BatchTail"),
    ("scheduler", "server", "TestM03ProgressWrite"),
    ("settlement", "server", "TestM13JournalReceipt"),
    ("settlement", "server", "TestPGUsagePosting"),
    ("settlement", "server", "TestR14PGReserveUsage"),
    ("settlement", "server", "TestR14PGReserveUsageBoundary"),
    ("settlement", "server", "TestR14PGReserveUsageRace"),
    ("settlement", "server", "TestR14PGReserveUsageAbort"),
    ("dispatch", "relay", "TestPGCredentialRefreshLease"),
    ("dispatch", "relay", "TestE10DispatchPrimaryAuthority"),
    ("dispatch", "relay", "TestE10PGDispatchEnrollment"),
)


def inventory_digest(rows):
    canonical = "".join("\t".join(row) + "\n" for row in sorted(rows))
    return sha256(canonical.encode()).hexdigest()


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
    if inventory_digest(rows) != CASESET:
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


class TestEvents:
    """Count go test events without persisting log lines or subtest inputs."""

    def __init__(self):
        self.counts = {key: Counter() for key in ("packages", "top", "child")}
        self.failed_packages = set()
        self.failed_tests = set()
        self.signals = defaultdict(set)
        self.frames = defaultdict(list)
        self.tracing = set()
        self.children = Counter()
        self.orders = {}
        self.sites = defaultdict(list)
        self.failures = []
        self.poll_sample = None
        self.poll_count = 0
        self.poll_result = None

    def _locations(self, pkg, test, action, output):
        # Subtest names may contain inputs. Keep only a run ordinal and
        # locations in real repository tests. Never copy an assertion body.
        parent, _, child = test.partition("/")
        if not re.fullmatch(r"Test[A-Za-z0-9_]+", parent):
            return
        key = (pkg, test)
        if (key in self.orders and pkg == MODULE + "server"
                and test == "TestM03Leases/1000_without_wakeups"):
            if action == "output" and (sample := POLL_SAMPLE.fullmatch(output)):
                self.poll_count += 1
                self.poll_sample = dict(p95=int(sample[1]), maximum=int(sample[2]))
            if action in ("pass", "fail") and self.poll_count == 1:
                if self.poll_sample["p95"] <= self.poll_sample["maximum"]:
                    self.poll_result = self.poll_sample
        if action == "run" and child:
            self.children[pkg, parent] += 1
            self.orders[key] = self.children[pkg, parent]
        elif action == "output":
            m = re.match(r"^\s*([A-Za-z0-9_]+_test\.go):([1-9][0-9]{0,6}):", output)
            if not m or len(self.sites[key]) >= 8:
                return
            relative = pkg.removeprefix("github.com/laiai/laiai-next/")
            location = f"{m[1]}:{m[2]}"
            if ".." not in relative and location not in self.sites[key] and (ROOT / relative / m[1]).is_file():
                self.sites[key].append(location)
        elif action in ("fail", "pass", "skip"):
            sites = self.sites.pop(key, [])
            order = self.orders.pop(key, -1 if child else 0)
            if action == "fail":
                self.failures.append(dict(package=pkg, test=parent, child=order, sites=sites))

    def _output(self, pkg, text):
        line = text.strip()
        if line == "WARNING: DATA RACE":
            self.signals[pkg].add("data-race")
            self.tracing.add(pkg)
        elif line == "testing: race detected outside of test execution":
            self.signals[pkg].add("race-outside-test")
        elif line == "==================":
            self.tracing.discard(pkg)
        elif line.startswith("panic: test timed out"):
            self.signals[pkg].add("test-timeout")
        elif line.startswith(("panic:", "fatal error:")):
            self.signals[pkg].add("panic")
        elif line.startswith("*** Test I/O incomplete"):
            self.signals[pkg].add("io-incomplete")
        elif line.startswith("signal: "):
            self.signals[pkg].add("signal")
        elif pkg in self.tracing and len(self.frames[pkg]) < 64:
            frame = re.search(r"/((?:core|relay)/(?:\w+/)*\w+\.go:\d+)(?: \+0x[0-9a-f]+)?$", line)
            if frame and frame[1] not in self.frames[pkg]:
                self.frames[pkg].append(frame[1])

    def read(self, events):
        for event in events:
            pkg = event.get("Package", "")
            if not re.fullmatch(r"github\.com/laiai/laiai-next/(?:core|relay)(?:/[\w.-]+)*", pkg):
                continue
            test, action = event.get("Test", ""), event.get("Action")
            if test:
                self._locations(pkg, test, action, event.get("Output", ""))
            if action == "output":
                self._output(pkg, event.get("Output", ""))
                continue
            if action not in {"start", "run", "pause", "cont", "pass", "skip", "fail"}:
                continue
            bucket = "packages" if not test else "child" if "/" in test else "top"
            self.counts[bucket][action] += 1
            if action == "fail":
                (self.failed_tests if test else self.failed_packages).add(pkg)
            yield event

    def summary(self):
        return dict(counts=self.counts, failures=self.failures, m03_poll_ns=self.poll_result,
                    packages_without_failed_test=sorted(self.failed_packages - self.failed_tests),
                    signals={k: sorted(v) for k, v in self.signals.items()},
                    race_frames=dict(self.frames))


def test_command(cases, race, workspace):
    cmd = ["go", "test", "-tags=sonic", "-count=1", "-json"]
    if race:
        cmd.append("-race")
    if workspace:
        return cmd + ["-timeout=85m", "-p=2", "./core/...", "./relay/..."]
    packages = sorted({"./core/internal/" + p for _, p, _ in cases})
    names = "|".join(t for _, _, t in cases)
    return cmd + ["-timeout=20m", "-run", "^(" + names + ")$"] + packages


def main():
    parser = argparse.ArgumentParser()
    scope = parser.add_mutually_exclusive_group()
    scope.add_argument("--items", nargs="+", choices=sorted(GROUPS))
    scope.add_argument("--workspace", action="store_true", help="run both Go modules including unlisted tests")
    scope.add_argument("--pg-regressions", action="store_true", help="run the additional PostgreSQL regression suite")
    parser.add_argument("--out", type=Path, help="write only statuses and version, never raw test logs")
    parser.add_argument("--race", action="store_true")
    args = parser.parse_args()
    if not args.items and not os.getenv("LAIAI_PG_TEST_DSN"):
        parser.error("this run needs a disposable LAIAI_PG_TEST_DSN")
    if args.pg_regressions:
        cases = PG_REGRESSIONS
        scope_name, digest = "pg-regressions", inventory_digest(cases)
    else:
        cases = [row for row in inventory() if not args.items or row[0] in args.items]
        scope_name = "selected" if args.items else "workspace" if args.workspace else "full"
        digest = CASESET
    cmd = test_command(cases, args.race, args.workspace)
    # Keep test keys and payloads out of CI artifacts. Client replays have
    # their own isolated environments. In particular never run live smoke.
    env = {k: v for k, v in os.environ.items()
           if not k.startswith("LAIAI_SMOKE_") and k not in
           {"LAIAI_DSN", "DATABASE_URL", "REDIS_URL", "LAIAI_LIVE_MUX_TEST"}}
    if args.workspace:
        env = {k: v for k, v in env.items() if not k.startswith("LAIAI_") or
               k in {"LAIAI_PG_TEST_DSN", "LAIAI_TEST_CADDY"}}
    events = TestEvents()
    with subprocess.Popen(cmd, cwd=ROOT, stdout=subprocess.PIPE, env=env) as proc:
        results = report(cases, events.read(json.loads(line) for line in proc.stdout))
    results["passed"] = results["passed"] and proc.returncode == 0 and not events.failed_packages
    results.update(events.summary(), exit=proc.returncode, caddy=env.get("LAIAI_TEST_CADDY") == "1",
                   scope=scope_name, inventory_sha256=digest, time=datetime.now(timezone.utc).isoformat(), race=args.race,
                   go=subprocess.check_output(["go", "version"], cwd=ROOT, text=True).strip())
    if (ROOT / ".git").exists():
        results["revision"] = subprocess.check_output(
            ["git", "rev-parse", "HEAD"], cwd=ROOT, text=True).strip()
        results["dirty"] = bool(subprocess.check_output(
            ["git", "status", "--porcelain"], cwd=ROOT))
    if args.out:
        args.out.write_text(json.dumps(results, indent=2) + "\n", encoding="utf-8")
    failures = [c for c in results["cases"] if c["state"] != "pass"]
    # The CI job normally runs without --out. Keep the same allowlisted
    # locations and child ordinals, never Go output or subtest labels.
    timing = results["m03_poll_ns"]
    if timing:
        print(f"m03-poll tasks=1000 slots=16 p95_ns={timing['p95']} max_ns={timing['maximum']}")
    for failure in results["failures"]:
        sites = ",".join(failure["sites"]) or "-"
        print(f"{failure['package']}/{failure['test']} child={failure['child']} sites={sites}",
              file=sys.stderr)
    for package in results["packages_without_failed_test"]:
        print(package, "package failure without failed test", results["signals"].get(package, []), file=sys.stderr)
    for case in failures:
        print("{item} {package}/{test} {state}".format(**case), file=sys.stderr)
    print(f"{results['scope']} {len(cases)-len(failures)}/{len(cases)} "
          f"{'PASS' if results['passed'] else 'FAIL'}")
    return 0 if results["passed"] else 1


if __name__ == "__main__":
    sys.exit(main())
