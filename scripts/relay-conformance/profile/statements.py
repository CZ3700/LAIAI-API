"""Compare pgx query events on the same two deterministic chat deliveries."""

from collections import Counter, defaultdict
from contextlib import ExitStack
from pathlib import Path
from statistics import median
from urllib.parse import urlencode
import argparse
import json
import re
import shutil
import subprocess
import sys
import tempfile

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE.parent))
from upgrade.run import ENV, clean_env, isolation, revision, run, spawn_pg, write_json, digest
from build import fingerprint, require

FIXTURE = HERE / "statements_test.go.txt"
SAMPLE = 32
WARM = 4
N = 2 * SAMPLE + WARM
PARTS = ("before", "after", "detached")
METADATA = f"R14_VERIFIED pairs={SAMPLE} warm={WARM} calls={N}"
QUERY_TYPES = {
    "SELECT", "INSERT", "UPDATE", "DELETE", "BEGIN", "COMMIT", "ROLLBACK",
    "SAVEPOINT", "RELEASE", "WITH", "OTHER",
}


def parse(log):
    require(log.count(METADATA) == 1 and log.count("--- PASS: TestR14StatementProfile (") == 1, "no receipt")
    raw = [json.loads(line.split("R14_SQL ", 1)[1]) for line in log.splitlines() if "R14_SQL " in line]
    summarize(raw)
    return raw


def summarize(raw):
    counts = Counter()
    spans = defaultdict(list)
    details = Counter()
    for r in raw:
        require(set(r) == {"kind", "site", "phase", "n", "us", "failed"}, "schema")
        require(type(r["n"]) is int and type(r["us"]) is int and r["us"] >= 0, "measurement")
        require(r["kind"] in QUERY_TYPES and type(r["failed"]) is bool, "kind")
        require(re.fullmatch(r"[A-Za-z0-9_./()*$\[\]-]{1,200}", r["site"]), "invalid site")
        n, phase = r["n"], r["phase"]
        require(phase in PARTS and 0 <= n <= N and (phase == "detached") == (n == 0), "sample id")
        counts[n, phase] += 1
        if 0 < n <= WARM:
            continue
        mode = ("json" if n % 2 else "sse") if n else "all"
        site = (mode, phase, r["site"], r["kind"])
        spans[site].append(r["us"])
        details[site] += r["failed"]
    totals = {}
    for parity, mode in enumerate(("sse", "json")):
        totals[mode] = {}
        for phase in ("before", "after"):
            measured = [counts[i, phase] for i in range(WARM + 1, N + 1) if i % 2 == parity]
            require(len(measured) == SAMPLE and min(measured) > 0, "no synchronous phase sample")
            totals[mode][phase] = [min(measured), median(measured), max(measured)]
    return dict(
        requests=N, warm=WARM, detached=counts[0, "detached"], synchronous=totals,
        sites=[
            dict(mode=k[0], phase=k[1], site=k[2], kind=k[3], calls=len(v), errors=details[k], median_us=median(v))
            for k, v in sorted(spans.items())
        ],
    )


def capture(src, pg_bin, label, commit):
    require(revision(src, label) == commit, "source changed")
    with tempfile.TemporaryDirectory(prefix="pgs-", dir="/tmp") as tmp, ExitStack() as stack:
        root = Path(tmp).resolve()
        dst = src / "core/internal/server/r14_statements_test.go"
        require(not dst.exists(), "overlay collision")
        write_json(root / "overlay.json", {"Replace": {str(dst): str(FIXTURE)}})
        binary = root / "profile.test"
        subprocess.run(
            ["go", "test", "-c", "-tags=sonic", "-overlay", root / "overlay.json",
             "-o", binary, "./core/internal/server"],
            cwd=src, env=ENV, check=True, timeout=600,
        )
        work = root / "core/internal/server"
        work.mkdir(parents=True)
        shutil.copytree(src / "migrations", root / "migrations")
        require(revision(src, label) == commit, "source changed during build")
        spawn_pg(root, pg_bin, stack)
        params = urlencode(dict(host=str(root / "sock"), port=55432, sslmode="disable"))
        env = {**clean_env(root), "GIN_MODE": "release", "LAIAI_PG_TEST_DSN": "postgres://cutover@/postgres?" + params}
        cmd = [
            *isolation(root, root, root), binary, "-test.v", "-test.count=1",
            "-test.run=^TestR14StatementProfile$", "-test.timeout=120s",
        ]
        proc = subprocess.run(
            cmd, env=env, cwd=work, stdin=subprocess.DEVNULL, stdout=subprocess.PIPE, stderr=subprocess.STDOUT, timeout=140,
        )
        if proc.returncode:
            sites = re.findall(rb"[\w-]+\.go(?:\.txt)?:\d+|delivery \d+ status=\d+ calls=\d+", proc.stdout)
            raise RuntimeError(f"{label} profile failure, locations {sites[-8:]}")
        rows = parse(proc.stdout.decode("utf-8", errors="replace"))
        return dict(probe=digest(binary), rows=rows, digest=fingerprint(rows), summary=summarize(rows))


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--candidate", required=True, type=Path)
    parser.add_argument("--laiai-base", required=True, type=Path)
    parser.add_argument("--pg-bin", type=Path)
    parser.add_argument("--out", required=True, type=Path)
    parser.add_argument("--verify", action="store_true")
    args = parser.parse_args()
    sources = dict(laiai_base=args.laiai_base.resolve(), candidate=args.candidate.resolve())
    commits = {k: revision(v, k) for k, v in sources.items()}
    files = [Path(__file__), FIXTURE, HERE.parent / "upgrade/run.py"]
    files.extend(HERE.parent / "replay" / x for x in ("build.py", "cluster.py", "affinity.py"))
    inputs = {str(p.relative_to(HERE.parent)): digest(p) for p in files}
    if not args.verify:
        require(not args.out.exists() and args.pg_bin, "need a new file and local PostgreSQL binaries")
        require(run("go", "env", "GOVERSION") == "go1.26.10", "use Go 1.26.10")
        pg_bin = args.pg_bin.resolve()
        postgres = run(pg_bin / "postgres", "--version")
        data = {k: capture(v, pg_bin, k, commits[k]) for k, v in sources.items()}
        write_json(args.out, dict(go="go1.26.10", postgres=postgres, commits=commits, inputs=inputs, arms=data))
    data = json.loads(args.out.read_bytes())
    require(data["go"] == "go1.26.10" and data["commits"] == commits and data["inputs"] == inputs, "sources")
    require(set(data["arms"]) == set(sources), "missing arm")
    for arm, entry in data["arms"].items():
        require(entry["digest"] == fingerprint(entry["rows"]), "changed data")
        summary = summarize(entry["rows"])
        require(summary == entry["summary"], "changed summary")
        print(arm, summary["synchronous"], "detached", summary["detached"])


if __name__ == "__main__":
    main()
