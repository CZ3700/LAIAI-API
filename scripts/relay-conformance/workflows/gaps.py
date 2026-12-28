"""Explain unmet candidate observations without changing any comparison score."""
import argparse
from collections import Counter
import hashlib
import json
from pathlib import Path
import re

import join
from join import require


def one(rows, key, value):
    matches = [r for r in rows if r[key] == value]
    require(len(matches) == 1, f"expected one {key}={value}")
    return matches[0]


def partial(media):
    trace = media["trace"]["image.partial"]
    submit = one(trace, "step", "submit")
    require(len(trace) == 1 and len(submit["origin"]) == 1 and submit["client"]["http"] == 200
            and len(submit["client"]["images"]) == 1, "unexpected partial delivery")
    ingress = submit["gateway"]["ingress"]
    require(len(ingress) == 1 and ingress[0]["request"], "missing partial request")
    log = one(media["native"]["logs"], "request", ingress[0]["request"])
    require(log["delivery"] == "partial", "mismatched partial delivery log")


def confirming(trace, repeat):
    calls = [origin for step in trace for origin in (step["origin"] or [])]
    require(len(calls) == 1 and calls[0]["accepted"] is True and calls[0]["http"] == 0
            and (calls[0].get("op") == "video" if repeat else calls[0].get("method") == "POST"),
            "missing or repeated create, or unexpected response")
    todo = [("submit", 202)]
    if repeat:
        todo += [("repeat", 202), ("read_final", 200)]
    require([r["step"] for r in trace if r["client"] is not None] == [k for k, _ in todo],
            "missing or additional client actions")
    first = one(trace, "step", "submit")
    key = first["client"]["id"]
    require(key and first["origin"] == calls, "ambiguous first create")
    for name, status in todo:
        step = one(trace, "step", name)
        client = step["client"]
        require(client["http"] == status and client["id"] == key and client["phase"] == "confirming"
                and client["state"] == "queued", "inconsistent unconfirmed response")
        task = one(step["gateway"]["tasks"], "id", key)
        require(task["owner"] is True and task["version"] == 2 and task["phase"] == "confirming"
                and task["state"] == "queued" and task["remote"] == ""
                and task["artifacts"] == task["events"] == 0, "invalid unconfirmed local task")


def pending_mj(row):
    require(row["local"] is True and row["owner"] is True and row["posts"] == 1
            and row["confirmed"] is False and row["pending"] is True, "MJ receipt was not pending")


def disabled_video(case, media):
    step = one(media["trace"][case], "step", "remix" if case == "video.remix" else "submit")
    require(media["settings"]["workflow"] == 1 and step["client"]["http"] == 422
            and not step["origin"], "default action dispatched or not refused")


def choice(case, data):
    sequence = data["sequence"]
    head = next((i for i, row in enumerate(sequence) if row["status"] == 503), 0)
    require(head >= 5 and all(row["status"] == 502 and row["sends"] == 1
                              for row in sequence[head-5:head]), "missing five preceding upstream failures")
    row = one(sequence, "case", case)
    check = one(data["isolated"], "case", case)
    require(row["status"] == 503 and row["sends"] == 0 and row["delivered"] is False
            and check["sends"] == 1 and check["status"] == (200 if case == "last" else 502)
            and check["delivered"] == (case == "last"), "inconsistent sequence or fresh instance")


MODES = {"fast", "relax", "turbo", "fast_full", "fast_missing_id"}
PENDING = {"missing_id", "full_with_id", "fast_missing_id", "full_positive_header"}


def explain(family, case, result, sources, pairs):
    if family in ("media.default", "media.configured") and case == "image.partial" and result == "partial":
        partial(sources["media"][family.split(".")[1] + ".laiai"])
        return "图片不足", "客户端收到 1 张，日志记录 partial", ""
    if family == "media.default" and case in {"video.upload", "video.remix", "video.lost", "video.idempotent"}:
        disabled_video(case, sources["media"]["default.laiai"])
        other = pairs["media.configured", case]
        return "默认未启用", "该动作 422，未发给上游。混剪的父任务单列", other
    if family == "media.configured" and case == "video.lost" and result == "unconfirmed":
        confirming(sources["media"]["configured.laiai"]["trace"][case], True)
        return "视频待确认", "1 笔接单，重试和查询仍是同一待确认任务，无成品或终态事件", ""
    if family == "plugin-video" and result == "unconfirmed":
        plugin, action = case.split(" · ")
        require(plugin in join.VIDEO.values() and action == "lost", "unknown video driver")
        confirming(sources["video"][plugin]["laiai"]["trace"][action], False)
        return "视频待确认", "1 笔接单无回执，202，无成品或终态事件。此样本只测首提", ""
    if family.startswith("mj.default.") and case in MODES and result == "diff":
        row = one(sources["default"], "name", case)
        require(row["http"] == 404 and row["posts"] == 0 and not row["local"], "unexpected default MJ action")
        return "默认未启用", "模式前缀 404，未外发", pairs[family.replace("default", "configured"), case]
    if family.startswith("mj.") and case in PENDING and result == "pending":
        row = one(sources[family.split(".")[1]], "name", case)
        pending_mj(row)
        return "MJ 待确认", f"1 次提交，HTTP {row['http']}，业务码 {row['code']}，平台状态待确认", ""
    if family == "choice.sequence" and case in {"conflict", "bad_count", "mixed", "wrong_role", "last"}:
        choice(case, sources["choice"])
        return "连续失败后暂拒", "前五次上游错误后 503，0 次派发", pairs["choice.isolated", case]
    raise ValueError(f"unclassified candidate gap {family}/{case}/{result}")


