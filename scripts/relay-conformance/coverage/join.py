"""Rebuild E05 evidence from the registered inventory and five raw loopback replays."""
import argparse
from collections import Counter, defaultdict
from contextlib import redirect_stdout
import csv
import hashlib
import importlib.util
import io
import json
from pathlib import Path
import re
import sys
import tempfile

BASE = Path(__file__).resolve().parents[1]
PACKAGE = "github.com/laiai/laiai-next/core/internal/server"
PIN = "0143253591179419b6a1a374ee8e350018dd6c66"
# The registered descriptors, independent of LAIAI's matching rules and test results.
NEWAPI_SHA = "64cf149c43165339fd162a598d64ca4ffb3c3dcd6e9941c9fdb111f04444ff6b"
# Registration rows, expanded operations, setup observations, Go output marker.
GROUPS = {
    "host": (31, 35, 0, " HOST_CASE "),
    "creative": (35, 68, 10, " CREATIVE "),
    "google": (8, 12, 12, " GOOGLE_MATRIX "),
    "alibaba": (21, 21, 36, " ALIBABA "),
    "video": (55, 55, 18, " VIDEO "),
}
DIMENSIONS = {"drivers": 60, "plugins": 17, "models": 121, "host-protocols": 66}
CASES = ("success", "unauthorized", "unsupported", "upstream_failure")
PLANES = ("gin", "caddy")
EFFECTS = ("submits", "polls", "reads", "captured", "released")
MEASUREMENTS = ("transport", "case", "http", "result", "calls", *EFFECTS)


def module(name):
    filename = "collect.py" if name == "inventory" else "run.py"
    spec = importlib.util.spec_from_file_location("e05_" + name, BASE / name / filename)
    runner = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(runner)
    return runner


def require(ok, message):
    if not ok:
        raise ValueError(message)


def decode(raw):
    def unique(items):
        obj = dict(items)
        require(len(obj) == len(items), "duplicate JSON member")
        return obj

    def invalid(_):
        raise ValueError("non-finite number")

    return json.loads(raw, object_pairs_hook=unique, parse_constant=invalid)


def json_bytes(obj):
    return (json.dumps(obj, ensure_ascii=False, indent=2, sort_keys=True, allow_nan=False) + "\n").encode()


def digest(raw):
    return hashlib.sha256(raw).hexdigest()


def tsv(rows):
    dst = io.StringIO(newline="")
    writer = csv.DictWriter(dst, fieldnames=rows[0].keys(), delimiter="\t", lineterminator="\n")
    writer.writeheader()
    writer.writerows(rows)
    return dst.getvalue().encode()


def read_table(data):
    return list(csv.DictReader(io.StringIO(data.decode()), delimiter="\t"))


def by_key(rows):
    index = {}
    for row in rows:
        key = row["来源"], row["方法"], row["公开路径"]
        require(key not in index, f"duplicate reference {key}")
        index[key] = row
    return index


def check_grid(key, variants, cells):
    expected = {(v, plane, case) for v in variants for plane in PLANES for case in CASES}
    require(variants and all(variants) and len(expected) == 8 * len(variants)
            and Counter(cells) == Counter(expected),
            f"missing or conflicting operations, transports or cases on {key}")


def check_events(name, events):
    """The older per-vendor readers count successes but don't check all event ordering."""
    running, seen = [], set()
    marker = GROUPS[name][-1]
    for i, event in enumerate(events):
        test, action = event.get("Test", ""), event["Action"]
        require(event.get("Package") == PACKAGE, f"{name} unexpected Go package")
        allowed = {"Action", "Test", "Package", "Time"}
        if action == "output":
            allowed.add("Output")
        elif action == "pass":
            allowed.add("Elapsed")
        require(event.keys() <= allowed, f"{name} unknown fields on {action}")
        if not test:
            require(i == len(events) - 1 and action == "pass" and not running,
                    f"{name} misplaced or incomplete Go package result")
        elif action == "run":
            # The test name may itself contain a slash, e.g. a full request path.
            nested = test.startswith(running[-1] + "/") if running else "/" not in test
            require(test not in seen and nested, f"{name} unexpected run {test}")
            running.append(test)
            seen.add(test)
        elif action == "pass":
            require(running and running[-1] == test, f"{name} unexpected pass {test}")
            running.pop()
        else:
            require(running and running[-1] == test and action == "output" and marker in event.get("Output", ""),
                    f"{name} failed, skipped or unrecognized event")
            payload = decode(event["Output"].partition(marker)[2])
            require(type(payload.get("http")) is int, f"{name} invalid HTTP status type")
    require(seen and not running and not events[-1].get("Test"), f"{name} incomplete Go events")
    if name == "host":
        # Only the host suite embeds paths containing slashes in subtest names.
        # Its fixture plan validates every parent and exact observation owner.
        return module("host").report(events)


