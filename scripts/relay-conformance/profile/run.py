"""Collect one isolated E10 run into a new local evidence directory."""

import argparse
import json
import os
import subprocess
from pathlib import Path

import e10

ROOT = Path(__file__).resolve().parents[3]
RELAY = ROOT / "core" / "internal" / "relay"
BENCH = "^Benchmark(OpenAISSEPipe|OpenAIBuildRequest.*32K|SnapCacheReadParallel|E10Profile|E10Allocation)$"


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("directory", type=Path, help="new output directory")
    parser.add_argument("--smoke", action="store_true", help="one dry run, never certifies a result")
    parser.add_argument("--profiles", action="store_true", help="also collect short profiles during smoke")
    args = parser.parse_args()
    out = args.directory.resolve()
    out.mkdir(mode=0o700, parents=True)
    env = dict(os.environ, GOWORK=str(ROOT / "go.work"), GOMAXPROCS="2", GIN_MODE="release")
    env.pop("E10_PAIRS_DIR", None)
    binary = out / "relay.test"

    def capture(*cmd):
        return subprocess.check_output(cmd, cwd=ROOT, env=env, text=True).strip()

    def run(name, *cmd, **extra):
        with (out / name).open("x") as log:
            result = subprocess.run(cmd, cwd=RELAY, env={**env, **extra}, stdout=log, stderr=subprocess.STDOUT)
        if result.returncode:
            raise SystemExit(f"{cmd[0]} failed, inspect {out / name}")

    repeats, count = e10.run_sizes(args.smoke)
    meta = {
        "commit": capture("git", "rev-parse", "HEAD"),
        "dirty": bool(capture("git", "status", "--porcelain")),
        "go": capture("go", "version"),
        "gomaxprocs": 2,
        "smoke": args.smoke,
        "profiles": args.profiles or not args.smoke,
        "benchtime": "1x" if args.smoke else "1s",
    }
    (out / "run.json").write_text(json.dumps(meta, indent=2) + "\n")
    run("build.txt", "go", "test", "-tags=sonic", "-c", "-o", binary, ".")
    run("tests.txt", binary, "-test.run=^TestE10", "-test.v", "-test.count=1")
    common = [binary, "-test.run=^$", "-test.benchmem", f"-test.count={repeats}"]
    run("bench.txt", *common, f"-test.bench={BENCH}", f"-test.benchtime={meta['benchtime']}")
    run("paired.txt", *common, "-test.bench=^BenchmarkE10Paired$", f"-test.benchtime={count}x",
        E10_PAIRS_DIR=str(out))

    # Profiles are separate runs. Do not contaminate the allocation or latency gate.
    if meta["profiles"]:
        for mode in e10.MODES:
            cpu, mem = (out / f"{mode}-{name}.pprof" for name in ("cpu", "mem"))
            run(f"{mode}.txt", binary, "-test.run=^$", f"-test.bench=^BenchmarkE10Profile$/^{mode}$",
                "-test.benchmem", "-test.benchtime=100ms" if args.smoke else "-test.benchtime=1s",
                f"-test.cpuprofile={cpu}", f"-test.memprofile={mem}")
            for sample in e10.SAMPLES:
                path = cpu if sample == "cpu" else mem
                run(f"{mode}-{sample}.txt", "go", "tool", "pprof", "-top", "-nodecount=20",
                    f"-sample_index={sample}", binary, path)
    report = e10.analyze(out)
    (out / "summary.json").write_text(json.dumps(report, sort_keys=True, indent=2) + "\n")
    print(json.dumps({k: v for k, v in report.items() if k != "median"}), flush=True)
    return report["status"] == "FAIL"


if __name__ == "__main__":
    raise SystemExit(main())
