"""G4 sustained delivery on a fixed three-arm build. Only local fixtures."""

import argparse
import math
import os
from pathlib import Path
import subprocess
import sys
from types import SimpleNamespace

ROOT = Path(__file__).resolve().parents[1]
sys.path.insert(0, str(ROOT / "study"))
from suite import ladder, read, read_registration, replay, require


class Search:
    """Integral tenths of a request per second give exactly 60 offers per unit."""

    def __init__(self, common, steps):
        require(type(common) is int and common > 0 and type(steps) is int and 1 <= steps <= 10,
                "require a measured rate and 1..10 steps")
        self.next = common * 6
        self.remaining = steps
        self.low = self.high = None
        self.stop = None

    def rate(self):
        return None if self.stop else self.next

    def record(self, result):
        require(self.stop is None, "unexpected block after final result")
        self.remaining -= 1
        if result in ("measurement_invalid", "guard_violation"):
            self.stop = "invalid" if result == "measurement_invalid" else result
            return
        if result == "pass":
            self.low = self.next
        elif result == "below_target":
            self.high = self.next
        else:
            raise ValueError("unknown trial result")
        if self.low is None:
            self.stop = "first_failed"
        elif self.high is not None and self.high - self.low <= max(1, self.low // 100):
            self.stop = "bracketed"
        elif not self.remaining:
            self.stop = "step_limit"
        elif self.high is None:
            self.next = (6 * self.low + 4) // 5
        else:
            self.next = (self.high + self.low) // 2

    def summary(self):
        return dict(stop=self.stop, common_lower_rps=self.low / 10 if self.low else None,
                    common_upper_failed_rps=self.high / 10 if self.high else None)


def warm_count(rate):
    # Replay rounds a fractional warm-up arrival up. Mirror its float operation.
    return math.ceil(60 * (rate / 10))


def registration(pilot, scene, rate, index):
    # Keep every budget and runtime setting from the selected calibration arm.
    rps = rate / 10
    table = {scene: {p: rps for p in replay.PHASES}}
    settings = dict(pilot["settings"], min_requests=60 * rate, min_inject_s=0,
                    warmup_s=60, rate_table=table, seed=17 + index)
    args = SimpleNamespace(mode="pilot", seed=settings["seed"], corpus="mixed", rounds=1,
                           scenes=(scene,), phases=("steady",), requests=settings["min_requests"],
                           warmup_s=60, inject_s=0, grace_ms=1000)
    plan = replay.schedule(args, table)
    require(plan[0]["inject_ns"] == 600_000_000_000 and plan[0]["warm_n"] == warm_count(rate),
            "inexact sustained window")
    return dict(revisions=pilot["revisions"], settings=settings, plans=plan, scope="rate scouting only")


def validate(actual, pilot, scene, rate, index):
    require(actual == registration(pilot, scene, rate, index),
            "build, workload, host, duration, arrival order or resources changed")


def assess(scene, rate, arms):
    require(set(arms) == ladder.ARMS, "missing or unknown gateway")
    details = {}
    guards = incomplete = failed = False
    for name, arm in arms.items():
        row, stats = arm["row"], arm["stats"]
        require(row["requests"] == rate * 60 and row["seconds"] == 601
                and stats["warm_offers"] == warm_count(rate), "invalid sustained offer count or duration")
        errors = ladder.classify(scene, arm)
        seen = [row, stats.get("observed_guard_lower_bounds", {}), stats.get("warm_guard_lower_bounds", {})]
        guards |= any((source.get(k) or 0) > 0 for source in seen for k in ladder.GUARDS)
        incomplete |= bool(arm["missing"] or stats["lag_violations"] or stats["bad_writes"]
                           or stats["warm_bad_writes"])
        failed |= bool(errors)
        details[name] = dict(correct=row["successes"], offered=row["requests"],
                             goodput=row["successes"] / row["seconds"], p95_ms=row["p95_ms"],
                             errors=errors, missing=arm["missing"])
    status = "pass"
    if guards:
        status = "guard_violation"
    elif incomplete:
        status = "measurement_invalid"
    elif failed:
        status = "below_target"
    return dict(status=status, offered_rps=rate / 10, arms=details)


def setup(args):
    cal = args.calibration
    subprocess.run([sys.executable, "-B", ladder.__file__, "--out", cal, "--verify"], check=True)
    rates = read(cal / "rates.json")
    for scene in replay.SCENES:
        require(type(rates.get(scene)) is int and rates[scene] in {m[scene] for m in ladder.LEVELS},
                "require all five verified rates")
    pilot = read_registration(cal / f"level1-{args.profile}-{args.nodes}")
    settings = pilot["settings"]
    ladder.check_settings(settings, args.profile, args.nodes)
    require(settings["seed"] == 17 and settings["grace_ms"] == 1000, "unexpected calibration defaults")
    config = dict(schema="g4-capacity-1", scene=args.scene, profile=args.profile, nodes=args.nodes,
                  steps=args.steps, start=rates[args.scene] * 6 / 10, p95_ms=ladder.P95[args.scene],
                  registration=replay.fingerprint(pilot), calibration=replay.digest(cal / "summary.json"),
                  search=replay.digest(Path(__file__)), classifier=replay.digest(Path(ladder.__file__)),
                  revisions=pilot["revisions"])
    return config, pilot, Search(rates[args.scene], args.steps)


def measure(args, pilot, rate, index):
    path = args.out / f"step-{index+1:02d}"
    if not args.verify:
        command = [sys.executable, "-B", ROOT / "replay/run.py", "--mode", "pilot",
                   "--profile", args.profile, "--nodes", str(args.nodes), "--seed", str(17 + index),
                   "--scenes", args.scene, "--phases", "steady", "--requests", str(rate * 60),
                   "--warmup-s", "60", "--compress", "--rps", str(rate / 10),
                   "--build", args.build, "--pg-bin", args.pg_bin, "--out", path]
        ladder.invoke(command, "--register-only")
        validate(read_registration(path), pilot, args.scene, rate, index)
        # A nonzero verdict can still be a complete failing trial. Always
        # rebuild its decision from the request records before advancing.
        ladder.invoke(command, "--registered", allow=(0, 1, 2))
    reg = read_registration(path)
    validate(reg, pilot, args.scene, rate, index)
    replay.verify(path)
    pair = path / "blocks/0000/pair.json"
    return dict(assess(args.scene, rate, read(pair)["arms"]),
                registration=replay.fingerprint(reg), pair_sha256=replay.digest(pair))


def exercise(args):
    config, pilot, search = setup(args)
    path = args.out / "plan.json"
    if args.verify:
        require(read(path) == config, "capacity plan changed")
    else:
        args.out.mkdir(mode=0o700, parents=True, exist_ok=False)
        replay.write_json(path, config)
    trials = []
    while search.rate() is not None:
        trial = measure(args, pilot, search.rate(), len(trials))
        trials.append(trial)
        search.record(trial["status"])
        print(f"{len(trials)}: {trial['offered_rps']} rps {trial['status']}", flush=True)
    require({p.name for p in args.out.glob("step-*")} ==
            {f"step-{i+1:02d}" for i in range(len(trials))}, "trial count mismatch")
    summary = dict(plan_sha256=replay.digest(path), trials=trials, **search.summary())
    target = args.out / "summary.json"
    if args.verify:
        require(read(target) == summary, "changed capacity result")
    else:
        replay.write_json(target, summary)
    print(ladder.encode(search.summary()), flush=True)
    return {"invalid": 2, "first_failed": 1, "guard_violation": 1}.get(search.stop, 0)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--calibration", required=True, type=Path)
    parser.add_argument("--out", required=True, type=Path)
    parser.add_argument("--build", type=Path)
    parser.add_argument("--pg-bin", type=Path)
    parser.add_argument("--profile", choices=("default", "tuned"), required=True)
    parser.add_argument("--nodes", type=int, choices=(1, 2), required=True)
    parser.add_argument("--scene", choices=ladder.SCENES, required=True)
    parser.add_argument("--steps", type=int, choices=range(1, 11), required=True)
    parser.add_argument("--verify", action="store_true")
    args = parser.parse_args()
    if not args.verify and not (args.build and args.pg_bin):
        parser.error("provide --build and --pg-bin for a live local run")
    os.umask(0o077)
    return exercise(args)


if __name__ == "__main__":
    raise SystemExit(main())
