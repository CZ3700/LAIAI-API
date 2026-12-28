#!/usr/bin/env python3
"""Run a preregistered, local R14 experiment. Default to a tiny smoke test."""

import argparse
from contextlib import ExitStack
from hashlib import sha256
import json
import math
import os
from pathlib import Path
import platform
import re
import shutil
import signal
import subprocess
import sys
import time

from build import ARMS, HERE, check_build, digest, fingerprint, require, write_json
from affinity import ISOLATED, cpu_partition
from cluster import PG_WAL_MB, clean_env, launch, proxy_config
from evidence import evaluate, read_arm, validate_pair, validate_sessions

SCENES = ("json", "sse", "tools", "long", "embeddings")
PHASES = ("steady", "congested")
STUDIES = ("study", "short-study")


def rates_for(scenes, raw):
    def positive(n):
        return type(n) in (int, float) and math.isfinite(n) and n > 0

    if not isinstance(raw, dict) or set(raw) != set(scenes):
        raise ValueError("register exactly one capacity or rate pair per selected scene")
    rates = {}
    for scene, value in raw.items():
        if positive(value):
            value = {"steady": round(value * 0.60, 9), "congested": round(value * 1.10, 9)}
        if (
            not isinstance(value, dict)
            or set(value) != set(PHASES)
            or not all(positive(x) for x in value.values())
        ):
            raise ValueError(f"expected positive fixed arrival rates for {scene}")
        rates[scene] = value
    return rates


def plan_for(a, rates, scene, phase, round_no):
    rate = rates[scene][phase]
    count = max(a.requests, math.ceil(a.inject_s * rate))
    warm = a.warmup_s if a.mode == "study" or round_no == 1 and phase == a.phases[0] else 0
    # Round order is chosen before any product is launched. Rotate positions
    # in balanced groups of three; no outcomes affect the next order.
    group = (round_no - 1) // 3
    order = sorted(ARMS, key=lambda arm: fingerprint([a.seed, scene, phase, group, arm]))
    shift = (round_no - 1) % 3
    seed = int(fingerprint([a.seed, scene, phase, round_no])[:14], 16)
    return dict(
        scene=scene,
        corpus=a.corpus,
        phase=phase,
        round=round_no,
        seed=seed,
        arms=order[shift:] + order[:shift],
        rate=rate,
        count=count,
        inject_ns=round(count * 1e9 / rate),
        grace_ns=a.grace_ms * 1_000_000,
        drain_ns=30_000_000_000,
        warm_ns=round(warm * 1e9),
        warm_n=math.ceil(warm * rates[scene]["steady"]),
    )


def schedule(a, rates):
    if a.mode in STUDIES and (
        a.scenes != SCENES
        or a.phases != PHASES
        or not 20 <= a.rounds <= 10000
        or a.requests < 1000
        or a.warmup_s != 60
    ):
        raise ValueError("studies need all scenes and phases, 20+ rounds, 1000+ requests and 60s warm-up")
    if not 0 <= a.grace_ms <= 30000 or min(a.inject_s, a.warmup_s) < 0 or min(a.rounds, a.requests) < 1:
        raise ValueError("invalid window or count")
    return [
        plan_for(a, rates, scene, phase, rnd)
        for scene in a.scenes
        for phase in a.phases
        for rnd in range(1, a.rounds + 1)
    ]


def materialize(binary, plan, home):
    cmd = [
        binary,
        "-mode=plan",
        "-corpus",
        plan["corpus"],
        "-scene",
        plan["scene"],
        "-phase",
        plan["phase"],
        "-seed",
        str(plan["seed"]),
        "-n",
        str(plan["count"]),
        "-warm-n",
        str(plan["warm_n"]),
    ]
    for name in ("inject", "warm", "grace", "drain"):
        cmd.extend(["-" + name, str(plan[name + "_ns"]) + "ns"])
    result = json.loads(subprocess.check_output(cmd, env=clean_env(home), cwd=home))
    check_plan(plan, result)
    return result


