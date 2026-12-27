"""Probe the three old wire contracts separately from today's vendor endpoints."""

import argparse
from pathlib import Path
import json
import re
import subprocess
import sys
import tempfile

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE.parent / "replay"))
from build import BASE, NEW, ENV, TOOLCHAIN, digest, fingerprint, require, revision, run, write_json
from cluster import clean_env, isolation

DRIVERS = {11: "PaLM generateMessage", 15: "文心旧版 RPC", 16: "智谱 v3"}
CASES = ("json", "history", "stream", "unauthorized", "unrouted", "reject", "malformed")
FLAGS = ("registered", "Path", "Body", "Credential", "Text", "Terminal")
ARMS = ("candidate", "laiai_base", "new_api")


def revision_map(sources):
    revisions = {name: revision(sources[name], name) for name in ARMS}
    require(revisions["laiai_base"] == BASE and revisions["new_api"] == NEW, "wrong baseline")
    return revisions


def validate(rows):
    require(type(rows) is list and len(rows) == len(DRIVERS) * len(CASES), "incomplete set")
    seen = set()
    registration = {}
    for r in rows:
        require(type(r) is dict and set(r) == {"driver", "scenario", "http", "sends", *FLAGS}, "schema")
        n, case = r["driver"], r["scenario"]
        require(type(n) is int and n in DRIVERS and case in CASES and (n, case) not in seen, "wrong row")
        seen.add((n, case))
        require(all(type(r[k]) is bool for k in FLAGS), "invalid observation")
        require(type(r["http"]) is int and 100 <= r["http"] < 600, "invalid HTTP code")
        require(type(r["sends"]) is int and r["sends"] >= 0, "invalid dispatch count")
        require(registration.setdefault(n, r["registered"]) == r["registered"], "registration changed")
        if not r["sends"]:
            require(not any(r[k] for k in ("Path", "Credential", "Body")), "false origin evidence")
        if r["http"] != 200:
            require(not (r["Text"] or r["Terminal"]), "false client evidence")


def verdict(r):
    if r["scenario"] == "unauthorized":
        return "拒绝且未外发" if r["sends"] == 0 and r["http"] in (401, 403) else "鉴权不符合"
    if r["scenario"] == "unrouted":
        return "拒绝且未外发" if r["sends"] == 0 and 400 <= r["http"] <= 599 else "路由不符合"
    if not r["registered"]:
        return "未注册" if not r["sends"] else "意外派发"
    if not r["sends"]:
        return "未派发"
    if not all(r[k] for k in ("Path", "Body", "Credential")):
        return "请求不符"
    if r["sends"] != 1:
        return "多次派发"
    if r["scenario"] in ("reject", "malformed"):
        return "可见失败" if 400 <= r["http"] <= 599 else "未返回错误状态"
    if r["http"] == 200 and r["Text"] and r["Terminal"]:
        return "往返通过"
    return "响应不符"


def capture(name, checkout, commit):
    ref = name == "new_api"
    package, folder, adapter = ("router", "router", "newapi") if ref else ("server", "core/internal/server", "laiai")
    require(revision(checkout, name) == commit, "checkout changed")
    with tempfile.TemporaryDirectory(prefix="dialects-", dir="/tmp") as tmp:
        root = Path(tmp).resolve()
        (root / "sock").mkdir()
        shared = root / "common.go"
        shared.write_text(
            (HERE / "common_test.go.txt").read_text().replace("package main\n", "package " + package + "\n", 1)
        )
        files = {
            checkout / folder / "legacy_dialect_test.go": shared,
            checkout / folder / "legacy_install_test.go": HERE / (adapter + "_test.go.txt"),
        }
        require(not any(f.exists() for f in files), "probe path already occupied")
        overlay = root / "overlay.json"
        write_json(overlay, {"Replace": {str(k): str(v) for k, v in files.items()}})
        exe = root / "probe.test"
        subprocess.run(
            ["go", "test", "-c", "-tags=sonic", "-overlay", overlay, "-o", exe, "./" + folder],
            cwd=checkout, env=ENV, check=True, timeout=480,
        )
        require(revision(checkout, name) == commit, "checkout changed during build")
        cmd = [
            *isolation(root, root, root), exe, "-test.run=^Test(LegacyDialect|DialectControls)$",
            "-test.count=1", "-test.timeout=150s", "-test.v",
        ]
        result = subprocess.run(
            cmd, cwd=root, env={**clean_env(root), "GIN_MODE": "release", "SQL_MAX_LIFETIME": "1800"},
            stdin=subprocess.DEVNULL, stdout=subprocess.PIPE, stderr=subprocess.STDOUT, timeout=160,
        )
        rows = root / "observed.json"
        if result.returncode or not rows.is_file() or any(
            ("--- PASS: " + test + " (").encode() not in result.stdout
            for test in ("TestLegacyDialect", "TestDialectControls")
        ):
            locations = re.findall(rb"[\w-]+(?:_test)?\.go(?:\.txt)?:\d+", result.stdout)
            raise RuntimeError(f"{name} failed, locations {locations[-8:]}")
        observed = json.loads(rows.read_bytes())
        validate(observed)
        return {"probe_sha256": digest(exe), "rows": observed, "rows_sha256": fingerprint(observed)}


