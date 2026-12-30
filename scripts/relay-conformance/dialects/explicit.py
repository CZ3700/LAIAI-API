"""Additional configured arm. Reuse the sealed default comparison without regrading it."""

import argparse
from pathlib import Path
import json
import sys
import tempfile
from unittest.mock import patch

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE))
import run as base

INSTALL = HERE / "explicit/laiai_test.go.txt"
EXPECTED = {
    "json": "往返通过", "history": "往返通过", "stream": "往返通过",
    "unauthorized": "拒绝且未外发", "unrouted": "拒绝且未外发",
    "reject": "可见失败", "malformed": "可见失败",
}


def capture(candidate, commit):
    # Only the channel creation input changes. The request generator,
    # client decoder, independent origin, cases and controls are byte-identical.
    with tempfile.TemporaryDirectory(prefix="old-chat-", dir="/tmp") as tmp:
        staging = Path(tmp).resolve()
        (staging / "common_test.go.txt").symlink_to(HERE / "common_test.go.txt")
        (staging / "laiai_test.go.txt").symlink_to(INSTALL)
        with patch.object(base, "HERE", staging):
            return base.capture("candidate", candidate, commit)


def build_table(defaults, explicit, commit):
    base.validate(explicit["rows"])
    base.require(base.fingerprint(explicit["rows"]) == explicit["rows_sha256"], "explicit digest")
    arms = {**defaults, "explicit": explicit}
    verdicts = {
        (name, r["driver"], r["scenario"]): (base.verdict(r), r["http"], r["sends"])
        for name, a in arms.items() for r in a["rows"]
    }
    out = [
        "# 旧版文本协议的显式渠道复验", "",
        f"候选版本 `{commit}`。保留[默认三方实测](逐项对照.md)，只增加独立的显式配置。",
        "所有请求、模拟服务、断言和观测字段不变。每格依次为判定、HTTP 状态和模型请求次数。"
        "文心使用模拟预颁票据，独立换票流程另测。智谱这里检查签名头形状，单元测试另验签名。"
        "PaLM 使用兼容服务，以完整响应模拟客户端流，不代表原厂旧服务仍在线。", "",
        "| 协议 | 样本 | 显式配置 | 候选默认 | 原版默认 | New API |",
        "| --- | --- | --- | --- | --- | --- |",
    ]
    good = 0
    for n, title in base.DRIVERS.items():
        for case in base.CASES:
            values = [verdicts[name, n, case] for name in ("explicit", *base.ARMS)]
            good += int(values[0][0] == EXPECTED[case])
            columns = " | ".join(f"{v} {http} / {sends}" for v, http, sends in values)
            out.append(f"| {title} | {case} | {columns} |")
    return "\n".join(out) + "\n", good


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    for arg in (*base.ARMS, "out"):
        parser.add_argument("--" + arg.replace("_", "-"), required=True, type=Path)
    parser.add_argument("--verify", action="store_true")
    args = parser.parse_args()
    sources = {name: getattr(args, name).resolve() for name in base.ARMS}
    revisions = base.revision_map(sources)
    defaults = args.out / "results.json"
    data = json.loads(defaults.read_bytes())
    base.require(data["commits"] == revisions and data["go"] == base.TOOLCHAIN, "commit")
    base.require(data["inputs"] == base.inputs() and set(data["arms"]) == set(base.ARMS), "inputs")
    base.require(base.fingerprint(data["arms"]) == data["digest"], "default rows")
    base.require(base.table(data["arms"]) == (args.out / "逐项对照.md").read_text(), "default verdict")
    inputs = dict(source=base.digest(Path(__file__)), installer=base.digest(INSTALL), defaults=base.digest(defaults))
    doc = args.out / "explicit.json"
    report = args.out / "显式配置对照.md"
    commit = revisions["candidate"]
    if not args.verify:
        base.require(not doc.exists() and not report.exists(), "already captured")
        base.require(base.run("go", "env", "GOVERSION") == base.TOOLCHAIN, "unexpected Go toolchain")
        arm = capture(sources["candidate"], commit)
        table, _ = build_table(data["arms"], arm, commit)
        base.require(base.inputs() == data["inputs"] and base.revision_map(sources) == revisions, "inputs changed")
        base.write_json(doc, dict(commits=revisions, inputs=inputs, arm=arm, digest=base.fingerprint(arm)))
        report.write_text(table)
    proof = json.loads(doc.read_bytes())
    base.require(proof["inputs"] == inputs and proof["commits"] == revisions, "explicit inputs")
    base.require(base.fingerprint(proof["arm"]) == proof["digest"], "explicit arm")
    text, passed = build_table(data["arms"], proof["arm"], commit)
    base.require(text == report.read_text(), "explicit verdict")
    print(f"configured {passed}/{len(base.DRIVERS) * len(base.CASES)} including controls")
    base.require(passed == len(base.DRIVERS) * len(base.CASES), "incomplete dialect")


if __name__ == "__main__":
    main()
