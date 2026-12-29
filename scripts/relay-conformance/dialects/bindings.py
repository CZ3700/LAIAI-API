"""Verify the three opt-in channels against a separate sealed migration report."""

import argparse
import json
from pathlib import Path
import re
import sys

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE))
sys.path.insert(0, str(HERE.parent / "workflows"))
import join
from explicit import EXPECTED, base

BINDINGS = {
    11: ("PaLM", "palm", "openai_chat_to_palm_message"),
    15: ("Baidu", "baidu", "openai_chat_to_wenxin_rpc"),
    16: ("Zhipu", "zhipu", "openai_chat_to_zhipu_v3"),
}
PROFILES = {"candidate": "候选默认", "explicit": "候选显式", "laiai_base": "原版", "new_api": "参考"}


def contract(summary, rows):
    missing = summary["unpaired"]
    join.require(set(BINDINGS) == set(base.DRIVERS) and set(BINDINGS) <= set(missing),
                 "changed legacy scope")
    for code, (label, adapter, _) in BINDINGS.items():
        matches = [r for r in rows if r["编号"] == str(code)]
        join.require(len(matches) == 1 and missing.count(code) == 1, "missing or duplicate legacy label")
        row = matches[0]
        join.require((row["参考标签"], row["参考通用驱动"]) == (label, adapter), "wrong wire version")
        join.require(row["操作和配置"] == "未列为双端观测" and
                     all(row[k] == "—" for k in ("本轮实测绑定", "候选", "参考")), "prior paired operation")
    return sorted(set(missing) - set(BINDINGS))


def tally(profiles):
    join.require(profiles.keys() == PROFILES.keys(), "missing or extra profile")
    join.require(set(EXPECTED) == set(base.CASES) and len(base.CASES) == 7 and
                 sum(want == "往返通过" for want in EXPECTED.values()) == 3, "changed trial design")
    result = {}
    for profile, rows in profiles.items():
        base.validate(rows)
        counts = {n: [0, 0] for n in BINDINGS}
        for row in rows:
            want = EXPECTED[row["scenario"]]
            if base.verdict(row) == want:
                counts[row["driver"]][0 if want == "往返通过" else 1] += 1
        result[profile] = counts
    return result


def render(counts):
    headers = ["编号", "参考标签", "专用渠道", "显式转换器"]
    for title in PROFILES.values():
        headers.extend([title + "正例", title + "拒绝及异常"])
    lines = ["\t".join(headers)]
    for code, (label, _, converter) in BINDINGS.items():
        values = [str(code), label, "advanced_custom", converter]
        for arm in PROFILES:
            ok, controls = counts[arm][code]
            values.extend([f"{ok}/3", f"{controls}/4"])
        lines.append("\t".join(values))
    return "\n".join(lines) + "\n"


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    for arg in (*base.ARMS, "evidence"):
        parser.add_argument("--" + arg.replace("_", "-"), type=Path, required=True)
    parser.add_argument("--tag", required=True)
    parser.add_argument("--verify", action="store_true")
    args = parser.parse_args()
    join.require(re.fullmatch(r"[A-Za-z0-9_-]+", args.tag), "invalid tag")
    sources = {k: getattr(args, k).resolve() for k in base.ARMS}
    revisions = base.revision_map(sources)
    root = args.evidence.resolve()
    migration, dial, out = (root / (name + "-" + args.tag)
                            for name in ("migration", "dialects", "migration-legacy"))

    def material():
        return {p.name: join.material(p) for p in (migration, dial)}

    before = material()
    join.verify("workflows/migration.py", "--evidence", root, "--tag", args.tag,
                "--candidate", revisions["candidate"], "--verify")
    options = [v for name, path in sources.items() for v in ("--" + name.replace("_", "-"), path)]
    join.verify("dialects/explicit.py", *options, "--out", dial, "--verify")
    prior = join.read(migration / "report.json")
    join.bind(prior, revisions["candidate"])
    outside = contract(prior, join.table(migration / "bindings.tsv"))
    defaults, configured = (join.read(dial / name) for name in ("results.json", "explicit.json"))
    join.require(revisions == defaults["commits"] == configured["commits"], "mixed snapshots")
    counts = tally({name: arm["rows"] for name, arm in
                    {**defaults["arms"], "explicit": configured["arm"]}.items()})
    join.require(before == material() and revisions == base.revision_map(sources), "inputs changed")
    report = {"commits": revisions, "files": before, "labels": prior["labels"],
              "unpaired": outside, "prior_unpaired": prior["unpaired"], "counts": counts,
              "paired_labels": prior["labels"] - len(outside),
              "scope": "separate synthetic dialect trials; paired is not supported or enabled"}
    files = {"bindings.tsv": render(counts),
             "report.json": json.dumps(report, ensure_ascii=False, indent=2, sort_keys=True) + "\n"}
    if not args.verify:
        out.mkdir(mode=0o700)
        for name, text in files.items():
            with (out / name).open("xb") as f:
                f.write(text.encode())
    join.require({p.name for p in out.iterdir()} == files.keys(), "unexpected report entries")
    for name, text in files.items():
        join.require((out / name).read_bytes() == text.encode(), "dialect report differs")
    print(report["paired_labels"], "paired labels across independent trials, unpaired", outside)


if __name__ == "__main__":
    main()
