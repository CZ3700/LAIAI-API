"""Reconcile entire synchronized bursts, including independent quota periods."""

import itertools


def require(value, message):
    if not value:
        raise RuntimeError(message)


WIDTHS = (4, 8, 16)
WINDOWS = (0, 2200)
QUOTAS = ("total", "day", "week", "month")
COUNTS = ("observed_ms", "blocked", "used", "busy", "sends", "delivered", "distinct", "holds", "active",
          "captured", "journal", "logs", "attempts", "dropped", "attempt_drops", "matched", "elapsed_us")
NUMBERS = ("width", "trial", "hold_ms", "open_limit", *COUNTS)
FLAGS = ("reserve", "paid", *QUOTAS)


def check(row):
    require(set(row) == {"mode", "state", *FLAGS, *NUMBERS}, "burst fields")
    require(all(type(row[k]) is bool for k in FLAGS), "invalid switch or outcome")
    require(all(type(row[k]) is int and row[k] >= 0 for k in NUMBERS), "invalid counts")
    require(row["open_limit"] == 4 and row["elapsed_us"] > 0, "unexpected execution")
    require(row["width"] == row["sends"] == row["delivered"] == row["distinct"] == row["holds"],
            "missing or duplicated request")
    require(row["matched"] <= row["width"], "impossible match")
    if row["hold_ms"]:
        require(row["state"] == "53300" and 0 < row["blocked"] < 16, "absent pressure")
        require(row["observed_ms"] >= row["hold_ms"], "pressure released early")
    else:
        require(row["state"] == "" and row["blocked"] == row["observed_ms"] == 0, "unexpected pressure")
    if row["reserve"] and row["hold_ms"]:
        require(row["used"] > 0, "reserved connection not observed")
    else:
        require(row["used"] == row["busy"] == 0, "unexpected reserved connection use")


def complete(row):
    return (row["paid"] and all(row[k] for k in QUOTAS)
            and row["matched"] == row["captured"] == row["journal"] == row["logs"] == row["attempts"] == row["width"]
            and row["active"] == row["dropped"] == row["attempt_drops"] == 0)


def group(rows):
    totals = {k: sum(r[k] for r in rows) for k in COUNTS if k not in ("observed_ms", "blocked", "elapsed_us")}
    gaps = {k: sum(not r[k] for r in rows) for k in ("paid", *QUOTAS)}
    return dict(**totals, mismatches=gaps, samples=len(rows), complete=sum(map(complete, rows)),
                wall_us=sorted(r["elapsed_us"] for r in rows))


def summarize_burst(rows, mode, n):
    require(mode in ("single", "limited", "coalesced") and n == 3, "unregistered study")
    arms = {"ordinary": False, "reserved": True}
    expected = set(itertools.product(WIDTHS, WINDOWS, arms.values(), range(1, n + 1)))
    for row in rows:
        check(row)
        cell = row["width"], row["hold_ms"], row["reserve"], row["trial"]
        require(cell in expected and row["mode"] == mode, "duplicate or unknown burst")
        expected.remove(cell)
    require(not expected, "missing burst")
    result = {name: group([r for r in rows if r["reserve"] == value]) for name, value in arms.items()}
    cells = {}
    for width, ms in itertools.product(WIDTHS, WINDOWS):
        cells[f"{width}/{ms}"] = {
            name: group([r for r in rows if r["width"] == width and r["hold_ms"] == ms and r["reserve"] == value])
            for name, value in arms.items()
        }
    return dict(mode=mode, **result, cells=cells, samples=result["reserved"]["samples"],
                complete=result["reserved"]["complete"])
