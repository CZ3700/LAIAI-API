"""Join client, upstream, transport and native records for each offer."""

from collections import Counter, defaultdict
import itertools
import gzip
import json
import math
import subprocess
import sys

from build import ARMS, HERE, fingerprint, write_json

POOLS = ("A", "B", "C", "D")


def distribution(values, scale=1e6):
    data = sorted(values)
    return {str(p): data[math.ceil(len(data) * p / 100) - 1] / scale if data else None for p in (50, 95, 99)}


def lines(path):
    archive = path.with_suffix(".jsonl.gz")
    if archive.is_file() == path.is_file():
        raise ValueError("missing or ambiguous raw evidence for " + path.name)
    stream = gzip.open(archive, "rt", encoding="utf8") if archive.is_file() else path.open(encoding="utf8")
    with stream as f:
        return [json.loads(line) for line in f]


def grouped(records, key):
    groups = defaultdict(list)
    for record in records:
        groups[record[key]].append(record)
    return groups


def resources(nodes, i, requests, issues):
    result = []
    for node in nodes:
        samples = [s for s in node if s["kind"] == "sample"]
        start = [n for n, s in enumerate(samples) if s["marker"] == f"begin-{i}"]
        stop = [n for n, s in enumerate(samples) if s["marker"] == f"end-{i}"]
        if len(start) != 1 or len(stop) != 1 or start[0] >= stop[0]:
            issues.add("resource markers missing")
            return None
        samples = samples[start[0] : stop[0] + 1]
        first, last = samples[0], samples[-1]
        row = {k: last[k] - first[k] for k in ("cpu_ns", "total_alloc", "allocs")}
        if min(row.values()) < 0 or last["at_ns"] <= first["at_ns"]:
            issues.add("resource clock or counter reset")
        for k in ("peak_rss", "peak", "goroutines", "fds"):
            row[k] = max(s[k] for s in samples) if all(k in s for s in samples) else None
        result.append(row)
    return {
        "nodes": result,
        "cpu_seconds_per_10k": sum(r["cpu_ns"] for r in result) * 10000 / requests / 1e9,
        "allocations_per_request": sum(r["allocs"] for r in result) / requests,
        "bytes_per_request": sum(r["total_alloc"] for r in result) / requests,
    }


