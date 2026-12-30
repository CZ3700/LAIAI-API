"""Two process delivery and final accounting for a shared local PostgreSQL instance."""

from math import ceil

from pressure_burst import QUOTAS, require


PHASES = (16, 128, 16, 16)
TOTAL = sum(PHASES)
COUNTS = ("trial", "steady_us", "recover_us", "hold_ms", "observed_ms", "blocked", "sends", "distinct",
          "holds", "active", "captured", "journal", "logs", "attempts", "cursors")
PEER = ("limit", "used", "busy", "drops", "attempt_drops", "failures", "unclear")


def count(x):
    return type(x) is int and x >= 0


def check_pair(r, mode):
    require(set(r) == {*COUNTS, *QUOTAS, "mode", "reserve", "workers", "latency_us", "matched", "state", "paid"},
            "unexpected pair fields")
    require(all(count(r[k]) for k in COUNTS), "pair count")
    require(all(type(r[k]) is bool for k in (*QUOTAS, "paid", "reserve")), "pair flags")
    require(r["mode"] == mode and r["hold_ms"] == 2200 and r["observed_ms"] >= 2200 and
            r["state"] == "53300" and 0 < r["blocked"] < 16, "missing overload")
    require(r["distinct"] == r["sends"] == TOTAL, "missing or repeated delivery")
    times = r["latency_us"]
    require(isinstance(times, list) and len(times) == PHASES[1] and r["recover_us"] > 0
            and all(count(v) and 0 < v <= r["steady_us"] for v in times), "invalid request timings")
    require(isinstance(r["matched"], list) and len(r["matched"]) == len(PHASES) and
            all(count(n) and n <= limit for n, limit in zip(r["matched"], PHASES)), "invalid phase counts")
    require(isinstance(r["workers"], list) and len(r["workers"]) == 2, "two workers required")
    for w in r["workers"]:
        require(set(w) == {*PEER, "ready", "delivered", "drain_failed"} and
                all(count(w[k]) for k in PEER) and type(w["drain_failed"]) is bool, "worker fields")
        require(w["limit"] == 4 and w["ready"] is r["reserve"] and
                w["delivered"] == [n // 2 for n in PHASES] and all(map(count, w["delivered"])), "worker status")
        require(w["used"] > 0 if r["reserve"] else w["used"] == w["busy"] == 0, "worker reserve")


def complete(r):
    return (r["holds"] == r["captured"] == r["journal"] == r["logs"] == r["attempts"] == TOTAL
            and r["active"] == 0 and tuple(r["matched"]) == PHASES
            and r["paid"] and all(r[k] for k in QUOTAS)
            and r["cursors"] == (2 if r["mode"] == "coalesced" else 0)
            and all(w["drops"] == w["attempt_drops"] == w["unclear"] == 0 and not w["drain_failed"]
                    for w in r["workers"]))


def group(rows):
    ordered = sorted(rows, key=lambda r: r["trial"])
    workers = [w for r in ordered for w in r["workers"]]
    return dict(
        complete=sum(map(complete, ordered)), delivered=sum(r["sends"] for r in ordered),
        active=sum(r["active"] for r in ordered),
        matched=[sum(v) for v in zip(*(r["matched"] for r in ordered))],
        steady_rps=[round(PHASES[1] * 1_000_000 / r["steady_us"], 2) for r in ordered],
        steady_p95_us=[sorted(r["latency_us"])[ceil(PHASES[1] * .95) - 1] for r in ordered],
        recover_us=[r["recover_us"] for r in ordered],
        worker_totals={k: sum(w[k] for w in workers) for k in PEER if k != "limit"},
    )


def summarize_pair(rows, mode, n):
    require(n == 3 and mode in ("single", "coalesced", "limited"), "unknown pair study")
    expected = {(trial, enabled) for trial in range(1, 4) for enabled in (True, False)}
    for row in rows:
        check_pair(row, mode)
        key = row["trial"], row["reserve"]
        require(key in expected, "duplicate or unknown pair")
        expected.remove(key)
    require(not expected, "missing pair")
    regular = group([r for r in rows if not r["reserve"]])
    reserved = group([r for r in rows if r["reserve"]])
    return dict(mode=mode, ordinary=regular, reserved=reserved, samples=n, complete=reserved["complete"])
