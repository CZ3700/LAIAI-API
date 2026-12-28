"""Join client, upstream, transport and native records for each offer."""

from collections import Counter, defaultdict
import itertools
import gzip
import json
import math
import subprocess
import sys

from build import ARMS, HERE, canonical, fingerprint, write_json
from affinity import gateway_groups, service_masks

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


def native_outcome(arm, record):
    """True/False are explicit native results. None is not evidence of either."""
    if arm != "new_api":
        value = record.get("success")
        return value if type(value) is bool else None
    # Constant values and policy event schema pinned to rc.53. A consume
    # record can coexist with a documented stream failure or partial bill.
    if record.get("status") == 5:  # LogTypeError
        return False
    if record.get("status") != 2:  # LogTypeConsume
        return None
    status, response = record.get("stream_status"), record.get("response_status")
    decision = record.get("decision")
    if (decision == "stream_not_successful" or record.get("empty_failure") is True
            or status == "error" or response in ("failed", "incomplete", "cancelled", "canceled")):
        return False
    if (decision != "request_completed" or response not in ("", "completed")
            or record.get("empty_failure") is not False or type(record.get("stream")) is not bool
            or status != ("ok" if record["stream"] else "")):
        return None
    return True


def fault_summary(jobs, receipts, faults):
    """Validate the script at the pool actually reached. Never force a route."""
    planned = {j["ref"]: j for j in jobs}
    counts = dict(planned_a_slow=sum(j["a_slow"] for j in jobs),
                  planned_a_reject=sum(j["a_reject"] for j in jobs), a_offers=0, a_delayed=0,
                  a_rejected=0, d_offers=0, d_peak=0, d_rejected=0, canceled=0)
    rejected, accepted, issues = {}, {}, set()
    for event in receipts:
        ref, pool = event["ref"], event["pool"]
        if ref not in planned:
            continue
        if not event["input_ok"] or pool not in POOLS or event["active"] <= 0:
            issues.add("invalid request at fault injector")
            continue
        plan = planned[ref]
        if pool == "A":
            counts["a_offers"] += 1
        if pool == "D":
            counts["d_offers"] += 1
            counts["d_peak"] = max(counts["d_peak"], event["active"])
        reject = (pool == "A" and plan["a_reject"]) or (
            pool == "D" and plan["d_limited"] and event["active"] > faults["d_congested_concurrency"])
        if reject:
            if event["status"] != 429 or event["accepted"] or event["delay_ns"] != 0:
                issues.add("upstream rejection script mismatch")
            else:
                counts[pool.lower() + "_rejected"] += 1
                rejected[ref] = min(event["at_ns"], rejected.get(ref, math.inf))
            continue
        slow = pool == "A" and plan["a_slow"]
        wait = (faults["base_delay_ms"] + int(slow) * faults["a_middle_third_extra_ms"]) * 1_000_000
        counts["a_delayed"] += int(slow)
        counts["canceled"] += int(event["canceled"])
        if (not event["accepted"] or event["delay_ns"] != wait
                or event["end_ns"] < event["at_ns"]
                or event["status"] not in ((0, 200) if event["canceled"] else (200,))
                or event["status"] == 200 and event["end_ns"] - event["at_ns"] < wait):
            issues.add("upstream delay or acceptance script mismatch")
        if event["accepted"]:
            accepted[ref] = max(event["at_ns"], accepted.get(ref, -1))
    counts["recovered_after_reject"] = sum(accepted.get(k, -1) > at for k, at in rejected.items())
    return counts, sorted(issues)


# A denied target can be followed by a successful retry. Keep these causes
# distinct from final rejections and from the independent transmission count.
_COUNTERS = {
    "dispatch_denials": (
        "chat_no_candidate", "dispatch_lease", "circuit_open", "circuit_unavailable",
        "grant_changed", "source_unavailable", "credential", "token_window",
        "request_window", "dispatch_budget", "pool_cooldown", "first_pool_unavailable",
        "retry_unavailable",
    ),
    "rejected": ("capacity_or_rate", "unavailable", "other"),
}


