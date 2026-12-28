"""Inspect sealed R14 calibration windows without changing any admission decision."""

from collections import Counter
import argparse
import json
from pathlib import Path
import sys

REPLAY = Path(__file__).resolve().parent.parent / "replay"
sys.path.insert(0, str(REPLAY))
from build import digest, require, write_json
from evidence import lines


def unique(events, kind):
    found = [r for r in events if r["kind"] == kind]
    require(len(found) == 1, "missing or duplicated " + kind)
    return found[0]


def summarize_block(nodes, clients, origin):
    # All nodes read the same database. Drops belong to each local process,
    # but usage is a single shared snapshot. Both persist across five windows.
    summaries = [unique(node, "summary") for node in nodes]
    snapshots = [s["settlement"] for s in summaries]
    require(snapshots and all(s == snapshots[0] for s in snapshots), "independent snapshots disagree")
    snap = snapshots[0]
    require(snap["accounts"] == snap["keys"] == 1, "unexpected scope")
    require(all(type(v) is int and v >= 0 for v in snap.values()), "invalid settlement")
    events = [e for n in nodes for e in n]
    arrivals = [e for e in events if e["kind"] == "ingress"]
    dispatched = {e["ref"] for e in events if e["kind"] == "transport"}
    upstream = {e["ref"] for e in origin}
    invoked = {e["request_id"] for e in events if e["kind"] == "invocation"}
    attempted = {e["request_id"] for e in events if e["kind"] == "attempt"}
    errors = {c["ref"] for c in clients if c["status"] >= 400}
    failed = {e["ref"] for e in arrivals if e["status"] >= 400}
    return dict(
        settlement=snap,
        drops=sum(s["drops"] for s in summaries),
        attempt_drops=sum(unique(n, "attempt_summary")["drops"] for n in nodes),
        key_delta=snap["key_spent"] - snap["balance_spent"],
        ingress=len(arrivals), upstream=len(origin),
        ingress_without_log=sum(x["request_id"] not in invoked for x in arrivals),
        sent_without_attempt=sum(
            x["request_id"] not in attempted and x["ref"] in upstream for x in arrivals
        ),
        http_errors=len(errors), ingress_errors=len(failed),
        http_errors_without_send=len((errors & failed) - dispatched - upstream),
        upstream_without_ingress=len(upstream - {x["ref"] for x in arrivals}),
    )


def total(groups):
    totals = Counter()
    for name, rows in groups.items():
        require(rows, "empty group")
        for k in ("drops", "attempt_drops"):
            counts = [r[k] for r in rows]
            require(counts == sorted(counts) and min(counts) >= 0, "counter reset in " + name)
        for k in ("drops", "attempt_drops", "key_delta"):
            totals[k] += rows[-1][k]
        for k in ("active", "held", "captured", "entries", "balance_spent", "key_spent", "journal_spent"):
            totals[k] += rows[-1]["settlement"][k]
        for row in rows:
            for k in ("ingress", "upstream", "ingress_without_log", "sent_without_attempt",
                      "http_errors", "ingress_errors", "http_errors_without_send", "upstream_without_ingress"):
                totals[k] += row[k]
    return dict(totals)


def capture(folder):
    manifest = folder / "ladder.sha256"
    registered = {}
    for line in manifest.read_text().splitlines():
        sha, path = line.split("  ", 1)
        require(path not in registered, "duplicate manifest entry")
        registered[path] = sha
    paths = sorted((folder / "ladder").rglob("*"))
    require({str(p.relative_to(folder)) for p in paths if p.is_file()} == set(registered), "manifest inventory")
    for p in paths:
        if p.is_file():
            require(digest(p) == registered[str(p.relative_to(folder))], "snapshot changed")
    groups = {}
    unused = []
    revision = None
    for root in sorted((folder / "ladder").glob("level*/")):
        if not root.is_dir():
            continue
        reg = json.loads((root / "registration.json").read_bytes())
        revision = revision or reg["revisions"]
        require(revision == reg["revisions"], "mixed revisions")
        if root.name.endswith("-timing-repeat") and not (root / "blocks").exists():
            require(not (root / "progress.json").exists(), "incomplete timing repeat")
            unused.append(root.name)
            continue
        blocks = sorted((root / "blocks").glob("*/candidate"))
        require(len(blocks) == len(reg["plans"]) == 5, "missing window")
        rows = []
        for i, (p, plan) in enumerate(zip(blocks, reg["plans"])):
            require(p.parent.name == f"{i:04}", "nonconsecutive blocks")
            nodes = [lines(p / f"node{n + 1}.jsonl") for n in range(reg["settings"]["nodes"])]
            clients = lines(p / "client.jsonl") + lines(p / "warm.jsonl")
            require(len(clients) == plan["count"] + plan["warm_n"], "client receipt count")
            rows.append(dict(scene=plan["scene"], **summarize_block(nodes, clients, lines(p / "upstream.jsonl"))))
        groups[root.name] = rows
    require(len(groups) + len(unused) == 32, "incomplete calibration")
    return dict(revisions=revision, manifest=digest(manifest), groups=groups, unused=unused, totals=total(groups))


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--folder", required=True, type=Path)
    parser.add_argument("--verify", action="store_true")
    args = parser.parse_args()
    result = capture(args.folder)
    out = args.folder / "settlement.json"
    if args.verify:
        require(json.loads(out.read_bytes()) == result, "diagnostic drift")
    else:
        require(not out.exists(), "diagnostic exists")
        write_json(out, result)
    print(json.dumps(result["totals"], sort_keys=True))


if __name__ == "__main__":
    main()
