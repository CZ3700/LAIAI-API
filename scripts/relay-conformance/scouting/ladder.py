"""Pre-register a bounded rate ladder, then verify every block before selecting rates."""
import argparse
import json
import math
from pathlib import Path
import subprocess
import sys
import time

LEVELS = (
    dict(json=60, sse=60, tools=60, long=18, embeddings=30),
    dict(json=100, sse=100, tools=100, long=27, embeddings=50),
    dict(json=150, sse=150, tools=150, long=36, embeddings=75),
    dict(json=210, sse=210, tools=210, long=45, embeddings=100),
)
SCENES = tuple(LEVELS[0])
PROFILES = (("default", 1), ("tuned", 1), ("default", 2), ("tuned", 2))
P95 = dict(json=75, sse=100, tools=100, long=350, embeddings=150)
ARMS = {"candidate", "laiai_base", "new_api"}


def classify(scene, arm):
    row = arm["row"]
    stats = arm["stats"]
    n = row["requests"]
    if type(n) is not int or n <= 0:
        raise ValueError("invalid offer count")
    errors = []
    if arm.get("missing") != []:
        errors.append("missing")
    for key in ("duplicate_effects", "false_successes", "post_commit_replays"):
        if type(row.get(key)) is not int or row[key] != 0:
            errors.append(key)
    successes = row.get("successes")
    if type(successes) is not int or not 999 * n <= successes * 1000 <= 1000 * n:
        errors.append("successes")
    p95 = row.get("p95_ms")
    if type(p95) not in (int, float) or not 0 < p95 <= P95[scene]:
        errors.append("p95_ms")
    warm = stats.get("warm_offers")
    if type(warm) is not int or warm < 1:
        errors.append("warm_offers")
    for key, value in dict(warm_successes=warm, lag_violations=0, upstream_received=n,
                           attempts=n, target_correct=1).items():
        types = (int, float) if key == "target_correct" else (int,)
        if type(stats.get(key)) not in types or stats[key] != value:
            errors.append(key)
    return errors


def choose(grid):
    expected = {(i, p, n, s) for i in range(len(LEVELS)) for p, n in PROFILES for s in SCENES}
    if set(grid) != expected or any(type(ok) is not bool for ok in grid.values()):
        raise ValueError("incomplete rate ladder")
    chosen = dict.fromkeys(SCENES)
    for s in SCENES:
        for i, rates in enumerate(LEVELS):
            if not all(grid[i, p, n, s] for p, n in PROFILES):
                break
            chosen[s] = rates[s]
    return chosen


def schedule():
    for i, rates in enumerate(LEVELS):
        for profile, nodes in PROFILES:
            yield i, rates, profile, nodes, f"level{i + 1}-{profile}-{nodes}"


def encode(obj):
    return json.dumps(obj, sort_keys=True, indent=2, allow_nan=False) + "\n"


GUARDS = {"post_commit_replays", "duplicate_effects", "false_successes"}
LAG = "late, missed or replayed client offer"
RESERVE = "-timing-repeat"


def category(scene, arm):
    if arm.get("missing") != []:
        return "measurement_invalid"
    return "below_target" if classify(scene, arm) else "pass"


def can_repeat(scene, arms):
    """Allow a second complete triple only for scheduler jitter, never to erase product misses."""
    if set(arms) != ARMS:
        raise ValueError("expected all three arms")
    invalid = False
    for arm in arms.values():
        errors = set(classify(scene, arm))
        if not errors:
            continue
        issues, stats = arm["missing"], arm["stats"]
        if not issues or set(issues) - {LAG, "warm-up: " + LAG}:
            return False
        if (stats.get("bad_writes") != 0 or stats.get("warm_bad_writes") != 0
                or stats.get("observed_guard_lower_bounds") != dict.fromkeys(GUARDS, 0)
                or stats.get("warm_guard_lower_bounds") != dict.fromkeys(GUARDS, 0)
                or errors - {"missing", "lag_violations"} - GUARDS):
            return False
        if not (stats["lag_violations"] or stats.get("warm_lag_max_ms", 0) > 25):
            return False
        invalid = True
    return invalid


def check_settings(settings, profile, nodes):
    expected = dict(nodes=nodes, profile=profile, mode="pilot", min_requests=100,
                    min_inject_s=5, warmup_s=2, max_lag_ms=25, corpus="mixed")
    if any(settings.get(k) != v for k, v in expected.items()):
        raise ValueError("different calibration plan")


def check_offers(plan, rows, rate):
    count = max(100, math.ceil(5 * rate))
    warm = math.ceil(2 * rate)
    expected = dict(count=count, warm_n=warm, inject_ns=round(count * 1e9 / rate), warm_ns=2_000_000_000)
    if (any(plan.get(k) != v for k, v in expected.items())
            or any(r["row"]["requests"] != count or r["stats"]["warm_offers"] != warm for r in rows)):
        raise ValueError("unexpected calibration window or offer count")


def read_trials(base, rates, p, n):
    reg = json.loads((base / "registration.json").read_bytes())
    check_settings(reg["settings"], p, n)
    if len(reg["plans"]) != len(SCENES):
        raise ValueError("wrong number of blocks")
    result = {}
    for j, plan in enumerate(reg["plans"]):
        scene = plan["scene"]
        if (scene != SCENES[j] or plan["phase"] != "steady" or plan["rate"] != rates[scene]
                or plan["round"] != 1):
            raise ValueError(f"unknown conditions in {base.name}")
        rows = json.loads((base / "blocks" / f"{j:04d}" / "pair.json").read_bytes())["arms"]
        if set(rows) != ARMS or any(row["row"]["scene"] != scene or row["row"]["arm"] != arm
                                    for arm, row in rows.items()):
            raise ValueError("unexpected comparison arms")
        check_offers(plan, rows.values(), rates[scene])
        result[scene] = rows
    return result