def denial_windows(nodes, index):
    """Compare drained snapshots per gateway before combining any counts."""
    windows = []
    boundaries = [f"{step}-{index}" for step in ("pre", "begin", "end")]
    for node in nodes:
        events = [e for e in node if e["kind"] == "budget"]
        if [e.get("marker") for e in events] != boundaries:
            return None
        snapshots = [e.get("metrics") for e in events]
        if not all(isinstance(s, dict) for s in snapshots):
            return None
        row = {"warm": {}, "measured": {}}
        for group, keys in _COUNTERS.items():
            stages = [s.get(group) for s in snapshots]
            for stage in stages:
                if not isinstance(stage, dict) or stage.keys() != set(keys):
                    return None
                if any(type(v) is not int or not 0 <= v < 2**63 for v in stage.values()):
                    return None
            for label, start, end in zip(("warm", "measured"), stages, stages[1:]):
                changes = {k: end[k] - start[k] for k in keys}
                if min(changes.values()) < 0:
                    return None
                row[label][group] = changes
        windows.append(row)
    return windows or None


# Cumulative counters can increase outside measured windows (for example,
# while flushing logs). Only subtract adjacent boundaries on the same node.
POOL_COUNTERS = ("waits", "wait_ns", "idle_closed", "idle_time_closed", "lifetime_closed")
POOL_FIELDS = {"limit", "opened", "busy", "idle", *POOL_COUNTERS}


def pool_change(start, end):
    return {k: end[k] - start[k] for k in POOL_COUNTERS}


def valid_pool(values, limit):
    return (
        isinstance(values, dict) and set(values) == POOL_FIELDS
        and all(type(n) is int and 0 <= n < 2**63 for n in values.values())
        and type(limit) is int and values["limit"] == limit
        and values["opened"] == values["busy"] + values["idle"] <= limit
    )


def capture_pools(nodes, index, stats, required):
    groups = [[e for e in node if e["kind"] == "primary_pool"] for node in nodes]
    if not required:
        return ["unregistered primary pool observation"] if any(groups) else []
    invalid = ["primary pool observation incomplete"]
    windows = []
    stages = ("pre", "begin", "end")
    for number, (node, records) in enumerate(zip(nodes, groups), start=1):
        limits = [e.get("sql_open") for e in node if e["kind"] == "config"]
        if len(limits) != 1 or len(records) != len(stages):
            return invalid
        row = {}
        for stage, event in zip(stages, records):
            if (event.get("node") != f"node{number}" or event.get("marker") != f"{stage}-{index}"
                    or not valid_pool(event.get("values"), limits[0])):
                return invalid
            # Keep the boundary independent of reusable input events.
            row[stage] = event["values"].copy()
        row["warm"] = pool_change(row["pre"], row["begin"])
        row["measured"] = pool_change(row["begin"], row["end"])
        if any(n < 0 for phase in ("warm", "measured") for n in row[phase].values()):
            return invalid
        windows.append(row)
    if not windows:
        return invalid
    stats["db_pools"] = windows
    return []


def pools_continuous(prior, current):
    left, right = prior.get("db_pools"), current.get("db_pools")
    if not left or not right or len(left) != len(right):
        return False
    for a, b in zip(left, right):
        if a["end"]["limit"] != b["pre"]["limit"] or min(pool_change(a["end"], b["pre"]).values()) < 0:
            return False
    return True


def check_runtime(arm, nodes, index, stats, *, denials=False):
    problems, observed = set(), []
    for node in nodes:
        if arm == "candidate":
            records = {e.get("marker"): e["metrics"].get("adaptive")
                       for e in node if e["kind"] == "budget" and isinstance(e.get("metrics"), dict)}
            start, end = (records.get(f"{m}-{index}") for m in ("begin", "end"))
            if not start or not end or start["mode"] != end["mode"]:
                problems.add("adaptive sampling incomplete")
                continue
            delta = {k: end[k] - start[k] for k in
                     ("chosen", "plan_miss", "shadow_compared", "shadow_different", "dropped")}
            if min(delta.values()) < 0:
                problems.add("adaptive counters regressed")
            observed.append(dict(delta, mode=end["mode"]))
        elif arm == "new_api":
            samples = [e for e in node if e["kind"] == "monitor"]
            required = {f"{m}-{index}" for m in ("pre", "begin", "end")}
            if (len(samples) != 3 or {e["marker"] for e in samples} != required
                    or any(not 0 <= e["sample_age_ms"] < 30_000 for e in samples)):
                problems.add("reference monitor sample stale or missing")
            observed.append(samples)
    if arm == "candidate":
        stats["adaptive"] = observed
        if denials:
            counts = denial_windows(nodes, index)
            if counts is None:
                problems.add("dispatch denial evidence incomplete")
            else:
                stats["denial_windows"] = counts
    if arm == "new_api":
        stats["monitor"] = observed
    return sorted(problems)


