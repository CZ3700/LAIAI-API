"""Exercise the real PostgreSQL worker or its one-second fallback, without wake-ups."""

import argparse
from contextlib import ExitStack
from hashlib import sha256
import json
import os
from pathlib import Path
import re
import subprocess
import sys
import tempfile
from urllib.parse import urlencode

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE.parent))
from upgrade.run import ENV, require, revision, run, spawn_pg

ROOT = HERE.parents[2]
TEST = "core/internal/server/media_m03_test.go"
LOOP = "core/cmd/core/main.go"
NAME = "TestM03IdleScan"
LEAF = NAME + "/1000_without_wakeups"
ROUNDS = 4
NS = 1_000_000_000
MARK = "IDLE_SAMPLE "

# Keep the setup, first HTTP observer, advancement query and 2s assertion
# from the normal test. Only replace the trigger and add timing output.
DIRECT = """		worker.PollConcurrency = 16
		mu.Lock()
		start = time.Now()
		mu.Unlock()
		mediaSQL(t, r.db, "UPDATE task_runs SET next_due=clock_timestamp()")
		worker.PollOnce(t.Context())"""

IDLE = """		worker.PollConcurrency = 16
		mediaSQL(t, r.db, "UPDATE task_runs SET next_due=clock_timestamp()+interval '1 hour'")
		runCtx, stop := context.WithCancel(t.Context())
		defer stop()
		var steps int
		var waited, empty time.Duration
		began := time.Now()
		step := func(ctx context.Context, poll func(context.Context) int) {
			steps++
			switch steps {
			case 1:
				if count := worker.PollOnce(ctx); count != 0 {
					t.Fatalf("initial scan was not empty: %d", count)
				}
				mu.Lock()
				early := len(times)
				start = time.Now()
				empty = start.Sub(began)
				mu.Unlock()
				if early != 0 { t.Fatal("early HTTP") }
				mediaSQL(t, r.db, "UPDATE task_runs SET next_due=clock_timestamp()")
			case 2:
				waited = time.Since(start)
				if count := poll(ctx); count != 1000 { t.Fatalf("claimed %d/1000", count) }
				stop()
			default:
				t.Fatal("additional scan")
			}
		}
		HINT
		runTaskLoop(runCtx, nil, early, func(ctx context.Context) { step(ctx, worker.PollOnce) })
		if steps != 2 { t.Fatalf("steps=%d", steps) }"""

TELEMETRY = r'''t.Logf(`IDLE_SAMPLE {"entry_ns":%d,"empty_ns":%d,"count":%d,"advanced":%d,"slots":%d,"first_ns":%d,"p95_ns":%d,"max_ns":%d}`,
			waited, empty, len(times), n, worker.PollConcurrency, latencies[0], latencies[949], latencies[999])'''


def patch(main, test, probe=False):
    def one(s, before, after):
        require(s.count(before) == 1, "review M03 fixture before running")
        return s.replace(before, after)

    prefix = "func runTaskLoop("
    require(main.count(prefix) == 1, "missing or duplicate worker loop")
    start = main.index(prefix)
    loop = main[start:main.index("\n}\n", start) + 3]
    require("taskSvc.PollBoundDue(requestCtx)" in main and "runTaskLoop(ctx, taskSvc.WakeChan(), early," in main
            and all(x in loop for x in ("interval := time.Second", "interval /= 4", "time.NewTicker(interval)",
                                        "case <-wake:", "early(ctx)", "step(ctx)")),
            "worker scheduling changed")
    require(all(x in test for x in ('t.Run("1000 without wakeups"', "latencies[949] > 2*time.Second",
                                    "n != 1000", "len(times) != 1000", "poll_count=1", "attempts != 1000")), "fixture obligations changed")
    test = one(test, "import (\n", 'import (\n\t"context"\n')
    test = one(test, "func TestM03Leases(", "func " + NAME + "(")
    early = ("early := func(ctx context.Context) { step(ctx, worker.PollBoundDue) }"
             if probe else "var early func(context.Context)")
    test = one(test, DIRECT, IDLE.replace("HINT", early))
    test = one(test, "slices.Sort(latencies)", "slices.Sort(latencies)\n\t\t" + TELEMETRY)
    return test + "\n" + loop


def rows(events):
    return [json.loads(event["Output"].split(MARK, 1)[1])
            for event in events if event.get("Action") == "output" and event.get("Test") == LEAF
            and MARK in event.get("Output", "")]


