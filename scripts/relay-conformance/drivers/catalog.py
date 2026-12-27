"""Join G2 samples by reference label, preserving each dialect and operation."""

import argparse
import csv
from io import StringIO
import json
from pathlib import Path

import retrieval
import run

ARMS = (run.DIRECT, *run.ARMS)
SUITES = {"chat": run, "retrieval": retrieval, "ollama": run.Ollama}
# Absence from these gateway comparisons says nothing about a different
# operation, one-sided fixtures, a plugin, or live availability.
OUTSIDE = {
    0: "保留编号",
    2: "按 Midjourney 任务操作核验",
    5: "单独核验 Midjourney Plus 方言",
    11: "旧版 PaLM 协议未测",
    15: "百度旧协议未测，不复用编号 46",
    16: "智谱旧协议未测，不复用编号 26",
    18: "讯飞专用传输未测",
    21: "AIProxyLibrary 协议未测",
    33: "Bedrock 模型、区域与事件流需独立对照",
    36: "按音乐任务动作核验",
    37: "Dify 工作流与对话需分别核验",
    41: "Vertex 身份、区域和模型路径需独立对照",
    49: "Coze 会话、轮询与副作用需独立核验",
    50: "按 Kling 任务动作核验",
    51: "按即梦任务动作核验",
    52: "按 Vidu 任务动作核验",
    54: "按豆包任务动作核验，不复用编号 45",
    55: "按 Sora 任务动作核验",
    56: "按 Replicate 任务和文件交付核验",
    57: "订阅渠道未测，Codex 客户端互操作另计",
    61: "按独立插件和动作核验",
}


def scenarios(spec, profile, direct):
    if spec is retrieval:
        return retrieval.cases(profile, direct)
    return [k for k in run.KINDS if not direct or k not in retrieval.GATEWAY_ONLY]


def registration():
    for name, spec in SUITES.items():
        for p in spec.profiles():
            yield (p["id"], p.get("operation", name)), spec, p


def collect(folders, revision):
    for name, spec in SUITES.items():
        run.verify(folders[name], revision, spec)
    with (folders["chat"] / "drivers.tsv").open(encoding="utf-8") as f:
        names = {int(r["类型"]): r["参考驱动"] for r in csv.DictReader(f, delimiter="\t")}
    facts = {}
    for name, spec in SUITES.items():
        facts[spec] = {
            arm: spec.index(run.parse((folders[name] / (arm + ".json")).read_bytes()), arm == run.DIRECT)
            for arm in ARMS
        }
    samples = {}
    for key, spec, p in registration():
        tests = {}
        for arm in ARMS:
            direct = arm == run.DIRECT
            checks = scenarios(spec, p, direct)
            passed = 0
            for kind in checks:
                if spec is retrieval:
                    faults = retrieval.failures(p, facts[spec][arm][key + (kind,)], direct)
                else:
                    faults = run.failures(p, facts[spec][arm][p["id"], kind], direct)
                passed += int(not faults)
            tests[arm] = (passed, len(checks))
        run.require(key not in samples, "duplicate registration")
        samples[key] = (p["provider"], tests)
    return render(names, samples)


def render(names, samples):
    expected = {k: (s, p) for k, s, p in registration()}
    labels = {n for n, _ in expected}
    run.require(len(names) == 60 and set(names) - labels == set(OUTSIDE), "unclassified channel")
    run.require(samples.keys() == expected.keys() and labels <= names.keys(), "incomplete operations")
    buf = StringIO()
    writer = csv.writer(buf, delimiter="\t", lineterminator="\n")
    writer.writerow(["编号", "参考标签", "操作与配置", *ARMS, "范围"])
    met = dict.fromkeys(ARMS, 0)
    for n, label in sorted(names.items()):
        if n in OUTSIDE:
            writer.writerow([n, label, "", *(["本组未测"] * len(ARMS)), OUTSIDE[n]])
            continue
        profiles, values, passed = [], {k: [] for k in ARMS}, dict.fromkeys(ARMS, True)
        for key in sorted(k for k in expected if k[0] == n):
            spec, policy = expected[key]
            provider, results = samples[key]
            run.require(provider == policy["provider"] and results.keys() == met.keys(), "mismatched profile")
            profiles.append(key[1] + "/" + provider)
            for arm in ARMS:
                hits, size = results[arm]
                run.require(type(hits) is int and type(size) is int and 0 <= hits <= size
                            and size == len(scenarios(spec, policy, arm == run.DIRECT)), "invalid case count")
                passed[arm] &= hits == size
                values[arm].append(f"{hits}/{size}")
        run.require(passed[run.DIRECT], "direct control failed")
        for arm in ARMS:
            met[arm] += int(passed[arm])
        writer.writerow([n, label, " · ".join(profiles), *(" · ".join(values[k]) for k in ARMS),
                         "仅限已列操作与样本"])
    return buf.getvalue(), dict(labels=len(names), observed_labels=len(labels), operations=len(samples),
                                outside=sorted(OUTSIDE), fully_met_for_tested_operations=met)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    for arg in SUITES:
        parser.add_argument("--" + arg, required=True, type=Path)
    parser.add_argument("--commit", required=True)
    parser.add_argument("--out", type=Path, required=True)
    parser.add_argument("--verify", action="store_true")
    args = parser.parse_args()
    folders = {name: getattr(args, name) for name in SUITES}
    table, summary = collect(folders, args.commit)
    summary.update(candidate=args.commit, manifests={k: run.digest(p / "manifest.json") for k, p in folders.items()})
    files = {"channels.tsv": table, "summary.json": json.dumps(summary, sort_keys=True, indent=2) + "\n"}
    if not args.verify:
        args.out.mkdir(mode=0o700)
    for name, body in files.items():
        path = args.out / name
        if not args.verify:
            with path.open("xb") as f:
                f.write(body.encode())
        run.require(path.read_bytes() == body.encode(), "catalog evidence differs")
    print(summary)
    if summary["fully_met_for_tested_operations"]["candidate"] != summary["observed_labels"]:
        raise SystemExit("one or more candidate operations differ")


if __name__ == "__main__":
    main()
