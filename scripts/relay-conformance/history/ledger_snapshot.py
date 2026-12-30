"""Compare two aggregate exports from ledger_snapshot.sql without a DB connection."""

import argparse
import json
from pathlib import Path

ANOMALIES = {
    "missing_accounts", "posted_drift", "held_drift", "invalid_holds",
    "capture_mismatch", "orphan_captures", "task_binding", "task_state",
    "unbound_active_tasks",
}
ROWS = {"account_rows", "journal_rows", "hold_rows", "task_rows"}
FIELDS = ANOMALIES | ROWS | {"version", "active_holds", "pending_tasks"}
LIMIT = 4096


def load(path):
    def unique(pairs):
        obj = dict(pairs)
        if len(obj) != len(pairs):
            raise ValueError("duplicate field")
        return obj

    if not path.is_file():
        raise ValueError("regular file required")
    with path.open("rb") as source:
        raw = source.read(LIMIT + 1)
    if len(raw) > LIMIT:
        raise ValueError("oversized report")
    row = json.loads(raw.decode("utf-8"), object_pairs_hook=unique)
    if (type(row) is not dict or set(row) != FIELDS or row["version"] != 1
            or any(type(v) is not int or not 0 <= v < 2**63 for v in row.values())):
        raise ValueError("invalid count schema")
    bounds = {
        "account_rows": ("posted_drift", "held_drift"),
        "journal_rows": ("orphan_captures",),
        "hold_rows": ("invalid_holds", "capture_mismatch", "active_holds"),
        "task_rows": ("pending_tasks",),
        "active_holds": ("unbound_active_tasks",),
    }
    if (any(row[k] > row[bound] for bound, keys in bounds.items() for k in keys)
            or row["task_binding"] + row["task_state"] > row["task_rows"]
            or row["missing_accounts"] > row["journal_rows"] + row["hold_rows"]):
        raise ValueError("inconsistent counts")
    return row


def compare(before, after):
    if before.samefile(after):
        raise ValueError("two independent exports required")
    a, b = load(before), load(after)
    changed = sorted(k for k in FIELDS if a[k] != b[k])
    before_issues = sorted(k for k in ANOMALIES if a[k])
    after_issues = sorted(k for k in ANOMALIES if b[k])
    if changed or before_issues or after_issues or not any(a[k] for k in ROWS):
        status = "review"
    elif a["active_holds"] or a["pending_tasks"]:
        status = "in_flight"
    else:
        status = "consistent"
    return dict(status=status, changed=changed, before_issues=before_issues,
                after_issues=after_issues, before=a, after=b)


def result(before, after):
    try:
        report = compare(before, after)
    except (OSError, ValueError, RecursionError):
        return {"status": "invalid"}, 2
    return report, 0 if report["status"] == "consistent" else 1


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--before", required=True, type=Path)
    parser.add_argument("--after", required=True, type=Path)
    args = parser.parse_args()
    report, exit_code = result(args.before, args.after)
    print(json.dumps(report, sort_keys=True))
    raise SystemExit(exit_code)
