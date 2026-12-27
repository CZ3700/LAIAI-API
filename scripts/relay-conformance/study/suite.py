"""Seal all four R14 short-window groups before running any of them."""
import argparse
import json
import os
from pathlib import Path
import subprocess
import sys
from types import SimpleNamespace

ROOT = Path(__file__).resolve().parents[1]
sys.path.insert(0, str(ROOT / "replay"))
sys.path.insert(0, str(ROOT / "scouting"))
import ladder
import run as replay

GROUPS = tuple(f"{p}-{n}" for p, n in ladder.PROFILES)
SCOPE = "paired short windows on a shared host; independent long windows and sustained capacity untested"


def require(ok, why):
    if not ok:
        raise ValueError(why)


def read(path):
    return json.loads(path.read_bytes())


def read_registration(path):
    reg = read(path / "registration.json")
    require(replay.fingerprint(reg) == (path / "registration.sha256").read_text().strip(),
            f"{path.name} registration digest mismatch")
    return reg


def rates(cap):
    require(set(cap) == set(replay.SCENES), "missing scene")
    for scene, value in cap.items():
        require(type(value) is int and value in {r[scene] for r in ladder.LEVELS},
                f"{scene} has no verified ladder rate")
    return replay.rates_for(replay.SCENES, cap)


def plans(settings):
    args = SimpleNamespace(mode="short-study", seed=17, corpus="mixed",
                           scenes=replay.SCENES, phases=replay.PHASES, requests=1000,
                           rounds=20, inject_s=0, warmup_s=60, grace_ms=1000)
    return replay.schedule(args, settings["rate_table"])


def validate(pilot, reg, group, cap):
    profile, nodes = group.split("-")
    original = pilot["settings"]
    ladder.check_settings(original, profile, int(nodes))
    require(original["seed"] == 17 and original["grace_ms"] == 1000,
            "unexpected calibration seed or grace period")
    wanted = dict(original, mode="short-study", min_requests=1000,
                  min_inject_s=0, warmup_s=60, rate_table=rates(cap))
    require(pilot["revisions"] == reg["revisions"] and reg["settings"] == wanted,
            f"{group} build, budget, environment or timing differs from ladder")
    blocks = plans(wanted)
    require(reg["plans"] == blocks, f"{group} schedule or offer ordering changed")
    count = len(replay.ARMS)
    return dict(registration=replay.fingerprint(reg), blocks=len(blocks),
                warm_offers=count * sum(b["warm_n"] for b in blocks),
                timed_offers=count * sum(b["count"] for b in blocks),
                nominal_seconds=count * sum(b["warm_ns"] + b["inject_ns"] for b in blocks) / 1e9)


def sealed_suite(out, cal):
    cap = read(cal / "rates.json")
    rates(cap)
    groups = {}
    for name in GROUPS:
        pilot = read_registration(cal / ("level1-" + name))
        groups[name] = validate(pilot, read_registration(out / name), name, cap)
    return dict(schema="r14-short-1", scope=SCOPE, order=GROUPS, groups=groups,
                calibration=replay.digest(cal / "summary.json"),
                rates=cap, series_driver=replay.digest(Path(__file__)),
                ladder_driver=replay.digest(Path(ladder.__file__)),
                revisions=pilot["revisions"])


def command(a, name):
    profile, nodes = name.split("-")
    return [sys.executable, "-B", ROOT / "replay/run.py", "--mode", "short-study",
            "--profile", profile, "--nodes", nodes, "--build", a.build, "--pg-bin", a.pg_bin,
            "--rates", a.calibration / "rates.json", "--out", a.out / name]


def verified_result(out, name):
    path = out / name
    replay.verify(path)
    progress = read(path / "progress.json")
    require(progress["completed"] and progress["measured_blocks"] == progress["expected_blocks"] == 200,
            f"{name} partial capture")
    gate = read(path / "gate.json")
    return dict(verdict=gate["status"], gate=replay.digest(path / "gate.json"),
                missing=len(progress["insufficient_blocks"]),
                violations=len(progress["observed_violations"]),
                input=progress["gate_input_sha256"])


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--out", type=Path, required=True)
    parser.add_argument("--calibration", type=Path, required=True)
    parser.add_argument("--build", type=Path)
    parser.add_argument("--pg-bin", type=Path)
    action = parser.add_mutually_exclusive_group(required=True)
    action.add_argument("--seal", action="store_true")
    action.add_argument("--execute", choices=(*GROUPS, "all"))
    action.add_argument("--verify", action="store_true")
    a = parser.parse_args()
    if not a.verify and not (a.pg_bin and a.build):
        parser.error("provide both --pg-bin and --build")
    os.umask(0o077)
    out = a.out
    cal = a.calibration
    # Recompute the scouting result, including every failed attempt.
    subprocess.run([sys.executable, "-B", ladder.__file__, "--out", cal, "--verify"], check=True)
    rates(read(cal / "rates.json"))
    seal = out / "suite.json"
    if a.seal:
        out.mkdir(parents=True, exist_ok=False)
        for name in GROUPS:
            ladder.invoke(command(a, name), "--register-only")
        meta = sealed_suite(out, cal)
        replay.write_json(seal, meta)
        print("Timed offers", sum(x["timed_offers"] for x in meta["groups"].values()))
        print("Injection plus warm-up hours", sum(x["nominal_seconds"] for x in meta["groups"].values()) / 3600)
        return
    meta = sealed_suite(out, cal)
    require(replay.fingerprint(meta) == replay.fingerprint(read(seal)), "changed conditions after sealing")
    results = {}
    for name in GROUPS:
        if a.execute in (name, "all"):
            print(f"Starting {name}", flush=True)
            # 1 and 2 also cover product failures or insufficient observations.
            # Only a successful, full offline recomputation can admit the result.
            require(not (out / name / "blocks").exists(), f"{name} already started")
            ladder.invoke(command(a, name), "--registered", allow=(0, 1, 2))
        if a.verify or a.execute in (name, "all"):
            results[name] = verified_result(out, name)
            print(name, results[name], flush=True)
    if len(results) == len(GROUPS):
        review = dict(suite=replay.fingerprint(meta), results=results, scope=SCOPE)
        target = out / "review.json"
        if target.exists():
            require(read(target) == review, "review changed")
        elif a.execute:
            replay.write_json(target, review)
    if any(r["violations"] or r["verdict"] == "failed" for r in results.values()):
        sys.exit(1)
    if any(r["missing"] or r["verdict"] == "insufficient" for r in results.values()):
        sys.exit(2)


if __name__ == "__main__":
    main()