def check_local(local):
    for field in ("providers", "families"):
        values = local[field]
        require(values and all(values) and len(values) == len(set(values)), f"invalid local {field}")
    routes = local["routes"]
    gates = {"", *local["families"]}
    require(len(routes) == len({(r["Method"], r["Path"]) for r in routes})
            and all(r["Gate"] in gates for r in routes), "duplicate local route or unknown gate")


def inventory(folder, candidate):
    info = decode((folder / "manifest.json").read_bytes())
    require(re.fullmatch("[0-9a-f]{40}", candidate) and info["candidate"] == candidate
            and info["reference"] == PIN and info["dirty"] is False, "wrong or dirty inventory revision")
    files = {"newapi.json", "laiai.json", "local.tsv", "routes.tsv", *(k + ".tsv" for k in DIMENSIONS)}
    require(set(info) == {"candidate", "reference", "dirty", "files"} and set(info["files"]) == files,
            "unexpected inventory manifest")
    raw = {filename: (folder / filename).read_bytes() for filename in files}
    hashes = {k: digest(v) for k, v in raw.items()}
    require(hashes == info["files"] and hashes["newapi.json"] == NEWAPI_SHA, "inventory digest mismatch")
    local = decode(raw["laiai.json"])
    check_local(local)
    with tempfile.TemporaryDirectory() as d, redirect_stdout(io.StringIO()):
        module("inventory").emit(Path(d), decode(raw["newapi.json"]), local)
        for filename, data in raw.items():
            if filename.endswith(".tsv"):
                require((Path(d) / filename).read_bytes() == data, f"cannot reproduce inventory/{filename}")
    rows = by_key(read_table(raw["routes.tsv"]))
    require(len(rows) == 162 and Counter(r["状态"] for r in rows.values()) == {"不参与": 12, "未测": 150},
            "inventory population changed or an entry lacks a local match")
    return info, rows, raw


def legacy_files(name, runner, entries, routes, events):
    """Alibaba and Creative have a report() gate but no offline file renderer."""
    matrix, setup = runner.report(routes, events)
    note = "Gin、Caddy 各四类，详见 matrix.tsv"
    if name == "alibaba":
        note = "Gin、Caddy 各四类。创建仅验证异步。查询仅验证本地读取。详见 matrix.tsv"
    for row in entries:
        paths = runner.expand(row["公开路径"]) if name == "creative" else [row["公开路径"]]
        row.update(状态="合成回放通过", 依据=note, 候选回归用例=runner.TEST, 实测路径=",".join(paths),
                   实测输入="json" if row["方法"] == "POST" else "none", 样本数=8 * len(paths))
    files = {"routes.tsv": tsv(entries), "matrix.tsv": tsv(matrix), "setup.tsv": tsv(setup)}

    def totals(rows):
        return {k: sum(row[k] for row in rows) for k in EFFECTS}

    counts = dict(passed=True, references=len(entries), paths=len(routes), cases=len(matrix),
                  transports=Counter(r["transport"] for r in matrix), outcomes=Counter(r["case"] for r in matrix),
                  effects=totals(matrix), fixture_effects=totals(setup), total_effects=totals(matrix + setup),
                  files={k: digest(data) for k, data in files.items()})
    return files, counts


def replay(name, root, inventory_info, tools):
    """Use the same report and file generation code as each group's offline verifier."""
    runner = module(name)
    folder = root / name
    raw = (folder / "events.jsonl").read_bytes()
    events = [decode(line) for line in raw.splitlines()]
    host_matrix = check_events(name, events)
    info, entries, *routes = runner.inventory(root / "inventory")
    require(info == inventory_info, "inventory changed during replay")
    if name == "host":
        files, measured = runner.evidence(entries, host_matrix, raw,
                                          archived_routes=(folder / "routes.tsv").read_bytes())
        selector = "^(" + "|".join(runner.TESTS) + ")$"
    else:
        selector = "^" + runner.TEST + "$"
        if name == "google":
            measured, files = runner.render(info, entries, routes[0], events)
        elif name == "video":
            matrix, setup = runner.report(routes[0], events)
            files, measured = runner.evidence(entries, matrix, setup, raw)
        else:
            files, measured = legacy_files(name, runner, entries, routes[0], events)
            # These suites' original summaries cover only TSVs. Bind their retained
            # Go events separately in the joined report without rewriting the originals.
            files["events.jsonl"] = raw

    timeout = "6m" if name == "host" else "4m"
    command = ["go", "test", "-p", "1", "-tags=sonic", "-race", "-count=1", "-timeout=" + timeout,
               "-json", "-run", selector, "./core/internal/server"]
    expected = dict(scope="synthetic-loopback", reference=PIN, inventory_candidate=info["candidate"],
                    inventory_sha256=info["files"]["routes.tsv"], candidate=info["candidate"], dirty=False,
                    command=command, **tools)
    expected.update(measured)
    summary = (folder / "summary.json").read_bytes()
    # JSON equality in Python otherwise treats True, 1 and 1.0 as equivalent.
    saved = decode(summary)
    require(saved.keys() == expected.keys(), f"{name} missing or unexpected summary fields")
    for key, value in expected.items():
        require(json_bytes(saved[key]) == json_bytes(value), f"{name} summary mismatch on {key}")
    require(set(p.name for p in folder.iterdir()) == {*files, "summary.json"}, f"{name} unexpected files")
    for filename, data in files.items():
        require((folder / filename).read_bytes() == data, f"{name}/{filename} disagrees with events")
    return files, digest(summary)


