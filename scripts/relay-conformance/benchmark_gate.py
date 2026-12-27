#!/usr/bin/env python3
"""R14: compare offline paired synthetic relay trials. No gateway/network I/O."""
import argparse
import hashlib
import json
import math
import re
import statistics
import sys
from collections import defaultdict
from functools import lru_cache
from pathlib import Path

SCHEMA = "laiai-r14-v1"
BASES = ("laiai_base", "new_api")
ARMS = ("candidate",) + BASES
PHASES = ("steady", "congested")
SAFETY = ("duplicate_effects", "false_successes", "post_commit_replays")
FIELDS = {
    "arm", "scene", "phase", "round", "config_id", "workload_id", "requests",
    "successes", "p95_ms", "seconds", "pools", *SAFETY,
}
MIN_ROUNDS, MAX_ROUNDS = 20, 10000
MIN_REQUESTS, MIN_SUCCESSES = 1000, 100
LIMITS = {"p95_gain_pct": -5, "success_delta_pp": -0.1, "goodput_gain_pct": -3}
LEAD = 15
LABELS = {"insufficient": "数据不足", "failed": "未达标", "parity": "追平", "lead": "局部领先"}
EPSILON = 1e-9


class Invalid(ValueError):
    pass


def require(ok, message):
    if not ok:
        raise Invalid(message)


def unique_keys(pairs):
    out = {}
    for key, value in pairs:
        require(key not in out, f"JSON 重复字段 {key!r}")
        out[key] = value
    return out


def reject_constant(token):
    raise Invalid(f"不允许的非有限值 {token}")


def integer(n):
    return type(n) is int and 0 <= n <= 10**12


def positive(n):
    return type(n) in (int, float) and 1e-9 <= n <= 10**12 and math.isfinite(n)


def label(s):
    return type(s) is str and 0 < len(s) <= 128 and s.strip() == s


def prepare(data):
    require(type(data) is dict and set(data) == {"schema", "revisions", "rows"},
            "顶层应含且仅含 schema、revisions、rows")
    require(data["schema"] == SCHEMA, f"要求 schema={SCHEMA}")
    rev = data["revisions"]
    require(type(rev) is dict and set(rev) == set(ARMS)
            and all(label(x) for x in rev.values()), "三组版本号不全或无效")
    require(len(set(rev.values())) == 3, "三组版本标识必须可区分")
    require(type(data["rows"]) is list and data["rows"], "rows 不能为空")
    groups = defaultdict(lambda: defaultdict(dict))
    guards = {arm: [] for arm in ARMS}
    counts = {arm: defaultdict(int) for arm in ARMS}
    for i, row in enumerate(data["rows"]):
        pos = f"rows[{i}]"
        require(type(row) is dict and set(row) == FIELDS, f"{pos} 字段不足或未知")
        scene, phase, arm, rnd = (row[k] for k in ("scene", "phase", "arm", "round"))
        require(label(scene) and phase in PHASES and arm in ARMS, f"{pos} 场景、阶段或组名不符")
        require(integer(rnd) and 1 <= rnd <= MAX_ROUNDS, f"{pos} 轮次超出范围")
        require(all(type(row[k]) is str and re.fullmatch(r"[0-9a-f]{64}", row[k])
                    for k in ("config_id", "workload_id")), f"{pos} 摘要须为 64 位小写十六进制")
        require(all(integer(row[k]) for k in ("requests", "successes", *SAFETY)),
                f"{pos} 计数字段要求非负整数")
        n, ok = row["requests"], row["successes"]
        require(n >= MIN_REQUESTS and MIN_SUCCESSES <= ok <= n, f"{pos} 样本不足或成功数无效")
        require(positive(row["seconds"]) and positive(row["p95_ms"]), f"{pos} 时间量无效")
        require(type(row["pools"]) is dict and row["pools"], f"{pos} 缺少上游池")
        sent, extra = 0, 0
        notes = [f"{k}={row[k]}" for k in SAFETY if row[k]]
        for pool, values in row["pools"].items():
            require(label(pool) and type(values) is list and len(values) == 3
                    and all(integer(x) for x in values), f"{pos} 池统计格式错误")
            calls, retries, tokens = values
            require(tokens <= 10, f"{pos} 初始重试令牌不得超过 10")
            sent += calls
            extra += retries
            permitted = 0 if phase == "steady" else calls // 10 + tokens
            if retries > permitted:
                notes.append(f"{pool} 额外尝试 {retries} > {permitted}")
        require(ok <= sent <= n, f"{pos} 首次派发数与请求数或成功数矛盾")
        if notes:
            guards[arm].append(dict(scene=scene, phase=phase, round=rnd, reasons=notes))
        for key in ("requests", "successes", *SAFETY):
            counts[arm][key] += row[key]
        counts[arm]["first_calls"] += sent
        counts[arm]["extra_calls"] += extra
        triplet = groups[(scene, phase)][rnd]
        require(arm not in triplet, f"{pos} 同一轮组别重复")
        triplet[arm] = row
    for scene, phase in sorted(groups):
        key = f"{scene}/{phase}"
        require(all((scene, p) in groups for p in PHASES), f"{scene} 缺少阶段")
        rounds = groups[scene, phase]
        require(MIN_ROUNDS <= len(rounds) <= MAX_ROUNDS, f"{key} 有效轮数不足或过多")
        require(sorted(rounds) == list(range(1, len(rounds) + 1)), f"{key} 轮次应从 1 连续开始")
        seen, configs = set(), set()
        for rnd, triple in sorted(rounds.items()):
            require(set(triple) == set(ARMS), f"{key} 第 {rnd} 轮缺组")
            for field in ("requests", "seconds", "workload_id", "config_id"):
                require(len({row[field] for row in triple.values()}) == 1,
                        f"{key} 第 {rnd} 轮 {field} 不匹配")
            w = triple["candidate"]["workload_id"]
            require(w not in seen, f"{key} 重复使用同一轮负载")
            seen.add(w)
            configs.add(triple["candidate"]["config_id"])
        require(len(configs) == 1, f"{key} 不同轮配置变化，须拆分测试")
    return groups, guards, counts