def balances(arm, nodes, i):
    values = []
    for node in nodes:
        for boundary in ("begin", "end"):
            entries = [e for e in node if e["kind"] == "budget" and e["marker"] == f"{boundary}-{i}"]
            if len(entries) != 1:
                return None
            b = entries[0]
            if arm == "candidate":
                units = b.get("units", {})
                if (
                    b.get("source") != "redis-tenths"
                    or set(units) != set(POOLS)
                    or not all(type(n) is int and 0 <= n <= 100 for n in units.values())
                ):
                    return None
                cooldown = b.get("cooldown_ms", {})
                if set(cooldown) != set(POOLS) or not all(
                    type(ms) is int and ms >= 0 for ms in cooldown.values()
                ):
                    return None
                if boundary == "begin":
                    values.append(units)
            elif b.get("source") == "no-pooled-budget":
                # The two pinned sources grant no pooled tokens. Do not
                # convert their per-call retry limit into starting stock.
                if boundary == "begin":
                    values.append(dict.fromkeys(POOLS, 0))
            else:
                return None
    if not values or any(v != values[0] for v in values):
        return None
    return {k: [0, 0, n // 10] for k, n in values[0].items()}


def collect(arm, block, index, round_no, clients, nodes, receipts, max_lag_ms):
    issues = set()
    planned = {j["ref"]: j["at_ns"] for j in block["jobs"]}
    offers = set(planned)
    total = len(block["jobs"])
    if len(offers) != total or Counter(c["ref"] for c in clients) != Counter(offers):
        issues.add("client offers do not match plan")
    lag_violations = sum(not 0 <= c["lag_ns"] <= max_lag_ms * 1e6 for c in clients)
    if lag_violations or any(not c["started"] or c["written"] != 1 for c in clients):
        issues.add("late, missed or replayed client offer")
    all_events = grouped(itertools.chain.from_iterable(nodes), "kind")
    if any(len([x for x in node if x["kind"] == "config"]) != 1 for node in nodes):
        issues.add("configuration absent")
    if all_events["unattributed"] or len(all_events["summary"]) != len(nodes):
        issues.add("incomplete gateway observer")
    if any(s["active"] != 0 or s.get("drops", 0) != 0 for s in all_events["summary"]):
        issues.add("gateway did not drain")
    if arm == "candidate" and (
        len(all_events["attempt_summary"]) != len(nodes)
        or any(s["drops"] for s in all_events["attempt_summary"])
    ):
        issues.add("attempt record missing")
    for e in all_events["budget"]:
        if e["marker"] == f"end-{index}" and "metrics" in e:
            if any(
                e["metrics"][k]
                for k in ("active", "dispatches_in_flight", "queued", "log_drops", "attempt_drops")
            ):
                issues.add("undrained candidate or dropped records")
    pools = balances(arm, nodes, index)
    if pools is None:
        issues.add("starting budget cannot be verified")
    stats = resources(nodes, index, total, issues)
    by_id = grouped(all_events["invocation"], "request_id")
    attempts = grouped(all_events["attempt"], "request_id")
    ingress = grouped(all_events["ingress"], "ref")
    request_ids = [event["request_id"] for event in all_events["ingress"]]
    if len(set(request_ids)) != len(request_ids):
        issues.add("non-unique gateway request IDs")
    transports = grouped(all_events["transport"], "ref")
    upstream = grouped(receipts, "ref")
    complete = []
    duplicate = false_success = post_commit = 0
    valid_targets = arrived = transmission_count = 0
    counters = Counter()
    for c in clients:
        ref = c["ref"]
        if c["valid"] and c["in_window"]:
            complete.append(c)
            if (
                not 0
                < c["headers_ns"]
                <= c["first_byte_ns"]
                <= c["first_ns"]
                <= c["terminal_ns"]
                <= c["elapsed_ns"]
                or not c["first_byte_ns"] <= c["last_byte_ns"] <= c["elapsed_ns"]
                or c["status"] != 200
                or not c["claimed"]
                or c.get("error")
                or planned.get(ref, 0) + c["lag_ns"] + c["elapsed_ns"]
                > block["inject_ns"] + block["grace_ns"]
            ):
                issues.add("contradictory client success")
        else:
            counters[c.get("error", "late")] += 1
        if len(ingress[ref]) != 1 or not ingress[ref][0].get("request_id"):
            issues.add("missing or repeated gateway ingress")
            continue
        incoming = ingress[ref][0]
        rid = incoming["request_id"]
        if c["status"] and incoming["status"] != c["status"]:
            issues.add("proxy and gateway disagree on HTTP status")
        logs = by_id[rid]
        physical = sorted(transports[ref], key=lambda x: x["at_ns"])
        native = sorted(attempts[rid], key=lambda x: x["event"]["attempt"])
        if c["valid"] and sum(record["success"] for record in logs) != 1:
            issues.add("successful operation without one native success")
        if c["valid"] and not physical:
            issues.add("successful operation missing dispatch")
        if arm == "candidate":
            if len(native) != len(physical) or any(
                a["event"]["attempt"] != n + 1 or a["event"]["released_us"] <= 0 for n, a in enumerate(native)
            ):
                issues.add("candidate attempt count or release mismatch")
            if any(a["event"]["committed"] for a in native[:-1]) and not any(
                t["post_commit"] for t in physical
            ):
                issues.add("native and live commit disagree")
            if any(log.get("attempts") != len(physical) for log in logs):
                issues.add("candidate aggregate and transport count disagree")
        if not c["valid"] and (
            c["claimed"]
            or any(log["success"] for log in logs)
            or any(a["event"]["terminal"] == "completed" for a in native)
        ):
            false_success += 1
        delivered = Counter()
        for n, t in enumerate(physical):
            tries = t["gets"]
            if (
                t["pool"] not in POOLS
                or tries < 1
                or not 0 <= t["writes"] <= tries
                or not 0 <= t["post_commit"] <= tries
            ):
                issues.add("incomplete transport trace")
                continue
            if not t["writes"] and (not t["error"] or not t["connect_errors"]):
                issues.add("cannot attribute unsent dispatch")
            if incoming["committed_ns"] and t["at_ns"] > incoming["committed_ns"] and not t["post_commit"]:
                issues.add("missing post-commit observation")
            if pools is not None:
                p = pools[t["pool"]]
                p[0] += int(n == 0)
                p[1] += tries - int(n == 0)
            transmission_count += tries
            post_commit += t["post_commit"]
            delivered[t["pool"]] += t["writes"]
        actual = upstream[ref]
        if +delivered != Counter(x["pool"] for x in actual):
            issues.add("written and received upstream calls disagree")
        arrived += len(actual)
        valid_targets += sum(x["input_ok"] for x in actual)
        if any(not x["input_ok"] for x in actual):
            issues.add("upstream input or authority mismatch")
        accepted = sum(x["accepted"] for x in actual)
        if accepted and not logs:
            issues.add("accepted upstream operation missing native outcome")
        if c["valid"] and not accepted:
            issues.add("delivery without upstream acceptance")
        duplicate += max(0, accepted - 1)
    first = distribution(c["first_ns"] for c in complete)
    seen_guards = dict(
        duplicate_effects=duplicate, false_successes=false_success, post_commit_replays=post_commit
    )
    last_offer = max(
        (planned[c["ref"]] + c["lag_ns"] for c in clients if c["started"] and c["ref"] in planned),
        default=None,
    )
    summary = dict(
        requests=total,
        successes=len(complete),
        first_ms=first,
        errors=dict(counters),
        completed_ms=distribution(c["elapsed_ns"] for c in complete),
        first_byte_ms=distribution(c["first_byte_ns"] for c in complete),
        last_byte_ms=distribution(c["last_byte_ns"] for c in complete),
        interframe_ms=distribution(v for c in complete for v in c.get("gaps_ns", [])),
        lag_ms=distribution(c["lag_ns"] for c in clients),
        resources=stats,
        lag_max_ms=max((c["lag_ns"] / 1e6 for c in clients), default=None),
        lag_violations=lag_violations,
        last_offer_ns=last_offer,
        observed_guard_lower_bounds=seen_guards,
        http=dict(Counter(str(c["status"]) for c in clients)),
        rejected=sum(c["status"] in (429, 503) for c in clients),
        target_correct=valid_targets / arrived if arrived else None,
        attempts=transmission_count,
        amplification=transmission_count / total,
        upstream_received=arrived,
    )
    # A missing source is never a zero-valued guard. Preserve the measured
    # subset above and give the unchanged gate an explicitly incomplete row.
    row = dict(
        arm=arm,
        round=round_no,
        scene=block["scene"],
        phase=block["phase"],
        workload_id=fingerprint(block),
        config_id=None,
        seconds=(block["inject_ns"] + block["grace_ns"]) / 1e9,
        requests=total,
        successes=len(complete),
        p95_ms=first["95"],
        pools=pools,
        **(seen_guards if not issues else dict.fromkeys(seen_guards)),
    )
    return {"row": row, "stats": summary, "missing": sorted(issues), "settings": all_events["config"]}


def validate_pair(peers, conditions):
    if set(peers) != set(ARMS):
        raise ValueError("exactly three arms are required")
    for field in ("scene", "phase", "round", "workload_id", "seconds", "requests"):
        if len({a["row"][field] for a in peers.values()}) != 1:
            raise ValueError("unpaired " + field)
    configs = {}
    for name, x in peers.items():
        settings = x["settings"]
        if (
            x["row"]["arm"] != name
            or len(settings) != conditions["nodes"]
            or any(y != settings[0] for y in settings)
        ):
            raise ValueError("node configuration changed")
        config = settings[0]
        want = 1 if name == "new_api" and conditions["profile"] == "default" else 3
        profile = conditions["profile"]
        expected = {
            "new_api": ("native", None),
            "candidate": ("active", "latency-v2") if profile == "tuned" else ("shadow", "order"),
            "laiai_base": ("legacy", "latency" if profile == "tuned" else "order"),
        }
        if (
            config["max_sends"] != want
            or not config["redis"]
            or (name == "new_api" and not config["log_consume"])
            or (name == "candidate" and config["telemetry"] != "full")
            or (config["mode"], config.get("policy")) != expected[name]
            or config["runtime_procs"] * conditions["nodes"] != conditions["cpu_runtime_threads"]
            or config["memory_bytes"] * conditions["nodes"] != conditions["go_memory_mib"] * 1024 * 1024
        ):
            raise ValueError("unexpected product settings")
        if profile == "tuned" and any(
            config[k] != value
            for k, value in {
                "sql_open": 128,
                "sql_idle": 64,
                "sql_lifetime": 300,
                "relay_idle": 4096,
                "relay_idle_host": 512,
            }.items()
        ):
            raise ValueError("unequal tuned connection budgets")
        configs[name] = config
    return dict(conditions, product_settings=configs)


def validate_sessions(peers, order, conditions, previous):
    # Controller timestamps share one monotonic clock. Agent clocks do not.
    if tuple(sorted(order)) != tuple(sorted(ARMS)):
        raise ValueError("unregistered arm order")
    last = max((p["stats"]["window"]["closed_ns"] for p in previous.values()), default=0)
    live = set()
    for arm in order:
        item = peers[arm]
        window = item["stats"]["window"]
        processes = window["processes"]
        persistent = conditions["mode"] != "study"
        prior = previous[arm]["stats"] if persistent and previous else None
        if not last <= window["open_ns"] < window["closed_ns"]:
            item["missing"].append("overlapping or out-of-order load windows")
        last = window["closed_ns"]
        if (
            len(set(processes)) != 5 + conditions["nodes"]
            or live.intersection(processes)
            or window["sequence"] != (prior["window"]["sequence"] + 1 if prior else 0)
            or prior
            and prior["window"]["processes"] != processes
        ):
            item["missing"].append("service isolation or continuity lost")
        if persistent:
            live.update(processes)
        if arm != "candidate":
            continue

        def stock(stats, stage):
            key = f"{stage}-{stats['window']['sequence']}"
            rows = [b.get("units") for b in stats["balances"] if b["marker"] == key]
            if len(rows) == conditions["nodes"] and all(x == rows[0] for x in rows):
                return rows[0]

        start = stock(item["stats"], "pre")
        expected = stock(prior, "end") if prior else dict.fromkeys(POOLS, 100)
        if (
            not start
            or start != expected
            or not stock(item["stats"], "end")
            or not item["stats"]["warm_offers"]
            and start != stock(item["stats"], "begin")
        ):
            item["missing"].append("retry balance changed outside a registered window")


def read_arm(folder, arm, block, round_no, nodes, max_lag_ms):
    window = json.loads((folder / "window.json").read_bytes())
    if (
        window["workload_id"] != fingerprint(block)
        or window["origin_workload_id"] != window["workload_id"]
        or window["cutoff_ns"] != block["inject_ns"] + block["grace_ns"]
        or window["arm"] != arm
    ):
        raise ValueError("window signature mismatch")
    gw = [lines(folder / f"node{n}.jsonl") for n in range(1, nodes + 1)]
    upstream = lines(folder / "upstream.jsonl")
    registered = {j["ref"] for j in block["jobs"] + block["warm"]}
    events = [x for node in gw for x in node]
    observed = {x["ref"] for x in events if x["kind"] in ("transport", "ingress")}
    if (observed | {x["ref"] for x in upstream}) - registered:
        raise ValueError("unregistered requests in captures")
    clients = lines(folder / "client.jsonl")
    row = collect(arm, block, window["sequence"], round_no, clients, gw, upstream, max_lag_ms)
    if (
        window["clock"] != "monotonic"
        or window["warm_actual_ns"] < block["warm_ns"]
        or window["client_elapsed_ns"] < block["inject_ns"]
        or window["drain_actual_ns"] != window["client_elapsed_ns"] - block["inject_ns"]
        or not window["client_elapsed_ns"] <= window["gateway_elapsed_ns"] <= window["controller_ns"]
    ):
        row["missing"].append("inconsistent observation clocks")
    row["stats"]["window"] = window
    row["stats"]["window_difference_ms"] = (window["client_elapsed_ns"] - window["cutoff_ns"]) / 1e6
    row["stats"]["goodput_per_second"] = row["row"]["successes"] / row["row"]["seconds"]
    row["stats"]["late_valid"] = sum(c["valid"] and not c["in_window"] for c in clients)
    row["stats"]["final_failed"] = sum(not c["valid"] for c in clients)
    row["stats"]["delivered_per_second"] = (
        sum(c["valid"] for c in clients) * 1e9 / window["client_elapsed_ns"]
    )
    row["stats"]["warm_offers"] = len(block["warm"])
    row["stats"]["balances"] = [
        {k: v for k, v in x.items() if k != "metrics"} for x in events if x["kind"] == "budget"
    ]
    if block["warm"]:
        warm = lines(folder / "warm.jsonl")
        row["stats"]["warm_successes"] = sum(c["valid"] for c in warm)
        row["stats"]["warm_lag_max_ms"] = max((c["lag_ns"] / 1e6 for c in warm), default=None)
        if Counter(c["ref"] for c in warm) != Counter(j["ref"] for j in block["warm"]) or any(
            not c["started"] or c["written"] != 1 or not 0 <= c["lag_ns"] <= max_lag_ms * 1e6 for c in warm
        ):
            row["missing"].append("warm-up schedule not met")
    return row


def evaluate(folder, versions, rows):
    payload = dict(schema="laiai-r14-v1", revisions=versions, rows=rows)
    path = folder / "gate-input.json"
    write_json(path, payload)
    proc = subprocess.run(
        [sys.executable, "-B", HERE.parent / "benchmark_gate.py", path], capture_output=True, text=True
    )
    result = json.loads(proc.stdout)
    if proc.returncode not in (0, 1, 2) or result.get("status") not in (
        "lead",
        "parity",
        "insufficient",
        "failed",
    ):
        raise RuntimeError("offline gate did not complete")
    write_json(folder / "gate.json", result)
    return result