def record(failures, name, scene, arms):
    for product, arm in arms.items():
        errors = classify(scene, arm)
        if not errors:
            continue
        failures.append(dict(run=name, arm=product, scene=scene, reasons=errors,
                             category=category(scene, arm), missing=arm["missing"],
                             p95_ms=arm["row"]["p95_ms"], successes=arm["row"]["successes"]))


def invoke(command, *extra, allow=(0,)):
    result = subprocess.run([*command, *extra], check=False)
    if result.returncode not in allow:
        raise SystemExit(f"replay failed with exit {result.returncode}: {command!r} {extra!r}")


def idle_seconds(value):
    if not value.isascii() or not value.isdecimal() or len(value) > 3 or int(value) > 300:
        raise argparse.ArgumentTypeError("expected whole seconds from 0 to 300")
    return int(value)


def run_group(command, label, index, seconds=0):
    # Delay only group startup. Never pause between arms or inside the timed window.
    if index >= 2 and seconds:
        start = time.monotonic_ns()
        time.sleep(seconds)
        elapsed = time.monotonic_ns() - start
        if elapsed < seconds * 1_000_000_000:
            raise RuntimeError(f"short group pause for {label}")
        print(f"PAUSE {label} seconds={seconds} elapsed_ns={elapsed}", flush=True)
    invoke(command, "--registered", allow=(0, 2))


def compare(out, run, commands, seconds=0):
    grid, failures, replacements = {}, [], []
    baseline = None
    for i, rates, p, n, name in schedule():
        original, reserve = out / name, out / (name + RESERVE)
        if commands:
            print(name, flush=True)
            run_group(commands[name], name, i, seconds)
        invoke(run, "--out", original, "--verify")
        registered = (original / "registration.json").read_bytes()
        if (registered != (reserve / "registration.json").read_bytes()
                or (original / "registration.sha256").read_bytes() != (reserve / "registration.sha256").read_bytes()):
            raise ValueError("different reserve conditions")
        reg = json.loads(registered)
        common = (reg["revisions"], {k: v for k, v in reg["settings"].items()
                                     if k not in {"rate_table", "profile", "nodes", "proxy"}})
        if baseline is None:
            baseline = common
        elif common != baseline:
            raise ValueError("build or environment changed during calibration")
        first = read_trials(original, rates, p, n)
        redo = {s for s, arms in first.items() if can_repeat(s, arms)}
        if redo:
            if commands:
                print(name + RESERVE, ", ".join(sorted(redo)), flush=True)
                run_group(commands[name + RESERVE], name + RESERVE, i, seconds)
            invoke(run, "--out", reserve, "--verify")
            second = read_trials(reserve, rates, p, n)
            replacements.append(dict(run=name, repeated=sorted(redo)))
        elif (reserve / "blocks").exists():
            raise ValueError("reserve use is not permitted for this profile")
        for scene, arms in first.items():
            record(failures, name, scene, arms)
            if redo:
                record(failures, name + RESERVE, scene, second[scene])
            sample = second[scene] if scene in redo else arms
            grid[i, p, n, scene] = all(category(scene, arm) == "pass" for arm in sample.values())
            # A reserve may never erase a *measured* delivery or safety failure.
            if redo and any(category(scene, arm) == "below_target"
                            or any(arm["stats"]["observed_guard_lower_bounds"].values())
                            or any(arm["stats"]["warm_guard_lower_bounds"].values())
                            for arm in second[scene].values()):
                grid[i, p, n, scene] = False
    return dict(chosen=choose(grid), failures=failures, timing_repeats=replacements,
                primary_observations=len(grid) * len(ARMS),
                repeat_observations=len(replacements) * len(SCENES) * len(ARMS))


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--replay", type=Path, default=Path(__file__).resolve().parents[1] / "replay")
    parser.add_argument("--out", required=True, type=Path)
    parser.add_argument("--build", type=Path)
    parser.add_argument("--pg-bin", type=Path)
    parser.add_argument("--verify", action="store_true")
    parser.add_argument("--group-idle-s", type=idle_seconds, default=0,
                        help="wait 0..300 seconds before each group at levels 3 and 4 (default 0)")
    args = parser.parse_args()
    out = args.out.resolve()
    run = [sys.executable, "-B", args.replay.resolve() / "run.py"]
    commands = {}
    if not args.verify:
        if not (args.build and args.pg_bin):
            parser.error("supply --build and --pg-bin to run")
        out.mkdir(mode=0o700, parents=True, exist_ok=False)
        for _, rates, p, n, name in schedule():
            path = out / (name + ".json")
            path.write_text(encode({s: dict(steady=r, congested=r) for s, r in rates.items()}))
            for label in (name, name + RESERVE):
                cmd = [*run, "--mode", "pilot", "--profile", p, "--nodes", str(n), "--phases", "steady",
                       "--requests", "100", "--inject-s", "5", "--warmup-s", "2", "--compress",
                       "--rates", path, "--build", args.build.resolve(), "--pg-bin", args.pg_bin.resolve(),
                       "--out", out / label]
                invoke(cmd, "--register-only")
                commands[label] = cmd
    summary = compare(out, run, commands, args.group_idle_s)
    for name, body in (("summary", summary), ("rates", summary["chosen"])):
        f = out / (name + ".json")
        if args.verify:
            if f.read_text() != encode(body):
                raise SystemExit(f"{name} changed")
        else:
            f.write_text(encode(body))
    print(encode(summary["chosen"]))


if __name__ == "__main__":
    main()
