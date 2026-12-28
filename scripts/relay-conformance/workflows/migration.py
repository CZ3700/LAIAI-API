"""Derive operator migration notes from verified calls, never by fuzzy provider name."""
import argparse
import collections
import json
import re
from pathlib import Path

import join
from join import require

PINNED = "0c13160d9f85db0e6d3c6b69221a3990a22819948004eeaa57eb74e61bb81b13"
OUTSIDE = "未列为双端观测"
UNTESTED = {
    0: "保留编号",
    11: "未提供旧版 PaLM 映射",
    15: "旧版百度未测，编号 46 的千帆 v2 不能替代",
    16: "旧版智谱未测，编号 26 的智谱 v4 不能替代",
    21: "参考端未装载通用适配器或数字任务插件",
    57: "订阅渠道未测，Codex 客户端单列",
}
# These are the explicit local channels chosen in plugin-hosts/run.py.
VIDEO = {"alibaba": "dashscope", "hailuo": "hailuo", "xai": "xai_video",
         "kling": "kling", "jimeng": "jimeng_gateway", "vidu": "vidu",
         "doubao": "volcengine", "sora": "sora"}


def binding(code, operation):
    require((operation == OUTSIDE) == (code in UNTESTED), "unreviewed label change")
    if code in UNTESTED:
        return ""
    if code == 61:
        require(re.fullmatch(r"(choice|stream)\.(sequence|isolated)", operation), "unknown text mode")
        return "签名声明式文本映射"
    if code in (26, 46):
        require(operation == {26: "chat/zhipu", 46: "chat/baidu"}[code], "changed wire version")
    if code in (2, 5):
        require(operation in ("mj/imagine/default", "mj/imagine/configured"), "unreviewed MJ operation")
        return "midjourney"
    if code == 36:
        require(operation in ("suno/LYRICS", "suno/MUSIC"), "unreviewed Suno action")
        return "suno"
    family, _, provider = operation.partition("/")
    if family == "video":
        plugin, _, model = provider.partition("/")
        require(join.VIDEO.get(code) == plugin and model, "video plugin mismatch")
        return VIDEO[plugin]
    require(family in ("chat", "ollama", "apps", "scoped", "cloud", "spark", "embeddings", "rerank", "image")
            and re.fullmatch(r"[a-z0-9_]+", provider), "unreviewed operation")
    return provider


def verdict(result):
    if result == "pending":
        return "待核对"
    if "/" in result:
        require(re.fullmatch(r"[0-9]+/[1-9][0-9]*", result), "invalid result fraction")
        done, total = map(int, result.split("/"))
        require(done <= total, "result exceeds sample size")
        return "本组满足" if done == total else "有差异"
    parts = result.split()
    require(parts and all(re.fullmatch(r"(pass|met|diff|pending|unconfirmed)=[1-9]\d*", p) for p in parts),
            "unknown result")
    labels = {p.partition("=")[0] for p in parts}
    require(len(labels) == len(parts), "duplicate result")
    pending = "pending" in labels or "unconfirmed" in labels
    if "diff" in labels:
        return "有差异及待核对" if pending else "有差异"
    return "待核对" if pending else "本组满足"


def check(inventory, ops):
    drivers = {int(row["类型"]): row for row in inventory}
    require(len(drivers) == len(inventory), "duplicate registry label")
    require({int(op["编号"]) for op in ops} == drivers.keys(), "missing or extra observation label")
    require(len({(row["编号"], row["操作和配置"]) for row in ops}) == len(ops), "repeated operation")
    for row in ops:
        n = int(row["编号"])
        require(drivers[n]["参考驱动"] == row["标签"], "driver label mismatch")
        require(bool(binding(n, row["操作和配置"])) == (row["候选"] != "—"), "missing or false evidence")
    if 21 in drivers:
        require(not drivers[21]["参考通用适配器"] and not drivers[21]["数字平台任务插件"],
                "review newly registered AIProxyLibrary")
    return drivers


def render(drivers, operations, streams):
    rows = [(int(r["编号"]), r["操作和配置"], r["候选"], r["参考或未评估原因"]) for r in operations]
    require(set(streams) == {"sequence", "isolated"}, "missing stream mode")
    for mode, arms in streams.items():
        values = []
        for arm in ("candidate", "new_api"):
            counts = arms[arm]
            total = sum(counts.values())
            require(total == 11, "unexpected text stream contract")
            values.append(f"{counts.get('pass', 0)}/{total}")
        rows.append((61, "stream." + mode, *values))

    totals = collections.Counter()
    lines = ["编号\t参考标签\t参考通用驱动\t数字任务插件\t操作和配置\t本轮实测绑定\t候选\t参考\t迁移复核"]
    for n, op, candidate, ref in sorted(rows):
        driver = drivers[n]
        mapped = binding(n, op)
        state = verdict(candidate) if mapped else UNTESTED[n]
        if not mapped:
            ref = "—"
        totals[state if mapped else "未配对"] += 1
        lines.append("\t".join([str(n), driver["参考驱动"], driver["参考通用适配器"] or "—",
                               driver["数字平台任务插件"] or "—", op, mapped or "—", candidate, ref, state]))
    return totals, "\n".join(lines) + "\n"


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--evidence", type=Path, required=True)
    parser.add_argument("--tag", required=True)
    parser.add_argument("--candidate", required=True)
    parser.add_argument("--verify", action="store_true")
    args = parser.parse_args()
    require(re.fullmatch(r"[A-Za-z0-9_-]+", args.tag), "simple directory tag required")
    root = args.evidence
    rev = args.candidate
    inv = root / ("e05-" + args.tag) / "inventory"
    observed, streams, out = (root / (p + "-" + args.tag) for p in ("observations", "stream", "migration"))

    def sources():
        return {p.name: join.material(p) for p in (inv, observed, streams)}

    before = sources()
    stamp = join.read(inv / "manifest.json")
    join.bind(stamp, rev)
    actual = {k: v for k, v in before["inventory"].items() if k != "manifest.json"}
    require(stamp["dirty"] is False and stamp["files"] == actual and actual["drivers.tsv"] == PINNED,
            "unverified driver inventory")
    join.verify("workflows/expand.py", "--evidence", root, "--tag", args.tag, "--candidate", rev, "--verify")
    join.verify("choice/streams.py", streams)
    summary = join.read(streams / "summary.json")
    join.bind(summary, rev, "new_api")
    ops = join.table(observed / "operations.tsv")
    drivers = check(join.table(inv / "drivers.tsv"), ops)
    totals, table = render(drivers, ops, summary["counts"])
    require(before == sources(), "evidence changed during review")
    report = {"candidate": rev, "reference": join.REFERENCE, "files": before, "labels": len(drivers),
              "unpaired": sorted(UNTESTED), "rows": sum(totals.values()), "review": totals,
              "scope": "isolated synthetic contracts only; not live authorization or an import plan"}
    outputs = {"bindings.tsv": table, "report.json": json.dumps(report, ensure_ascii=False, indent=2, sort_keys=True) + "\n"}
    if not args.verify:
        out.mkdir(mode=0o700)
        for name, body in outputs.items():
            with (out / name).open("xb") as f:
                f.write(body.encode())
    require({p.name for p in out.iterdir()} == outputs.keys(), "unexpected migration report")
    for name, body in outputs.items():
        require((out / name).read_bytes() == body.encode(), "migration report differs")
    print(len(drivers), "labels", report["rows"], "rows", dict(totals))


if __name__ == "__main__":
    main()