def arrival_breakdown(clients, max_lag_ms):
    """Preserve total generator delay. Negative ready times are unused lead."""
    parts = {k: [] for k in ("ready", "sleep", "worker", "build")}
    late = []
    for c in clients:
        if not c["started"]:
            continue
        times = [c.get(k) for k in ("ready_ns", "wake_ns", "worker_ns", "lag_ns")]
        if any(type(v) is not int for v in times) or times[1] < 0 or times != sorted(times):
            raise ValueError("invalid arrival clocks")
        times[0] = max(0, times[0])
        values = dict(zip(parts, (end - start for start, end in zip([0] + times, times))))
        for k, v in values.items():
            parts[k].append(v)
        if times[-1] > max_lag_ms * 1e6:
            late.append(dict(ref=c["ref"], lag=times[-1] / 1e6, **{k: v / 1e6 for k, v in values.items()}))
    return dict(offered=len(clients), started=len(parts["ready"]), late=late,
                ms={k: distribution(v) for k, v in parts.items()})


def reconcile_usage(nodes):
    """Compare independent cumulative snapshots in integer units of 10^-8 USD."""
    first = None
    fields = {"keys", "accounts", "active", "held", "captured", "entries",
              "reserved_spent", "journal_spent", "overage", "key_spent", "balance_spent"}
    for events in nodes:
        summaries = [event.get("settlement") for event in events if event["kind"] == "summary"]
        if len(summaries) != 1 or not isinstance(summaries[0], dict):
            return None
        p = summaries[0]
        if (set(p) != fields or any(type(v) is not int or v < 0 for v in p.values())
                or p["keys"] != 1 or p["accounts"] != 1 or p["active"] or p["held"]
                or p["captured"] != p["entries"]
                or bool(p["captured"]) != bool(p["reserved_spent"])
                or p["reserved_spent"] != p["journal_spent"]
                or p["journal_spent"] + p["overage"] != p["balance_spent"]
                or p["key_spent"] != p["balance_spent"]
                or first is not None and first != p):
            return None
        first = p
    return first


# Only for the fixed R14 fixture. Each million input/output tokens costs
# 2/6 USD. A client that finishes after cutoff still received the reply.
FIXTURE_TOKENS = {
    "json": (256, 1024),
    "sse": (256, 1024),
    "tools": (256, 1024),
    "long": (32768, 1024),
    "embeddings": (256, 0),
}