def join_group(name, files, catalog, proofs, matrix, setup):
    entries = by_key(read_table(files["routes.tsv"]))
    lookup = {}
    grids = defaultdict(list)
    matrix_before, setup_before = len(matrix), len(setup)
    for key, row in entries.items():
        require(key in catalog and catalog[key]["状态"] == "未测" and key not in proofs,
                f"{name} unexpected, excluded or repeated reference {key}")
        _, method, ref = key
        require(row["状态"] == "合成回放通过" and (method, ref) not in lookup,
                f"{name} unproved or ambiguous source for {method} {ref}")
        lookup[method, ref] = key
        proofs[key] = dict(row, 分组=name)
    for filename, dest in (("matrix.tsv", matrix), ("setup.tsv", setup)):
        if filename not in files:
            continue
        for row in read_table(files[filename]):
            key = lookup[row["method"], row["reference"]]
            variant = row.get("action") or row["path"]
            if filename == "matrix.tsv":
                grids[key].append((variant, row["transport"], row["case"]))
            else:
                require(row["case"] == "setup", f"{name} non-setup observation in setup.tsv")
            dest.append(dict(分组=name, 来源=key[0], 方法=key[1], 公开路径=key[2], 实测动作或路径=variant,
                             **{k: row.get(k, "") for k in MEASUREMENTS}))

    for key, row in entries.items():
        variants = (row.get("操作") or row["实测路径"]).split(",")
        check_grid(key, variants, grids[key])
        require(len(grids[key]) == int(row["样本数"]), f"{name} conflicting sample count on {key}")
    refs, paths, fixtures, _ = GROUPS[name]
    observations, prepared = len(matrix) - matrix_before, len(setup) - setup_before
    require((len(entries), observations, prepared) == (refs, paths * 8, fixtures), f"{name} incomplete group")
    return dict(references=len(entries), variants=observations // 8, cases=observations, setup=prepared)


def route_table(catalog, proofs):
    selected = {k for k, row in catalog.items() if row["状态"] != "不参与"}
    require(proofs.keys() == selected, f"unproved references {sorted(selected - proofs.keys())}")
    host = module("host")
    rows = []
    for key, original in catalog.items():
        row = proofs.get(key, original)
        observed, missing, state = "", "", "不参与"
        if key in selected:
            if row["分组"] == "host":
                observed = host.fixture_input(row["方法"], row["公开路径"])
            else:
                observed = row["实测输入"]
            require(observed and row.get("实测输入", observed) == observed, f"invalid fixture input on {key}")
            if original["输入"] == "待逐个解码确认":
                state = "参考输入待确定"
            else:
                advertised = set(original["输入"].split("|"))
                require(observed in advertised, f"unexpected input type on {key}")
                missing = "|".join(sorted(advertised - {observed}))
                state = "部分输入未测" if missing else "夹具输入匹配"
        rows.append({**{k: row[k] for k in original}, "分组": row.get("分组", ""),
                     "操作": row.get("操作", ""), "实测路径": row.get("实测路径", ""),
                     "实测输入": observed, "未测输入": missing, "输入核对": state, "样本数": row.get("样本数", 0)})
    return rows


def match_formats(rows, registry):
    expected = {(vendor, "POST", path) for vendor, path, _ in registry}
    index = by_key(rows)
    pending = {k for k, row in index.items() if row["输入核对"] == "参考输入待确定"}
    require(len(expected) == len(registry) == 62 and pending == expected, "reference plugin path mismatch")
    for key in expected:
        row = index[key]
        require(row["输入"] == "待逐个解码确认" and row["实测输入"] == "json" and not row["未测输入"],
                f"unexpected reference input {key}")
    for key in expected:
        index[key].update(输入="json", 输入核对="参考解码器与夹具匹配")


def reference_inputs(rows, folder, inputs):
    formats = module("formats")
    require(formats.NEW == PIN, "unexpected reference commit")
    entries = formats.definitions()
    cases = formats.matrix(entries)
    with redirect_stdout(io.StringIO()):
        formats.verify(folder, cases)
    match_formats(rows, entries)
    inputs["reference-formats/manifest.json"] = digest((folder / "manifest.json").read_bytes())
    return dict(paths=len(entries), variants=len(cases), cases=len(cases) * len(formats.KINDS))


def input_gaps(rows):
    fields = ("来源", "方法", "公开路径", "输入", "实测输入", "未测输入", "输入核对")
    gaps = [{k: row[k] for k in fields} for row in rows
            if row["输入核对"] in {"部分输入未测", "参考输入待确定"}]
    missing = [dict(source=r["来源"], method=r["方法"], path=r["公开路径"], input=r["未测输入"])
               for r in gaps if r["未测输入"]]
    return gaps, dict(reference_unknown=len(gaps) - len(missing), untested=missing)


def dimensions(raw):
    rows, counts = [], {}
    plugins = {r["插件"]: r["候选驱动"] for r in read_table(raw["plugins.tsv"])}
    for name, expected in DIMENSIONS.items():
        entries = read_table(raw[name + ".tsv"])
        require(len(entries) == expected, f"{name} inventory changed")
        counts[name] = len(entries)
        for r in entries:
            candidate = r.get("本地候选", r.get("候选驱动", ""))
            if name == "drivers":
                ref, note = r["类型"] + " " + r["参考驱动"], r["状态"]
            elif name == "plugins":
                ref = r["插件"] + "@" + r["版本"]
                note = r["类型"] + ("，仅声明宿主协议" if r["类型"] == "驱动" and r["路由数"] == "0" else "")
            elif name == "models":
                ref, note = r["插件"] + "/" + r["模型"], r["备注"]
            else:
                candidate = plugins[r["插件"]]
                ref = " ".join(r[k] for k in ("插件", "协议", "操作", "方法", "路径"))
                note = "输入 " + r["输入"] + "，模式 " + (r["模式"] or "未指定")
            rows.append(dict(维度=name, 参考项=ref, 候选驱动=candidate, 结构说明=note, 验收="未测",
                             清单文件="inventory/" + name + ".tsv"))
    return rows, counts


def report(summary):
    supplement = summary.get("reference_decoders")
    scope = "用于离线读取注册信息和运行插件解码器。" if supplement else "仅用于离线读取注册信息。"
    note = (f"另有 {summary['input_coverage']['reference_unknown']} 条[参考输入待确定](input-gaps.tsv)。"
            "夹具的输入类型不能证明参考端支持相同格式。")
    if supplement:
        note = (f"参考端 {supplement['paths']} 条原生 POST 路径的 {supplement['variants']} 个变体分别用 JSON、"
                f"multipart、表单与空请求体核对，共 {supplement['cases']} 次。JSON 样本通过解码和意图校验，"
                "其余三类样本在插件入口被拒绝。只对照载荷类型，未证明同一请求字段、上游转换或响应等价。")
    lines = [
        "# E05 本地双入口复核",
        "",
        f"LAIAI `{summary['candidate']}` 的 {summary['tested']} 条参考入口通过合成回放。"
        f"New API `{PIN}` {scope}",
        "",
        "| 分组 | 参考入口 | 动作或路径变体 | 主样本 | 单列准备 |",
        "|---|---:|---:|---:|---:|",
    ]
    for name, group in summary["groups"].items():
        lines.append(f"| {name} | {group['references']} | {group['variants']} | {group['cases']} | {group['setup']} |")
    lines.extend([
        f"| 合计 | {summary['tested']} | {summary['variants']} | {summary['cases']} | {summary['setup']} |",
        "",
        "共 162 条登记。11 条未实现占位和 1 条内部体验入口保留在 [清单](routes.tsv)，不计入实测。",
        "每个变体分别走 Gin 与 Caddy，验证成功、无权限、无能力或资源不可用、上游或依赖失败。"
        "两个 Gemini 通配入口各测三种动作。MJ 采用无前缀与三种具名速度。Suno 两种提交和 Vertex 两种操作分别计入"
        "[主矩阵](matrix.tsv)。[准备样本](setup.tsv) 单列。别名和变体数不能解释为独立能力数。",
        "",
        "## 仍需独立验证",
        "",
        "本地 `POST /v1/images/edits` 只测了 multipart，JSON 未测。"
        "`POST /v1/videos` 只测了 JSON，multipart 未测。"
        + note,
        "",
        f"[结构差异账](dimensions.tsv) 保留 60 个渠道标签，其中 {summary['unmapped_drivers']} 个无候选名称"
        "（含保留编号和特殊类型）。17 个插件包含 6 个请求处理插件。"
        f"121 条模型声明涉及 {summary['model_names']} 个模型名。另列 66 条插件宿主协议操作。以上均未逐项验收。",
        "",
        "本次只核对 LAIAI 指定合成样本的传输与断言。未对 New API 服务发送同负载请求，未连接真实厂商，"
        "未验证生产开通、全参数、真实媒体质量或性能。不能据此判定功能追平或领先。",
        "",
    ])
    return "\n".join(lines).encode()


def build(root, candidate, reference_formats=None):
    info, catalog, raw = inventory(root / "inventory", candidate)
    host = decode((root / "host/summary.json").read_bytes())
    tools = {k: host[k] for k in ("go", "caddy")}
    require(re.fullmatch(r"go version go\d+\.\d+\.\d+ [\w.-]+/[\w.-]+", tools["go"])
            and re.fullmatch(r"v\d+\.\d+\.\d+[^\r\n]*", tools["caddy"]), "invalid tool versions")
    inputs = {"inventory/manifest.json": digest((root / "inventory/manifest.json").read_bytes())}
    proofs, groups, matrix, setup = {}, {}, [], []
    for name in GROUPS:
        files, checksum = replay(name, root, info, tools)
        inputs[name + "/summary.json"] = checksum
        inputs[name + "/events.jsonl"] = digest(files["events.jsonl"])
        groups[name] = join_group(name, files, catalog, proofs, matrix, setup)

    rows = route_table(catalog, proofs)
    if reference_formats:
        supplement = reference_inputs(rows, reference_formats, inputs)
    unresolved, coverage = input_gaps(rows)
    gaps, counts = dimensions(raw)
    summary = dict(scope="laiai-synthetic-loopback", candidate=candidate, reference=PIN, dirty=False,
                   newapi_replay=False, real_vendor=False, production=False, parity="未判定",
                   references=len(catalog), excluded=len(catalog) - len(proofs), tested=len(proofs),
                   variants=len(matrix) // 8, cases=len(matrix), setup=len(setup), groups=groups,
                   transports=Counter(r["transport"] for r in matrix), outcomes=Counter(r["case"] for r in matrix),
                   untested=counts, model_names=len({r["模型"] for r in read_table(raw["models.tsv"])}),
                   unmapped_drivers=sum(not r["本地候选"] for r in read_table(raw["drivers.tsv"])),
                   inputs=inputs, input_coverage=coverage, **tools)
    if reference_formats:
        summary["reference_decoders"] = supplement
    files = {"routes.tsv": tsv(rows), "matrix.tsv": tsv(matrix), "setup.tsv": tsv(setup),
             "input-gaps.tsv": tsv(unresolved), "dimensions.tsv": tsv(gaps), "report.md": report(summary)}
    summary["files"] = {k: digest(v) for k, v in files.items()}
    files["summary.json"] = json_bytes(summary)
    return files


def run(root, out, candidate, verify, reference_formats=None):
    files = build(root, candidate, reference_formats)
    if verify:
        require(set(p.name for p in out.iterdir()) == set(files), "missing or unexpected exports")
        for name, data in files.items():
            require((out / name).read_bytes() == data, f"joined export differs: {name}")
    else:
        out.mkdir(parents=True, mode=0o700)
        for name, data in files.items():
            (out / name).write_bytes(data)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("root", type=Path, help="capture root containing inventory and all five groups")
    parser.add_argument("out", type=Path, help="new directory, or an existing report for --verify")
    parser.add_argument("--candidate", required=True, help="expected full LAIAI commit")
    parser.add_argument("--reference-formats", type=Path, help="re-verify supplementary plugin decoder evidence")
    parser.add_argument("--verify", action="store_true", help="compare every existing export, without writing")
    args = parser.parse_args()
    try:
        run(args.root, args.out, args.candidate, args.verify, args.reference_formats)
    except (OSError, ValueError, KeyError, TypeError, IndexError, AttributeError, StopIteration, csv.Error) as exc:
        sys.exit(f"E05 拒判，{exc}")
    print("E05 本地合成证据复核通过，150 条入口、191 个变体、1528 格主样本、76 条准备。")