@lru_cache(maxsize=128)
def median_rank(n, comparisons):
    # Largest one-based k with 2 * P[Bin(n,.5) < k] <= .05 / comparisons.
    total, choose, rank = 0, 1, 0
    for j in range((n+1)//2):
        total += choose
        if 40 * comparisons * total > 1 << n:
            break
        rank = j + 1
        choose = choose * (n-j) // (j+1)
    require(rank > 0, "场景数量相对轮数过多，无法构造同时区间")
    return rank


def interval(values, family):
    xs = sorted(values)
    rank = median_rank(len(xs), family)
    return dict(median=statistics.median(xs), low=xs[rank-1], high=xs[-rank], rank=rank)


def gain(c, b):
    return {
        "p95_gain_pct": 100 * (1 - c["p95_ms"] / b["p95_ms"]),
        "success_delta_pp": 100 * (c["successes"] - b["successes"]) / b["requests"],
        "goodput_gain_pct": 100 * (c["successes"] / b["successes"] - 1),
    }


def raw_medians(rows):
    return dict(
        success_pct=statistics.median(100 * r["successes"] / r["requests"] for r in rows),
        p95_ms=statistics.median(r["p95_ms"] for r in rows),
        goodput_rps=statistics.median(r["successes"] / r["seconds"] for r in rows),
        calls_per_request=statistics.median(
            sum(pool[0] + pool[1] for pool in r["pools"].values()) / r["requests"]
            for r in rows),
    )


def compare(data):
    groups, guards, counts = prepare(data)
    # Three metrics for each group, including diagnostic throughput in congestion.
    family = len(groups) * len(BASES) * len(LIMITS)
    result = []
    lead_by_scene = defaultdict(list)
    for (scene, phase), rounds in sorted(groups.items()):
        for baseline in BASES:
            pairs = [gain(t["candidate"], t[baseline]) for _, t in sorted(rounds.items())]
            intervals = {name: interval([p[name] for p in pairs], family) for name in LIMITS}
            status, misses = "parity", []
            for name, limit in LIMITS.items():
                if name == "goodput_gain_pct" and phase != "steady":
                    continue
                stats = intervals[name]
                if stats["low"] + EPSILON < limit:
                    miss = "failed" if stats["high"] + EPSILON < limit else "insufficient"
                    if miss == "failed" or status == "parity":
                        status = miss
                    misses.append(dict(metric=name, threshold=limit, status=miss))
            if phase == "congested":
                lead_by_scene[scene].append(intervals["p95_gain_pct"]["low"] + EPSILON >= LEAD)
            result.append(dict(scene=scene, phase=phase, baseline=baseline, rounds=len(rounds),
                               config_id=rounds[1]["candidate"]["config_id"],
                               status=status, metrics=intervals, misses=misses,
                               medians={arm: raw_medians([t[arm] for t in rounds.values()])
                                        for arm in ("candidate", baseline)}))
    leaders = []
    if guards["candidate"] or any(r["status"] == "failed" for r in result):
        status = "failed"
    elif any(r["status"] == "insufficient" for r in result):
        status = "insufficient"
    else:
        leaders = sorted(scene for scene, checks in lead_by_scene.items() if all(checks))
        status = "lead" if leaders else "parity"
    return dict(schema=SCHEMA, status=status, label=LABELS[status],
                revisions=data["revisions"], comparisons=family,
                leading_congested_scenes=leaders, observations=counts, guards=guards,
                paired_intervals=result)


def evaluate(data):
    try:
        return compare(data)
    except Invalid as exc:
        return dict(schema=SCHEMA, status="insufficient", label=LABELS["insufficient"],
                    reason=str(exc))


def fixture():
    def h(s):
        return hashlib.sha256(s.encode("utf-8")).hexdigest()
    rows = []
    for p in PHASES:
        for rnd in range(1, 21):
            for arm in ARMS:
                latency = 85 if arm == "candidate" and p == "congested" else 100
                rows.append(dict(arm=arm, phase=p, scene="demo", round=rnd,
                                 config_id=h("test-config-" + p),
                                 workload_id=h(f"test-seed-{p}-{rnd}"),
                                 requests=1000, successes=999, seconds=60, p95_ms=latency,
                                 duplicate_effects=0, false_successes=0, post_commit_replays=0,
                                 pools={"A": [1000, 0, 10]}))
    return dict(schema=SCHEMA, revisions=dict(candidate="test-C", laiai_base="test-B",
                                             new_api="test-N"), rows=rows)


def self_test():
    checked = []
    def expect(name, data, expected):
        out = evaluate(data)
        if out["status"] != expected:
            raise RuntimeError(f"{name}: expected {expected}, got {out}")
        checked.append(name)
        return out

    x = expect("inclusive_lead", fixture(), "lead")
    if len(x["paired_intervals"]) != 4 or x["comparisons"] != 12 or median_rank(20, 12) != 4:
        raise RuntimeError("paired interval rank")
    for value, status in [(85.01, "parity"), (105, "parity"), (105.01, "failed")]:
        d = fixture()
        for r in d["rows"]:
            if r["arm"] == "candidate" and r["phase"] == "congested":
                r["p95_ms"] = value
        expect(f"latency_{value}", d, status)
    d = fixture()
    for r in d["rows"]:
        if r["arm"] == "new_api" and r["phase"] == "congested":
            r["p95_ms"] = 95
    expect("one_baseline_faster", d, "parity")
    for losses, status in [(1, "lead"), (2, "failed")]:
        d = fixture()
        for r in d["rows"]:
            if r["arm"] == "candidate":
                r["successes"] -= losses
        expect(f"success_delta_{losses}", d, status)
    for field, value in [("seconds", 0), ("requests", 999), ("successes", True),
                         ("successes", 1001), ("workload_id", "a"*64),
                         ("config_id", "b"*64), ("p95_ms", float("nan"))]:
        d = fixture()
        d["rows"][1][field] = value
        expect(f"invalid_{field}_{value}", d, "insufficient")
    for key in SAFETY:
        d = fixture()
        d["rows"][0][key] = 1
        expect(f"guard_{key}", d, "failed")
    for idx, retries, status in [(0, 1, "failed"), (60, 110, "lead"), (60, 111, "failed")]:
        d = fixture()
        d["rows"][idx]["pools"]["A"][1] = retries
        expect(f"retry_{idx}_{retries}", d, status)
    d = fixture()
    d["rows"][1]["false_successes"] = 1
    out = expect("base_guard_reported", d, "lead")
    if len(out["guards"]["laiai_base"]) != 1:
        raise RuntimeError("missing baseline evidence")
    d = fixture()
    d["rows"].pop()
    expect("arm_missing", d, "insufficient")
    d = fixture()
    d["rows"].append(d["rows"][0])
    expect("duplicate_arm", d, "insufficient")
    d = fixture()
    del d["rows"][0]["false_successes"]
    expect("field_missing", d, "insufficient")
    d = fixture()
    d["rows"] = d["rows"][:-3]
    expect("rounds_insufficient", d, "insufficient")
    d = fixture()
    d["rows"] = d["rows"][:60]
    expect("phase_missing", d, "insufficient")
    d = fixture()
    for r in d["rows"][3:6]:
        r["workload_id"] = d["rows"][0]["workload_id"]
    expect("reused_workload", d, "insufficient")
    d = fixture()
    for r in d["rows"]:
        if r["arm"] == "candidate" and r["round"] % 2 == 0:
            r["p95_ms"] = 120
    expect("uncertain_interval", d, "insufficient")
    d = fixture()
    for r in d["rows"]:
        r.update(requests=10000, successes=100, pools={"A": [10000, 0, 10]})
        if r["arm"] != "candidate":
            r["successes"] = 104
    x = expect("goodput_floor", d, "failed")
    if not any(m["metric"] == "goodput_gain_pct" for p in x["paired_intervals"] for m in p["misses"]):
        raise RuntimeError("goodput not checked")
    d = fixture()
    other = fixture()
    for r in other["rows"]:
        r.update(scene="second", p95_ms=100)
    d["rows"].extend(reversed(other["rows"]))
    x = expect("two_scenes", d, "lead")
    if x["leading_congested_scenes"] != ["demo"] or len(x["paired_intervals"]) != 8:
        raise RuntimeError("incorrect scope of lead")
    d = fixture()
    for r in d["rows"]:
        if r["round"] == 1:
            r["config_id"] = "2"*64
    expect("config_drift", d, "insufficient")
    d = fixture()
    d["rows"][60]["pools"] = {"A": [500, 61, 10], "B": [500, 0, 10]}
    expect("per_pool_budget", d, "failed")
    d = fixture()
    d["rows"][0]["round"] = 21
    expect("incomplete_pair", d, "insufficient")
    d = fixture()
    d["rows"][0]["seconds"] = 30
    expect("duration_mismatch", d, "insufficient")
    try:
        json.loads('{"n":1,"n":2}', object_pairs_hook=unique_keys)
    except Invalid:
        checked.append("duplicate_json_key")
    else:
        raise RuntimeError("duplicate key not rejected")
    return {"self_test": "PASS", "count": len(checked), "checks": checked}


def main():
    p = argparse.ArgumentParser(description="R14 仅分析离线合成回放 JSON，报告写至标准输出")
    p.add_argument("input", nargs="?", help="本地输入 JSON 文件")
    p.add_argument("--self-test", action="store_true", help="运行内置正负对照")
    p.add_argument("--example", action="store_true", help="输出合成样本，仅供检查格式")
    args = p.parse_args()
    if sum([bool(args.input), args.self_test, args.example]) != 1:
        p.error("给出一个本地文件或使用 --self-test / --example")
    if args.self_test:
        out = self_test()
    elif args.example:
        out = fixture()
    else:
        try:
            raw = Path(args.input).read_bytes()
            data = json.loads(raw.decode("utf-8"), object_pairs_hook=unique_keys,
                              parse_constant=reject_constant)
            out = evaluate(data)
            out["input_sha256"] = hashlib.sha256(raw).hexdigest()
        except (OSError, ValueError, RecursionError) as exc:
            out = dict(status="insufficient", label=LABELS["insufficient"], reason=str(exc))
    print(json.dumps(out, ensure_ascii=False, allow_nan=False, indent=2))
    return {"insufficient": 2, "failed": 1}.get(out.get("status"), 0)


if __name__ == "__main__":
    sys.exit(main())
