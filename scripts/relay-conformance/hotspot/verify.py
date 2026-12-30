"""Recompute a G4 hotspot verdict from immutable per-request observations."""

import argparse
import hashlib
import json
import re
import sys
from collections import Counter, defaultdict
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))
import client


def payload_digest(number):
    return hashlib.sha256("".join(f"{number}/{i}:" + "x" * 8192 for i in range(16)).encode()).hexdigest()


def p95(values):
    return sorted(values)[(95 * len(values) - 1) // 100]


def latency(rows, windows):
    samples = defaultdict(lambda: defaultdict(list))
    rejected = {row["phase"] for row in rows if row["status"] == 429}
    for row in rows:
        if row["status"] == 200:
            samples[row["org"]][row["phase"]].append(row["end_us"] - row["due_us"])
    observed = {org: {p: p95(v) for p, v in phases.items()} for org, phases in samples.items()}
    violations = []
    for org in "BC":
        peer = observed[org]
        if 10 * peer["steady"] > 11 * peer["control"]:
            violations.append(f"{org}/steady")
        if 10 * peer["burst"] > 11 * min(peer["steady"], peer["control"]):
            violations.append(f"{org}/burst")
    recovered = None
    for phase, end in windows:
        if phase not in rejected and all(10 * observed[o][phase] <= 11 * observed[o]["steady"] for o in "ABC"):
            if recovered is None:
                recovered = end
        else:
            recovered = None
    growth = {org: {phase: round(100 * (observed[org][phase] / observed[org]["control"] - 1), 2)
                    for phase in ("steady", "burst")} for org in "BC"}
    return {"p95_us": observed, "growth_pct": growth, "violations": violations, "recovered_s": recovered}


def require(condition, message):
    if not condition:
        raise ValueError(message)


def delivery(row, attempt, org, channel):
    tag = f"delivery {row['id']}"
    require(row["frames"] == 16 and row["digest"] == payload_digest(row["id"]), tag)
    require(attempt["org_id"] == org and attempt["channel_id"] == channel, tag)
    require(attempt["attempt"] == 1 and attempt["status_code"] == 200 and
            attempt["terminal"] == "completed" and attempt["delivery"] == "delivered" and
            attempt["error_family"] == "", tag)
    require(200_000 <= attempt["first_content_us"] <= attempt["last_write_us"] <=
            attempt["released_us"], tag)
    require(row["start_us"] + 200_000 <= row["header_us"] <= row["first_us"] <= row["end_us"], tag)
    if row["slow"]:
        require(row["end_us"] - row["first_us"] >= 500_000, "missing slow read")


def rejection(row):
    require(row["status"] == 429 and row["org"] == "A" and
            row["phase"] in ("burst", "recovery1"), "unexpected rejection")
    require(0 < row["retry_s"] <= 60 and row["end_us"] - row["due_us"] <= 250_000, "unbounded rejection")


def unbilled(log):
    require(log["status_code"] == 429 and log["attempts"] == 0 and
            log["status"] == "no_channel" and type(log["channel_id"]) is int and log["channel_id"] == 0 and
            log["upstream_error_code"] == "", "unexpected supplier error")
    require(log["zero_cost"] and log["released"] and log["no_debit"], "charged rejection")


def drained(health):
    require(health["probes"] == [{"/readyz": 200, "/healthz": 200}] * 2, "probe failure")
    require(health["holds"] == health["leases"] == 0, "outstanding reservations or leases")
    require(health["hot_peak"] == 7 and 7 <= health["peak"] <= 20, "shared capacity")
    circuit = health["circuit"]
    require(circuit["source"] == "redis" and circuit["consecutive_failures"] == 0 and
            circuit["remaining_seconds"] == 0 and not any(circuit[k] for k in
            ("is_melted", "is_demoted", "probing")), "circuit unhealthy")


def metrics(data, count, rejects):
    require(data["ingress"] == dict(requests=count, server_errors=0, client_errors=rejects),
            "ingress mismatch")
    require(data["rejected"] == dict(capacity_or_rate=rejects, unavailable=0, other=0),
            "rejection mismatch")
    require(all(data[k] == 0 for k in ("active", "dispatches_in_flight", "queued",
                                       "log_drops", "attempt_drops")), "still active or dropped")
    series, = data["series"]
    require(series["count"] == count - rejects and series["error_family"] == "none" and
            all(series[k] == 0 for k in ("retries", "unknown_effect", "rate_limited", "no_content",
                                         "truncated", "plugin_timeout")), "attempt metrics")


def by_id(records):
    result = {r["request_id"]: r for r in records}
    require(len(result) == len(records), "duplicate request id")
    return result


def assess(data):
    manifest = data["manifest"]
    mode, orgs = manifest["mode"], manifest["orgs"]
    require(set(orgs) == set("ABC") and len(set(orgs.values())) == 3 and min(orgs.values()) > 0,
            "expected three independent organizations")
    require(re.fullmatch("[a-f0-9]{40}", manifest["commit"]) and manifest["procs"] > 0 and
            manifest["go"] and manifest["platform"], "missing build manifest")
    policy = manifest["policy"]
    require(policy["shared"] and policy["org"] == 7 and policy["queue_ms"] == 100 and
            policy["total"] == policy["long"] == policy["target"] == 20, "policy")
    health = data["health"]
    drained(health)
    plan = client.schedule(mode)
    rows = data["client"]
    require(plan == data["schedule"] and len(rows) == len(plan), "incomplete load plan")
    logs, attempts = by_id(data["logs"]), by_id(data["attempts"])
    delivered, rejections, slow = [], Counter(), Counter()
    labels = {"no_channel": 0, "upstream_error": 0}
    channel = health["channel"]
    require(type(channel) is int and channel > 0, "expected one configured supplier")
    for expected, row in zip(plan, rows):
        tag = f"sample {expected['id']}"
        require(all(row[k] == v for k, v in expected.items()) and "failure" not in row, tag)
        require(0 <= row["start_us"] - row["due_us"] <= 25_000 and
                row["start_us"] < row["header_us"] <= row["end_us"], "driver lag or clock " + tag)
        key = row["request_id"]
        require(re.fullmatch(r"log_[a-z0-9]{26}", key) and key in logs, tag)
        log = logs.pop(key)
        org = orgs[row["org"]]
        require(log["org_id"] == org and log["status_code"] == row["status"], "log mismatch " + tag)
        if row["status"] == 200:
            require(type(log["channel_id"]) is int and log["channel_id"] == channel, "wrong supplier " + tag)
            require(log["attempts"] == 1 and log["status"] == "success" and key in attempts, tag)
            delivery(row, attempts.pop(key), org, channel)
            delivered.append(row["id"])
            if row["slow"]:
                slow[row["phase"]] += 1
        else:
            rejection(row)
            unbilled(log)
            require(key not in attempts, tag)
            labels[log["status"]] += 1
            rejections[row["phase"]] += 1
    require(not logs and not attempts and Counter(data["upstream"]) == Counter(delivered),
            "unmatched log, attempt or upstream request")
    require(slow["steady"] and slow["burst"], "no admitted slow readers")
    burst_hot = sum(row["org"] == "A" and row["phase"] == "burst" for row in rows)
    require(0 < rejections["burst"] <= burst_hot // 2, "burst too weak or majority rejected")
    metrics(health["metrics"], len(rows), sum(rejections.values()))

    burst_end = next(r["due_us"] for r in rows if r["phase"] == "recovery1")
    windows = []
    for phase, _ in client.phases(mode):
        if phase.startswith("recovery"):
            last = max(r["end_us"] for r in rows if r["phase"] == phase)
            windows.append((phase, (last - burst_end + 999_999) // 1_000_000))
    timing = latency(rows, windows)
    passed = (not timing["violations"] and timing["recovered_s"] is not None and
              timing["recovered_s"] <= 60 and windows[-1][1] <= 60)
    verdict = "smoke_only"
    if mode == "full":
        verdict = "pass" if passed else "fail"
    return {**timing, "mode": mode, "scheduled": len(rows), "delivered": len(delivered),
            "rejections": dict(rejections), "rejection_labels": labels,
            "admitted_slow": dict(slow), "peak": health["peak"],
            "hot_peak": health["hot_peak"], "leases": health["leases"],
            "verdict": verdict}


def recompute(root):
    data, hashes = {}, {}
    for name in ("manifest", "schedule", "client", "logs", "attempts", "upstream", "health"):
        path = root / (name + (".jsonl" if name == "client" else ".json"))
        raw = path.read_bytes()
        hashes[path.name] = hashlib.sha256(raw).hexdigest()
        data[name] = [json.loads(line) for line in raw.splitlines()] if name == "client" else json.loads(raw)
    return {**assess(data), "sha256": hashes}


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("directory", type=Path)
    parser.add_argument("--record", action="store_true")
    args = parser.parse_args()
    report = recompute(args.directory)
    path = args.directory / "result.json"
    if args.record:
        with path.open("x") as f:
            json.dump(report, f, sort_keys=True, indent=2)
    else:
        require(report == json.loads(path.read_bytes()), "evidence or verdict changed")
    print(json.dumps({k: v for k, v in report.items() if k != "sha256"}, sort_keys=True))
    return int(report["verdict"] == "fail")


if __name__ == "__main__":
    try:
        sys.exit(main())
    except (OSError, TypeError, ValueError, KeyError) as error:
        sys.exit(f"incomplete or invalid evidence: {error}")