def passed(samples, code, probe=False):
    keys = set("entry_ns empty_ns count advanced slots first_ns p95_ns max_ns".split())
    interval = NS // 4 if probe else NS
    return code == 0 and len(samples) == ROUNDS and all(
        isinstance(s, dict) and s.keys() == keys
        and all(type(v) is int and v >= 0 for v in s.values())
        and s["count"] == s["advanced"] == 1000 and s["slots"] == 16
        and s["entry_ns"] >= interval - 50_000_000
        and s["entry_ns"] + s["empty_ns"] >= interval - 1_000_000
        and (not probe or s["entry_ns"] + s["empty_ns"] < 2 * interval)
        and s["entry_ns"] <= s["first_ns"] <= s["p95_ns"] <= s["max_ns"]
        and s["p95_ns"] <= 2 * NS for s in samples)


def ci_postgres():
    # Only the disposable database already used by pg-migrate. Never accept
    # an arbitrary DSN or let a local run fall back to environment settings.
    service = os.getenv("PG_SERVICE", "")
    dsn = os.getenv("LAIAI_PG_TEST_DSN", "")
    target = r"postgres://laiai(?::[^@/\s?#]+)?@127\.0\.0\.1:5432/laiai_ci\?sslmode=disable"
    require(os.getenv("GITHUB_ACTIONS") == "true" and re.fullmatch("[a-f0-9]{64}", service)
            and re.fullmatch(target, dsn), "expected disposable pg-migrate service")
    return dsn, run("docker", "exec", service, "postgres", "--version")


def measure(candidate, pg_bin, race, probe):
    rev = revision(candidate, "candidate")
    go = run("go", "version", cwd=candidate)
    if pg_bin is None:
        dsn, pg = ci_postgres()
    else:
        pg = run(pg_bin / "postgres", "--version")
    require(go.startswith("go version go1.26.10 ") and "PostgreSQL) 16." in pg, "need Go 1.26.10 and PostgreSQL 16")
    data = patch((candidate / LOOP).read_text(), (candidate / TEST).read_text(), probe=probe).encode()
    with tempfile.TemporaryDirectory(prefix="idle-", dir="/tmp") as name, ExitStack() as stack:
        root = Path(name).resolve()
        if pg_bin is not None:
            spawn_pg(root, pg_bin, stack)
            dsn = "postgres://cutover@/postgres?" + urlencode(dict(host=str(root / "sock"), port=55432, sslmode="disable"))
        source, overlay = root / "scan.go", root / "overlay.json"
        source.write_bytes(data)
        overlay.write_text(json.dumps({"Replace": {str(candidate / TEST): str(source)}}))
        cmd = ["go", "test", "-tags=sonic", "-p=1", "-timeout=8m", "-json", "-count=" + str(ROUNDS),
               "-overlay=" + str(overlay), "-run", "^" + LEAF.replace("/", "$/^") + "$"]
        if race:
            cmd.append("-race")
        proc = subprocess.run([*cmd, "./core/internal/server"], cwd=candidate, stdout=subprocess.PIPE,
                              env=dict(ENV, GOMAXPROCS="3", LAIAI_PG_TEST_DSN=dsn, GIN_MODE="release"))
    events = [json.loads(line) for line in proc.stdout.splitlines()]
    samples = rows(events)
    completions = [e["Action"] for e in events
                   if e.get("Test") == LEAF and e.get("Action") in ("pass", "skip", "fail")]
    require(revision(candidate, "candidate") == rev, "candidate changed during trial")
    return dict(commit=rev, go=go, pg=pg, race=race, probe=probe, rounds=ROUNDS, exit=proc.returncode,
                samples=samples, results=completions, overlay=sha256(data).hexdigest(),
                runner=sha256(Path(__file__).read_bytes()).hexdigest(),
                passed=passed(samples, proc.returncode, probe=probe) and completions == ["pass"] * ROUNDS)


def main():
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument("--candidate", type=Path, default=ROOT)
    pg = p.add_mutually_exclusive_group(required=True)
    pg.add_argument("--pg-bin", type=Path)
    pg.add_argument("--ci-postgres", action="store_true", help="use the pg-migrate job's disposable database")
    p.add_argument("--race", action="store_true")
    p.add_argument("--probe", action="store_true",
                   help="use the PostgreSQL early bound poll, otherwise exercise the full one-second fallback")
    p.add_argument("--out", type=Path, required=True)
    a = p.parse_args()
    require(not a.out.exists() and a.out.parent.is_dir(), "use a fresh output path")
    report = measure(a.candidate.resolve(), None if a.ci_postgres else a.pg_bin.resolve(), a.race, a.probe)
    with a.out.open("x") as output:
        json.dump(report, output, indent=2)
        output.write("\n")
    print(report["results"], [s["p95_ns"] for s in report["samples"]])
    return 0 if report["passed"] else 1


if __name__ == "__main__":
    sys.exit(main())