def evaluate(rows, sources):
    keys = [(r["组别"], r["同条件场景"]) for r in rows]
    require(len(keys) == len(set(keys)), "duplicate source pair")
    pairs = {key: (i, r["候选结果"]) for i, (key, r) in enumerate(zip(keys, rows), 2)}
    details = []
    for line, (key, row) in enumerate(zip(keys, rows), 2):
        for col in ("候选满足", "参考满足"):
            require(row[col] in {"True", "False"}, "missing original verdict")
        if row["候选满足"] == "True":
            continue
        family, case = key
        reason, observation, other = explain(family, case, row["候选结果"], sources, pairs)
        details.append(dict(line=line, family=family, case=case, candidate=row["候选结果"],
                            reference=row["参考结果"], reference_met=row["参考满足"] == "True",
                            reason=reason, observation=observation, alternate=other or None))
    return details


def audit(base, tag, revision):
    def folder(name):
        return base / (name + "-" + tag)
    files = {
        "pairs": folder("observations") / "pairs.tsv",
        "report": folder("observations") / "report.json",
        "media": folder("media") / "observations.json",
        "video": folder("plugin-video") / "observations.json",
        "choice": folder("choice") / "candidate.json",
        **{p: folder("mj") / (p + ".json") for p in ("default", "configured")}
    }

    def digests():
        return {k: hashlib.sha256(path.read_bytes()).hexdigest() for k, path in files.items()}

    before = digests()
    join.verify("workflows/expand.py", "--evidence", base, "--tag", tag, "--candidate", revision, "--verify")
    sources = {name: join.read(f) for name, f in files.items() if name not in ("pairs", "report")}
    for name in ("media", "video"):
        sources[name] = sources[name]["observations"]
    rows = join.table(files["pairs"])
    gaps = evaluate(rows, sources)
    require(before == digests(), "comparison changed during audit")
    return dict(candidate=revision, reference=join.REFERENCE, source_sha256=before,
                script_sha256=hashlib.sha256(Path(__file__).read_bytes()).hexdigest(),
                total=len(rows), unmet=len(gaps), reference_only=sum(r["reference_met"] for r in gaps),
                categories=dict(Counter(r["reason"] for r in gaps)), gaps=gaps)


def render(result, tag):
    summary = (f'原表 {result["total"]} 项。候选未满足 {result["unmet"]} 项，'
               f'其中仅参考方满足 {result["reference_only"]} 项。')
    lines = ["# 逐项核对未满足的对照样本", "", summary, "",
             f'候选 `{result["candidate"]}`，参考 `{result["reference"]}`。'
             "按原始判定保留差异。关联列仅列另一个配置或独立实例下的结果，不能抵消原判。", "",
             "MJ 的两种参考标签共用同一份候选观测。待确认没有计入交付，"
             "外发和本地任务记录不能证明最终扣款或释放。", ""]
    for reason, count in result["categories"].items():
        lines += [f"## {reason}　{count} 条", "", "| 原行 | 组别与场景 | 候选 | 参考 | 复核 | 关联行及候选结果 |",
                  "| ---: | --- | --- | --- | --- | --- |"]
        for g in result["gaps"]:
            if g["reason"] != reason:
                continue
            def link(number):
                return f"[{number}](../observations-{tag}/pairs.tsv#L{number})"
            alt = g["alternate"]
            related = link(alt[0]) + " " + alt[1] if alt else "—"
            ref = "**" + g["reference"] + "**" if g["reference_met"] else g["reference"]
            lines.append(f'| {link(g["line"])} | {g["family"]} · {g["case"]} | {g["candidate"]} | '
                         f'{ref} | {g["observation"]} | {related} |')
        lines.append("")
    return "\n".join(lines)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--evidence", type=Path, required=True)
    parser.add_argument("--tag", required=True)
    parser.add_argument("--candidate", required=True)
    parser.add_argument("--verify", action="store_true")
    args = parser.parse_args()
    require(re.fullmatch(r"[A-Za-z0-9_-]+", args.tag) and re.fullmatch(r"[a-f0-9]{40}", args.candidate),
            "use a simple directory tag and full candidate commit")
    result = audit(args.evidence, args.tag, args.candidate)
    folder = args.evidence / ("gaps-" + args.tag)
    outputs = {"report.json": json.dumps(result, ensure_ascii=False, indent=2, sort_keys=True) + "\n",
               "逐项复核.md": render(result, args.tag)}
    if not args.verify:
        folder.mkdir(mode=0o700)
        for name, content in outputs.items():
            with (folder / name).open("xb") as f:
                f.write(content.encode())
    require(set(x.name for x in folder.iterdir()) == outputs.keys(), "unexpected gap report files")
    for name, content in outputs.items():
        require((folder / name).read_bytes() == content.encode(), "gap report changed")
    print(result["total"], result["unmet"], result["reference_only"], result["categories"])


if __name__ == "__main__":
    main()
