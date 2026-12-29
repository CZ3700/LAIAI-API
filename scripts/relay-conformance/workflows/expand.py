"""Add declarative text observations to a verified cross-gateway report."""
import argparse
import hashlib
import json
import re
from pathlib import Path

import join
from join import require


def union(report):
    observed, outside = report["observed"], report["outside"]
    labels = observed + outside
    require(len(set(labels)) == len(labels) == report["labels_including_reserved"]
            and {0, 61} <= set(outside), "inventory changed or already covered")
    return sorted([*observed, 61]), sorted(set(outside) - {61})


def choices(revision, plan, rows):
    join.bind(plan, revision, "new_api")
    names = [case["name"] for case in plan["cases"]]
    modes = ("sequence", "isolated")
    require([(row["mode"], row["case"]) for row in rows] == [(m, n) for m in modes for n in names],
            "incomplete text comparison")
    extra, pairs = [], {}
    for mode in modes:
        family = "choice." + mode
        part = [row for row in rows if row["mode"] == mode]
        counts = []
        for arm in ("candidate", "new_api"):
            require(any(row[arm + "_sends"] == "1" for row in part), "no dispatch in arm")
            passed = sum(row[arm] == "pass" for row in part)
            counts.append(f"{passed}/{len(part)}")
        extra.append(join.row(61, family, *counts))
        pairs[family] = [(r["case"], r["candidate"], r["new_api"],
                          r["candidate"] == "pass", r["new_api"] == "pass") for r in part]
    return extra, pairs


def render(base, plugin, rev):
    report = join.read(base / "report.json")
    join.bind(report, rev)
    observed, outside = union(report)
    extra, pairs = choices(rev, join.read(plugin / "plan.json"), join.table(plugin / "matrix.tsv"))
    totals, detail = join.pairs_table(pairs)
    labels = (base / "operations.tsv").read_text().splitlines()
    old = [line for line in labels if line.startswith("61\t")]
    require(len(old) == 1 and old[0].startswith("61\tTask Plugin\t未列为双端观测\t"), "unknown plugin row")
    pos = labels.index(old[0])
    labels[pos:pos+1] = ["\t".join([str(n), "Task Plugin", op, a, b]) for n, op, a, b in extra]
    existing = (base / "pairs.tsv").read_text()
    header, addition = detail.split("\n", 1)
    require(existing.startswith(header + "\n") and existing.endswith("\n"), "mismatched pair columns")
    stats = {"candidate": rev, "reference": join.REFERENCE, "observed": observed, "outside": outside,
             "labels_including_reserved": report["labels_including_reserved"],
             "operations": report["pairs"] + len(extra), "paired_by_family": report["paired_by_family"].copy(),
             "media_workflow_only": report["media_workflow_only"],
             "script_sha256": hashlib.sha256(Path(__file__).read_bytes()).hexdigest()}
    require(not totals.keys() & stats["paired_by_family"].keys(), "duplicate family")
    stats["paired_by_family"].update(totals)
    return stats, {"operations.tsv": "\n".join(labels) + "\n", "pairs.tsv": existing + addition}


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--evidence", type=Path, required=True)
    parser.add_argument("--tag", required=True)
    parser.add_argument("--candidate", required=True)
    parser.add_argument("--verify", action="store_true")
    args = parser.parse_args()
    require(re.fullmatch(r"[A-Za-z0-9_-]+", args.tag), "simple directory tag required")
    base, native, plugin, out = (args.evidence / (s + "-" + args.tag)
                                 for s in ("workflows", "suno", "choice", "observations"))

    def sources():
        return {"workflows": join.material(base), "choice": join.material(plugin)}

    before = sources()
    join.verify("workflows/join.py", "--tag", args.tag, "--evidence", args.evidence, "--native", native,
                "--candidate", args.candidate, "--out", base, "--verify")
    join.verify("choice/choice.py", plugin)
    stats, outputs = render(base, plugin, args.candidate)
    require(before == sources(), "inputs changed")
    stats["files"] = before
    outputs["report.json"] = json.dumps(stats, sort_keys=True, indent=2) + "\n"
    if not args.verify:
        out.mkdir(mode=0o700)
        for name, body in outputs.items():
            with (out / name).open("xb") as f:
                f.write(body.encode())
    require({p.name for p in out.iterdir()} == outputs.keys(), "unexpected outputs")
    for name, body in outputs.items():
        require((out / name).read_bytes() == body.encode(), "report differs")
    print(len(stats["observed"]), "labels observed", stats["operations"], "operations", stats["outside"], "outside")


if __name__ == "__main__":
    main()