def inputs():
    paths = [
        Path(__file__), *HERE.glob("*_test.go.txt"), HERE.parent / "replay/build.py",
        HERE.parent / "replay/cluster.py", HERE.parent / "replay/affinity.py",
    ]
    return {str(p.relative_to(HERE.parent)): digest(p) for p in paths}


def table(arms):
    out = [
        "# 旧版渠道独立复核", "",
        "三方同一组 Chat 请求和本机模拟上游。结果只表示测试模型在指定格式下的表现。"
        "百度授权响应由测试传输层生成，智谱只检查头字段形状。鉴权拒绝只测网关。"
        "上游拒绝和无效 JSON 只有在收到正确请求时才评价。"
        "不纳入现行协议计数，不代表厂商服务仍在运行。", "",
        "| 编号 | 入口 | 案例 | 候选 | 原版 | New API |",
        "| --- | --- | --- | --- | --- | --- |",
    ]
    index = {}
    for name in ARMS:
        arm = arms[name]
        validate(arm["rows"])
        require(all(re.fullmatch("[0-9a-f]{64}", arm[k]) for k in ("probe_sha256", "rows_sha256")), "digest")
        require(fingerprint(arm["rows"]) == arm["rows_sha256"], "changed rows")
        for row in arm["rows"]:
            index[name, row["driver"], row["scenario"]] = (
                f"{verdict(row)} {row['http']} / {row['sends']} 次"
            )
    for n, title in DRIVERS.items():
        for case in CASES:
            entries = " | ".join(index[name, n, case] for name in ARMS)
            out.append(f"| {n} | {title} | {case} | {entries} |")
    return "\n".join(out) + "\n"


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    for arg in (*ARMS, "out"):
        parser.add_argument("--" + arg.replace("_", "-"), required=True, type=Path)
    parser.add_argument("--verify", action="store_true")
    args = parser.parse_args()
    sources = {name: getattr(args, name).resolve() for name in ARMS}
    versions = revision_map(sources)
    doc = args.out / "results.json"
    report = args.out / "逐项对照.md"
    if not args.verify:
        require(run("go", "env", "GOVERSION") == TOOLCHAIN, "unexpected Go toolchain")
        require(not args.out.exists(), "choose a new output directory")
        before = inputs()
        arms = {arm: capture(arm, sources[arm], versions[arm]) for arm in ARMS}
        require(inputs() == before and versions == revision_map(sources), "changed while testing")
        args.out.mkdir()
        write_json(doc, dict(commits=versions, go=TOOLCHAIN, inputs=before, arms=arms, digest=fingerprint(arms)))
        report.write_text(table(arms))
    data = json.loads(doc.read_bytes())
    require(data["commits"] == versions and data["go"] == TOOLCHAIN and data["inputs"] == inputs(), "inputs")
    arms = data["arms"]
    require(set(arms) == set(ARMS) and fingerprint(arms) == data["digest"], "results")
    require(table(arms) == report.read_text(), "changed report")
    print(f"3 gateways × {len(DRIVERS)} legacy dialects × {len(CASES)} cases observed, controls verified")


if __name__ == "__main__":
    main()