def settlement_window(row, stats, prior):
    """Check one drained window using already reconciled, per-database snapshots."""
    after = stats["settlement"]
    before = prior["settlement"] if prior is not None else None
    if after is None or (prior is not None and before is None):
        return None

    def change(field):
        return after[field] - (before[field] if before is not None else 0)

    warm = stats.get("warm_successes") if stats["warm_offers"] else 0
    if warm is None:
        return None
    delivered = warm + row["successes"] + stats["late_valid"]
    prompt, output = FIXTURE_TOKENS[row["scene"]]
    expected = delivered * (2 * prompt + 6 * output) * 100
    # Each snapshot already matches capture entries to holds, key use to
    # balance, and journal + overage to total. Neither component can undo
    # earlier charges, even if the combined amount looks right.
    captures, spent = change("captured"), change("balance_spent")
    overage = change("overage")
    if captures != delivered or spent != expected or overage < 0 or change("journal_spent") < 0:
        return None
    return dict(captures=captures, spent=spent, overage=overage)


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
    ledger = Counter()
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
        outcomes = [native_outcome(arm, record) for record in logs]
        if None in outcomes:
            issues.add("unknown native outcome")
        ledger["consumption_records"] += sum(log.get("consumed") is True for log in logs)
        ledger["successful_records"] += outcomes.count(True)
        ledger["failed_records"] += outcomes.count(False)
        ledger["unknown_records"] += outcomes.count(None)
        ledger["upstream_completed_delivery_failed"] += sum(
            a["event"]["terminal"] == "completed" and a["event"].get("delivery") in ("failed", "partial")
            for a in native)
        if c["valid"] and outcomes.count(True) != 1:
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
            or any(outcomes)
            or any(a["event"]["terminal"] == "completed" and a["event"].get("delivery") == "delivered"
                   for a in native)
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
        recorded_outcomes=dict(ledger),
        verification_end_ms=distribution(c["verified_ns"] for c in complete if c.get("verified_ns")),
        verification_after_last_byte_ms=distribution(c["verified_ns"] - c["last_byte_ns"]
                                                     for c in complete if c.get("verified_ns")),
        completed_ms=distribution(c["elapsed_ns"] for c in complete),
        first_byte_ms=distribution(c["first_byte_ns"] for c in complete),
        last_byte_ms=distribution(c["last_byte_ns"] for c in complete),
        interframe_ms=distribution(v for c in complete for v in c.get("gaps_ns", [])),
        lag_ms=distribution(c["lag_ns"] for c in clients),
        resources=stats,
        lag_max_ms=max((c["lag_ns"] / 1e6 for c in clients), default=None),
        lag_violations=lag_violations,
        bad_writes=sum(not c["started"] or c["written"] != 1 for c in clients),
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
    if arm in ("candidate", "laiai_base"):
        proof = reconcile_usage(nodes)
        if proof is None or proof["captured"] < row["successes"]:
            issues.add("unreconciled key or credit usage")
        summary["settlement"] = proof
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
            or (name == "new_api" and (not config["log_consume"] or not config["monitor"]["Enabled"]
                                      or config["log_error"] != (profile == "tuned")))
            or (name == "candidate" and config["telemetry"] != "full")
            or (name != "new_api" and (config.get("usage_window_ms") != 200 or config.get("settings_warmed") is not True))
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
    live, groups = set(), set()
    for arm in order:
        item = peers[arm]
        window = item["stats"]["window"]
        processes = window["processes"]
        placement = conditions.get("cpu_partition")
        if type(window.get("driver_procs")) is not int or window["driver_procs"] != (2 if placement else 4):
            item["missing"].append("load-generator concurrency changed")
        if placement is not None:
            masks = service_masks(placement, conditions["nodes"])
            if conditions.get("cpu_runtime_threads") != 2 or canonical(window.get("affinity")) != canonical(
                {"before": masks, "after": masks}
            ):
                item["missing"].append("gateway or load-generator CPU partition missing or changed")
        elif "affinity" in window:
            item["missing"].append("unregistered CPU placement")
        persistent = conditions["mode"] != "study"
        prior = previous[arm]["stats"] if persistent and previous else None
        try:
            gateway_groups(window, prior and prior["window"], groups, conditions)
        except (ValueError, KeyError, IndexError, TypeError):
            item["missing"].append("missing or inconsistent gateway cgroup evidence")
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
        if "pool_observation" in conditions and prior is not None and not pools_continuous(prior, item["stats"]):
            item["missing"].append("primary pool counter continuity lost")
        if "settlement_observation" in conditions and arm in ("candidate", "laiai_base"):
            changes = settlement_window(item["row"], item["stats"], prior)
            if changes is None:
                item["missing"].append("unreconciled settlement change")
            else:
                item["stats"]["settlement_window"] = changes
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


def completion_kind(c, start, cutoff, drained):
    """Use the driver's monotonic clock. Include late completions in the same content checks."""
    if any(type(c.get(k)) is not bool for k in ("started", "claimed", "valid", "in_window")):
        return None
    times = ("headers_ns", "first_byte_ns", "first_ns", "terminal_ns", "last_byte_ns", "verified_ns", "elapsed_ns")
    if any(type(c.get(k)) is not int or c[k] < 0 for k in (*times, "status", "lag_ns", "written")):
        return None
    canceled = c.get("canceled_ns", 0)
    if type(canceled) is not int or not 0 <= canceled <= c["elapsed_ns"]:
        return None
    if not c["started"]:
        if any(c[k] for k in (*times, "written", "status", "claimed", "valid", "in_window")):
            return None
        return "not_started"

    sent = start + c["lag_ns"]
    done = sent + c["elapsed_ns"]
    # The driver reads elapsed before sampling in_window. A late flag can
    # legitimately accompany an earlier time. The converse is impossible.
    if sent >= cutoff or done > drained or (c["in_window"] and done > cutoff):
        return None
    if c["status"] != 0 and not 100 <= c["status"] <= 599:
        return None
    if not c["valid"]:
        if not c["status"]:
            return "no_response"
        return "invalid_content" if c["status"] == 200 else "http_error"

    if (c["status"] != 200 or c["written"] != 1 or not c["claimed"] or canceled
            or c.get("error", "") != ""
            or not 0 < c["headers_ns"] <= c["first_byte_ns"] <= c["first_ns"] <= c["terminal_ns"]
            or not c["first_byte_ns"] <= c["last_byte_ns"] <= c["verified_ns"] <= c["elapsed_ns"]
            or c["terminal_ns"] > c["verified_ns"]):
        return None
    return "on_time" if c["in_window"] else "late_valid"