def check_plan(plan, block):
    # The pilot before the corpus split used only repeated x characters.
    corpus = plan.get("corpus", "repeat")
    require(corpus in ("mixed", "repeat"), "unknown corpus")
    for key in ("scene", "phase", "seed", "inject_ns", "warm_ns", "grace_ns", "drain_ns"):
        require(block[key] == plan[key], "unregistered workload condition")
    for phase, count, duration in (("jobs", "count", "inject_ns"), ("warm", "warm_n", "warm_ns")):
        jobs = block[phase]
        require(len(jobs) == plan[count], "offer count mismatch")
        stage = plan["phase"] if phase == "jobs" else "warm"
        congested = stage == "congested"
        middle = rejects = 0
        for n, j in enumerate(jobs):
            ref = f"r14/{plan['seed']}/{stage}/{plan['scene']}/{n}"
            want = "r14_" + sha256(ref.encode()).hexdigest()[:24]
            slow = congested and len(jobs) <= 3 * n < 2 * len(jobs)
            require(
                j.get("ref") == want
                and j["at_ns"] == n * plan[duration] // len(jobs)
                and j["scene"] == plan["scene"]
                and j.get("corpus", "repeat") == corpus
                and j["a_slow"] == slow
                and j["d_limited"] == congested
                and (slow or not j["a_reject"])
                and re.fullmatch("[a-f0-9]{64}", j["input_sha256"])
                and j["expect"],
                "arrival or fault schedule mismatch",
            )
            middle += slow
            rejects += j["a_reject"]
        require(rejects == (middle + 10) // 20, "fault count mismatch")


def read_system(command):
    return subprocess.check_output(
        command, text=True, env=clean_env(Path("/tmp")), stderr=subprocess.DEVNULL
    ).strip()


def host():
    if platform.system() == "Darwin":
        memory = int(read_system(["/usr/sbin/sysctl", "-n", "hw.memsize"]))
        cpu = read_system(["/usr/sbin/sysctl", "-n", "machdep.cpu.brand_string"])
    else:
        memory = os.sysconf("SC_PHYS_PAGES") * os.sysconf("SC_PAGE_SIZE")
        cpu = platform.processor() or platform.machine()
    return dict(
        kernel=platform.release(),
        system=platform.system(),
        arch=platform.machine(),
        cpu=cpu,
        cpus=os.cpu_count(),
        memory_bytes=memory,
        clock="Go monotonic",
        python=platform.python_version(),
    )


def conditions(a, info, rates):
    pg = a.pg_bin / "postgres"
    return dict(
        mode=a.mode,
        corpus=a.corpus,
        profile=a.profile,
        nodes=a.nodes,
        host=host(),
        rate_table=rates,
        go=info["go"],
        binaries=info["binaries"],
        fixture_sha256=info["fixture_sha256"],
        dispatch_observation="counters-v1",
        pool_observation="dbstats-v1",
        settlement_observation="usage-delta-v1",
        completion_observation="completion-v1",
        collector_sha256=fingerprint({p.name: digest(p) for p in HERE.glob("*.py")}),
        dependencies=info["dependencies"],
        gate_sha256=info["gate_sha256"],
        routing_matrix_sha256=digest(a.build / "routing-matrix.json"),
        cpu_runtime_threads=a.cpu,
        cpu_partition=a.cpu_partition,
        go_memory_mib=a.memory_mib,
        resource_boundary=(
            "cgroup v2 per gateway node" if a.cpu_partition == ISOLATED else "process budgets on shared host"
        ),
        storage=dict(
            postgres=read_system([pg, "--version"]),
            postgres_sha256=digest(pg),
            redis=read_system([a.redis, "--version"]),
            redis_sha256=digest(a.redis),
            endpoints="private unix sockets",
            max_connections=160,
            pg_max_wal_mib=PG_WAL_MB,
        ),
        proxy=dict(
            version=read_system([a.caddy, "version"]),
            binary_sha256=digest(a.caddy),
            config=proxy_config("CLIENT", ["NODE"] * a.nodes),
        ),
        network="HTTP/1.1 loopback; no client retry",
        client_limit=a.limit,
        client_runtime_threads=2 if a.cpu_partition else 4,
        client_lookahead=16,
        primary_clock="validated content arrival; excludes verifier CPU",
        max_lag_ms=a.max_lag_ms,
        seed=a.seed,
        archive="gzip-jsonl" if a.compress else "jsonl",
        arrival="open-loop",
        retry_initial="fresh candidate stock, then observed; neither baseline grants pooled tokens",
        warmup_s=a.warmup_s,
        warmup_scope="block" if a.mode == "study" else "first block per scene",
        grace_ms=a.grace_ms,
        drain_cap_ms=30000,
        min_requests=a.requests,
        min_inject_s=a.inject_s,
        faults=dict(
            equal_weight_pools=4,
            base_delay_ms=a.base_ms,
            a_middle_third_extra_ms=800,
            a_middle_third_refusal_percent=5,
            d_congested_concurrency=a.d_cap,
        ),
    )


def pair_summary(location, plan, block, settings, previous):
    if "dispatch_observation" in settings and settings["dispatch_observation"] != "counters-v1":
        raise ValueError("unrecognized dispatch observation")
    if "pool_observation" in settings and settings["pool_observation"] != "dbstats-v1":
        raise ValueError("unrecognized pool observation")
    if "settlement_observation" in settings and settings["settlement_observation"] != "usage-delta-v1":
        raise ValueError("unrecognized settlement observation")
    if "completion_observation" in settings and settings["completion_observation"] != "completion-v1":
        raise ValueError("unrecognized completion observation")
    peers = {
        arm: read_arm(
            location / arm, arm, block, plan["round"], settings["nodes"],
            settings["max_lag_ms"], settings["faults"], denials="dispatch_observation" in settings,
            pools="pool_observation" in settings, completions="completion_observation" in settings,
        )
        for arm in ARMS
    }
    validate_sessions(peers, plan["arms"], settings, previous)
    common = validate_pair(peers, settings)
    cid = fingerprint(common)
    for item in peers.values():
        if not item["missing"]:
            item["row"]["config_id"] = cid
    integrity = {
        str(p.relative_to(location)): digest(p)
        for p in sorted(location.rglob("*"))
        if p.is_file() and p.name != "pair.json"
    }
    return dict(arms=peers, digests=integrity, config_id=cid, workload_id=fingerprint(block))


def record_block(a, info, settings, plan, slot, residents, previous):
    location = a.out / "blocks" / f"{slot:04d}"
    location.mkdir(parents=True, mode=0o700)
    block = materialize(a.build / "driver", plan, location)
    write_json(location / "workload.json", block)
    for arm in plan["arms"]:
        start = time.monotonic()
        if residents:
            residents[arm].execute(block, location / arm)
        else:
            with launch(arm, a, info) as session:
                session.execute(block, location / arm)
        print(f"  {arm} finished in {time.monotonic() - start:.2f}s", flush=True)
    pair = pair_summary(location, plan, block, settings, previous)
    write_json(location / "pair.json", pair)
    return pair


def smoke_passed(item):
    row = item["row"]
    return (
        not item["missing"]
        and row["successes"] > 0
        and (row["phase"] != "steady" or row["successes"] == row["requests"])
        and all(row[key] == 0 for key in ("duplicate_effects", "false_successes", "post_commit_replays"))
    )


def progress_line(arm, item):
    row, stats = item["row"], item["stats"]
    window = stats["window"]
    budget = next((r for r in stats["balances"] if r["marker"].startswith("end-")), {})
    print(
        f"  {arm} correct={row['successes']}/{row['requests']} late={stats['late_valid']} failed={stats['final_failed']}"
        f" warm={stats.get('warm_successes', 0)}/{stats['warm_offers']} ({window['warm_actual_ns'] / 1e9:.3f}s)"
        f" cutoff={row['seconds']:.3f}s drain={window['drain_actual_ns'] / 1e6:.1f}ms"
        f" elapsed_delta={stats['window_difference_ms']:.1f}ms lag_max={stats['lag_max_ms']}ms"
        f" end_tenths={budget.get('units', 'n/a')} cooldown_ms={budget.get('cooldown_ms', 'n/a')}"
        f" signature={row['workload_id'][:12]} missing={item['missing']}",
        flush=True,
    )


def progress(registration, pairs, finished):
    rows = []
    missing = []
    violations = []
    for i, pair in enumerate(pairs):
        for arm in ARMS:
            item = pair["arms"][arm]
            rows.append(item["row"])
            for phase, key in (("timed", "observed_guard_lower_bounds"), ("warm", "warm_guard_lower_bounds")):
                facts = item["stats"].get(key, {})
                if any(facts.values()):
                    violations.append(dict(slot=i, arm=arm, phase=phase, minimum=facts))
            if item["missing"]:
                missing.append(dict(slot=i, arm=arm, issues=item["missing"]))
    status = dict(
        measured_blocks=len(pairs),
        expected_blocks=len(registration["plans"]),
        completed=finished,
        insufficient_blocks=missing,
        observed_violations=violations,
        delivery_scope=registration["scope"],
    )
    return rows, status


def snapshot(out, registration, pairs, finished):
    rows, status = progress(registration, pairs, finished)
    if finished:
        require(len(pairs) == len(registration["plans"]), "incomplete registration")
        result = evaluate(out, registration["revisions"], rows)
        status["gate"] = result["status"]
        status["gate_input_sha256"] = result["input_sha256"]
        print("Offline gate", result["status"], result.get("reason", ""), flush=True)
    else:
        write_json(
            out / "gate-input.partial.json",
            {"schema": "laiai-r14-v1", "revisions": registration["revisions"], "rows": rows},
        )
    write_json(out / "progress.json", status)
    return status


def verify(folder):
    registration = json.loads((folder / "registration.json").read_bytes())
    require(
        fingerprint(registration) == (folder / "registration.sha256").read_text().strip(),
        "registration digest mismatch",
    )
    require(
        digest(HERE.parent / "benchmark_gate.py") == registration["settings"]["gate_sha256"],
        "offline gate changed",
    )
    settings = registration["settings"]
    require(digest(folder / "routing-matrix.json") == settings["routing_matrix_sha256"], "matrix changed")
    for arm, h in settings["dependencies"].items():
        require(digest(folder / (arm + ".modules.txt")) == h, "module record changed")
    pairs = []
    previous = {}
    for i, plan in enumerate(registration["plans"]):
        require(plan.get("corpus") == settings.get("corpus"), "input corpus changed")
        location = folder / "blocks" / f"{i:04d}"
        block = json.loads((location / "workload.json").read_bytes())
        check_plan(plan, block)
        pair = pair_summary(location, plan, block, settings, previous)
        previous = pair["arms"]
        require(
            pair == json.loads((location / "pair.json").read_bytes()), f"raw capture mismatch in block {i}"
        )
        pairs.append(pair)
    rows, status = progress(registration, pairs, True)
    payload = {"schema": "laiai-r14-v1", "revisions": registration["revisions"], "rows": rows}
    gate_path = folder / "gate-input.json"
    require(payload == json.loads(gate_path.read_bytes()), "gate rows differ from captures")
    result = subprocess.run(
        [sys.executable, "-B", HERE.parent / "benchmark_gate.py", gate_path], capture_output=True, text=True
    )
    require(
        json.loads(result.stdout) == json.loads((folder / "gate.json").read_bytes()), "gate report changed"
    )
    verdict = json.loads(result.stdout)
    status.update(gate=verdict["status"], gate_input_sha256=verdict["input_sha256"])
    require(status == json.loads((folder / "progress.json").read_bytes()),
            "progress or observed violations changed")
    print("Verified", len(rows), "rows against raw observations and the original gate")


def cli():
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument("--mode", choices=("smoke", "pilot", *STUDIES), default="smoke")
    p.add_argument("--out", required=True, type=Path)
    p.add_argument("--build", type=Path)
    p.add_argument("--pg-bin", type=Path, help="local directory with postgres and initdb")
    p.add_argument("--redis", default=shutil.which("redis-server"), type=Path)
    p.add_argument("--caddy", default=shutil.which("caddy"), type=Path)
    p.add_argument("--nodes", type=int, choices=(1, 2), default=1)
    p.add_argument("--profile", choices=("default", "tuned"), default="default")
    p.add_argument("--cpu", type=int, default=2)
    p.add_argument("--memory-mib", type=int, default=2048)
    p.add_argument("--seed", type=int, default=17)
    p.add_argument("--corpus", choices=("mixed", "repeat"), default="mixed")
    p.add_argument("--scenes", nargs="+", choices=SCENES, default=SCENES)
    p.add_argument("--phases", nargs="+", choices=PHASES)
    p.add_argument("--rounds", type=int)
    p.add_argument("--requests", type=int)
    p.add_argument("--warmup-s", type=float)
    p.add_argument(
        "--inject-s", type=float, help="minimum arrival duration; does not reduce the request floor"
    )
    p.add_argument("--grace-ms", type=int)
    p.add_argument(
        "--rates", type=Path, help="per-scene JSON sustainable capacity or explicit steady/congested rates"
    )
    p.add_argument("--rps", type=float, help="fixed smoke/pilot rate instead of a rate file")
    p.add_argument("--max-lag-ms", type=int, default=25)
    p.add_argument("--d-cap", type=int, default=4)
    p.add_argument("--base-ms", type=int, default=5)
    p.add_argument("--limit", type=int, default=256)
    p.add_argument("--compress", action="store_true", help="gzip raw captures (automatic in studies)")
    p.add_argument("--register-only", action="store_true")
    p.add_argument("--registered", action="store_true", help="start a sealed, unstarted experiment")
    p.add_argument("--verify", action="store_true", help="offline recomputation, no services")
    a = p.parse_args()
    a.out = a.out.resolve()
    if a.verify:
        return a
    for k in ("build", "pg_bin", "redis", "caddy"):
        if not getattr(a, k):
            p.error("missing " + k)
        path = Path(getattr(a, k))
        # Ubuntu's redis-server is a symlink. Resolving it selects redis-check-rdb via argv[0].
        setattr(a, k, path.absolute() if k == "redis" else path.resolve())
    formal = a.mode in STUDIES
    a.compress = formal or a.compress
    for field, default in dict(
        rounds=20 if formal else 1,
        requests=1000 if formal else 2,
        inject_s=120 if a.mode == "study" else 0,
        warmup_s=60 if formal else 0,
        grace_ms=30000 if a.mode == "study" else 1000,
    ).items():
        if getattr(a, field) is None:
            setattr(a, field, default)
    a.scenes = tuple(a.scenes)
    a.phases = tuple(a.phases or (PHASES if formal else ("steady",)))
    if formal and not a.rates or a.rates and a.rps is not None:
        p.error("studies require --rates; choose only one source of arrival rates")
    if (
        len(set(a.scenes)) != len(a.scenes)
        or len(set(a.phases)) != len(a.phases)
        or min(a.cpu, a.memory_mib, a.d_cap, a.limit, a.max_lag_ms) < 1
        or a.base_ms < 0
        or a.cpu % a.nodes != 0
        or a.memory_mib % a.nodes != 0
    ):
        p.error("invalid resource budget, duplicate scene or phase")
    if a.mode == "study" and (a.inject_s < 120 or a.grace_ms != 30000):
        p.error("use short-study for shorter windows")
    if a.register_only and a.registered:
        p.error("choose one registration action")
    return a


def main():
    a = cli()
    if a.verify:
        verify(a.out)
        return
    os.umask(0o077)
    info = check_build(a.build)
    raw = (
        json.loads(a.rates.read_bytes())
        if a.rates
        else {scene: {phase: 10 if a.rps is None else a.rps for phase in PHASES} for scene in a.scenes}
    )
    rates = rates_for(a.scenes, raw)
    a.cpu_partition = cpu_partition(a.cpu)
    if a.cpu_partition == ISOLATED:
        require(a.memory_mib == 2048 and a.build.resolve() == Path("/build"), "unexpected isolated budget or build")
    settings = conditions(a, info, rates)
    plans = schedule(a, rates)
    reg = dict(
        settings=settings,
        plans=plans,
        revisions=info["revisions"],
        scope={
            "smoke": "fixture only",
            "pilot": "rate scouting only",
            "short-study": "short paired windows, persistent processes, no full G3/G4 claim",
            "study": "independent G3 windows on a shared host; no G4 claim",
        }[a.mode],
    )
    if a.registered:
        require(
            (a.out / "registration.sha256").read_text().strip() == fingerprint(reg)
            and json.loads((a.out / "registration.json").read_bytes()) == reg
            and not (a.out / "blocks").exists(),
            "configuration changed, or this experiment was already started",
        )
    else:
        require(not a.out.exists() or not any(a.out.iterdir()), "output must be empty")
        a.out.mkdir(parents=True, mode=0o700, exist_ok=True)
        write_json(a.out / "registration.json", reg)
        (a.out / "registration.sha256").write_text(fingerprint(reg) + "\n")
        for source in [*a.build.glob("*.modules.txt"), a.build / "routing-matrix.json"]:
            shutil.copyfile(source, a.out / source.name)
    print("Registration", fingerprint(reg), len(plans), "paired blocks", flush=True)
    if a.register_only:
        return
    pairs = []
    with ExitStack() as stack:
        residents = {}
        if a.mode != "study":
            for arm in ARMS:
                residents[arm] = stack.enter_context(launch(arm, a, info))
        for i, plan in enumerate(plans):
            print(
                f"[{i + 1}/{len(plans)}] {plan['scene']} {plan['phase']} round {plan['round']} @ {plan['rate']} rps",
                flush=True,
            )
            pair = record_block(a, info, settings, plan, i, residents, pairs[-1]["arms"] if pairs else {})
            pairs.append(pair)
            snapshot(a.out, reg, pairs, False)
            for arm, x in pair["arms"].items():
                progress_line(arm, x)
    status = snapshot(a.out, reg, pairs, True)
    print("Results", a.out)
    if status["observed_violations"] and a.mode in STUDIES:
        raise SystemExit(1)
    if status["insufficient_blocks"] or (a.mode in STUDIES and status["gate"] == "insufficient"):
        raise SystemExit(2)
    if a.mode == "smoke" and any(not smoke_passed(item) for p in pairs for item in p["arms"].values()):
        raise SystemExit(1)
    if status["gate"] == "failed":
        raise SystemExit(1)


if __name__ == "__main__":
    signal.signal(signal.SIGTERM, lambda *unused: sys.exit(143))
    main()