def completion_counts(jobs, clients, cutoff, drained):
    pending = {job["ref"]: job["at_ns"] for job in jobs}
    if (type(cutoff) is not int or type(drained) is not int or min(cutoff, drained) <= 0
            or len(pending) != len(jobs) or len(jobs) != len(clients)):
        return None
    counts = dict(on_time=0, late_valid=0, not_started=0, no_response=0, http_error=0, invalid_content=0)
    for client in clients:
        start = pending.pop(client["ref"], None)
        if type(start) is not int or not 0 <= start < cutoff:
            return None
        kind = completion_kind(client, start, cutoff, drained)
        if kind is None:
            return None
        counts[kind] += 1
    return counts


def capture_completions(stats, missing, block, window, clients, warm):
    stats["completion"] = completion_counts(
        block["jobs"], clients, block["inject_ns"] + block["grace_ns"], window["client_elapsed_ns"]
    )
    if stats["completion"] is None:
        missing.append("inconsistent client completion")
    if block["warm"]:
        stats["warm_completion"] = completion_counts(block["warm"], warm, block["warm_ns"], window["warm_actual_ns"])
        if stats["warm_completion"] is None:
            missing.append("warm-up: inconsistent client completion")


def read_arm(folder, arm, block, round_no, nodes, max_lag_ms, faults, *,
             denials=False, pools=False, completions=False):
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
    row["stats"]["arrival"] = arrival_breakdown(clients, max_lag_ms)
    if (
        window["clock"] != "monotonic"
        or window["warm_actual_ns"] < block["warm_ns"]
        or window["client_elapsed_ns"] < block["inject_ns"]
        or window["drain_actual_ns"] != window["client_elapsed_ns"] - block["inject_ns"]
        or not window["client_elapsed_ns"] <= window["gateway_elapsed_ns"] <= window["controller_ns"]
    ):
        row["missing"].append("inconsistent observation clocks")
    counts, errors = fault_summary(block["jobs"], upstream, faults)
    row["missing"].extend(errors)
    row["missing"].extend(check_runtime(arm, gw, window["sequence"], row["stats"], denials=denials))
    row["missing"].extend(capture_pools(gw, window["sequence"], row["stats"], pools))
    row["stats"]["faults"] = counts
    recovered = {e["ref"] for e in upstream if e["status"] == 429}
    counts["delivered_after_reject"] = sum(c["ref"] in recovered and c["valid"] and c["in_window"]
                                            for c in clients)
    if any(c["valid"] and not c["last_byte_ns"] <= c["verified_ns"] <= c["elapsed_ns"] for c in clients):
        row["missing"].append("invalid verification clock")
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
    warm = []
    if block["warm"]:
        warm = lines(folder / "warm.jsonl")
        row["stats"]["warm_arrival"] = arrival_breakdown(warm, max_lag_ms)
        row["stats"]["warm_bad_writes"] = sum(not c["started"] or c["written"] != 1 for c in warm)
        row["stats"]["warm_successes"] = sum(c["valid"] for c in warm)
        row["stats"]["warm_lag_max_ms"] = max((c["lag_ns"] / 1e6 for c in warm), default=None)
        # Reconcile warm-up using precisely the same observers. Exclude
        # its latency, resource and throughput data from timed measurements.
        pre = dict(block, jobs=block["warm"], warm=[], inject_ns=block["warm_ns"],
                   phase="warm", warm_ns=0, grace_ns=0)
        result = collect(arm, pre, window["sequence"], round_no, warm, gw, upstream, max_lag_ms)
        warm_faults, problems = fault_summary(pre["jobs"], upstream, faults)
        failures = result["stats"]["observed_guard_lower_bounds"]
        row["stats"]["warm_faults"] = warm_faults
        row["stats"]["warm_guard_lower_bounds"] = failures
        row["missing"].extend("warm-up: " + item for item in result["missing"] + problems)
        if any(failures.values()):
            row["missing"].append("warm-up safety violation")
    if completions:
        capture_completions(row["stats"], row["missing"], block, window, clients, warm)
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
