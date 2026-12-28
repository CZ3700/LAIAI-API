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
GAP_FIELDS = ("来源", "方法", "公开路径", "输入", "实测输入", "未测输入", "输入核对")
ENCODING_MARKER = " HOST_ENCODING "
IMAGE_TEST, VIDEO_TEST = "TestE05ImageEditsJSON", "TestE05VideoCreateMultipart"
IMAGE_PATH, VIDEO_PATH = "/v1/images/edits", "/v1/videos"
ENCODING_COMMAND = ["go", "test", "-p", "1", "-tags=sonic", "-race", "-count=1", "-timeout=6m",
                    "-json", "-run", f"^({IMAGE_TEST}|{VIDEO_TEST})$", "./core/internal/server"]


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


def tsv(rows, fields=None):
    dst = io.StringIO(newline="")
    writer = csv.DictWriter(dst, fieldnames=fields or rows[0].keys(), delimiter="\t", lineterminator="\n")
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
    encoding_probe = name == "host-encodings"
    marker = ENCODING_MARKER if encoding_probe else GROUPS[name][-1]
    observations = []
    for i, event in enumerate(events):
        test, action = event.get("Test", ""), event["Action"]
        require(event.get("Package") == PACKAGE, f"{name} unexpected Go package")
        allowed = {"Action", "Package", "Test"}
        if action == "output":
            allowed.add("Output")
        if encoding_probe:
            # record.retain strips timing, ordinary logs and all other fields.
            require("Test" not in event or test, "empty encoding test name")
        else:
            allowed.add("Time")
            if action == "pass":
                allowed.add("Elapsed")
        require(event.keys() <= allowed, f"{name} unknown fields on {action}")
        if not test:
            require(i == len(events) - 1 and action == "pass" and not running,
                    f"{name} misplaced or incomplete Go package result")
        elif action == "run":
            # The test name may itself contain a slash, e.g. a full request path.
            nested = test.startswith(running[-1] + "/") if running else "/" not in test
            if encoding_probe:
                nested = test.rpartition("/")[0] == (running[-1] if running else "")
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
            if encoding_probe:
                require(event["Output"].startswith(marker), "unfiltered encoding observation")
                observations.append((test, payload))
    require(seen and not running and not events[-1].get("Test"), f"{name} incomplete Go events")
    if encoding_probe:
        return seen, observations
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


def tool_versions(info):
    tools = {k: info[k] for k in ("go", "caddy")}
    require(re.fullmatch(r"go version go\d+\.\d+\.\d+ [\w.-]+/[\w.-]+", tools["go"])
            and re.fullmatch(r"v\d+\.\d+\.\d+[^\r\n]*", tools["caddy"]), "invalid tool versions")
    return tools


def encoding_rows(events):
    """Bind each extra observation to the exact Go subtest and its measured effects."""
    seen, observations = check_events("host-encodings", events)
    expected = {}
    nodes = {IMAGE_TEST, VIDEO_TEST, VIDEO_TEST + "/no-capability", VIDEO_TEST + "/granted"}
    for boundary, plane in module("host").PLANES.items():
        image = IMAGE_TEST + "/" + boundary
        denied = VIDEO_TEST + "/no-capability/" + boundary
        granted = VIDEO_TEST + "/granted/" + boundary
        nodes.update((image, denied, granted))
        for test, path, kind, case, code, result, posts, polls, lookup in (
            (image, IMAGE_PATH, "json", "missing-image", 400, "no_dispatch", 0, 0, 0),
            (image, IMAGE_PATH, "json", "unauthorized", 401, "no_dispatch", 0, 0, 0),
            (image, IMAGE_PATH, "json", "unsupported", 503, "no_dispatch", 0, 0, 0),
            (image, IMAGE_PATH, "json", "success", 200, "decoded", 1, 0, 0),
            (image, IMAGE_PATH, "json", "upstream_failure", 502, "invalid_upstream", 1, 0, 0),
            (denied, VIDEO_PATH, "multipart", "no-capability", 422, "no_dispatch", 0, 0, 0),
            (granted, VIDEO_PATH, "multipart", "unauthorized", 401, "no_dispatch", 0, 0, 0),
            (granted, VIDEO_PATH, "multipart", "granted", 202, "succeeded", 1, 1, 200),
            (granted, VIDEO_PATH, "multipart", "upstream_failure", 400, "rejected", 1, 0, 0),
        ):
            expected[test, case] = dict(transport=plane, method="POST", reference=path, input=kind, case=case,
                                        http=code, result=result, submits=posts, polls=polls, lookup_http=lookup,
                                        captured=int(result in ("decoded", "succeeded")),
                                        released=int(result in ("invalid_upstream", "rejected")))
    require(seen == nodes, "encoding test tree mismatch")
    rows = []
    for test, row in observations:
        want = expected.pop((test, row.get("case")), None)
        require(want and json_bytes(row) == json_bytes(want), "misassigned, duplicate or invalid encoding observation")
        rows.append(dict(test=test, **{field: row[field] for field in want}))
    require(not expected and len(rows) == 18, "incomplete encoding observations")
    return rows


def encoding_files(raw, candidate, tools):
    require(re.fullmatch("[0-9a-f]{40}", candidate), "expected full encoding candidate SHA")
    rows = encoding_rows([decode(line) for line in raw.splitlines()])
    files = {"events.jsonl": raw, "host-encodings.tsv": tsv(rows)}
    summary = dict(scope="synthetic-loopback-host-encodings", candidate=candidate, dirty=False, reference=PIN,
                   caddy_enabled=True, command=ENCODING_COMMAND, **tool_versions(tools),
                   paths=2, cases=len(rows), transports=Counter(r["transport"] for r in rows),
                   outcomes=Counter(r["case"] for r in rows), files={k: digest(v) for k, v in files.items()})
    files["summary.json"] = json_bytes(summary)
    return files


def verify_encodings(folder, candidate, tools=None):
    if tools is None:
        tools = decode((folder / "summary.json").read_bytes())
    files = encoding_files((folder / "events.jsonl").read_bytes(), candidate, tools)
    export(folder, files, True)
    return files


def match_encodings(rows):
    index = by_key(rows)
    expected = {
        ("host", "POST", IMAGE_PATH): ("multipart", "json", "JSON 补测成功与缺图拒绝"),
        ("host", "POST", VIDEO_PATH): ("json", "multipart", "multipart 条件支持，补测开通成功与未开通拒绝"),
    }
    pending = {k for k, row in index.items() if row["输入核对"] == "部分输入未测"}
    require(pending == expected.keys(), "host encoding paths do not match input gaps")
    for key, (main, extra, _) in expected.items():
        row = index[key]
        require(row["分组"] == "host" and row["样本数"] == "8" and row["输入"] == "json|multipart"
                and row["实测输入"] == main and row["未测输入"] == extra, f"unexpected host input {key}")
    for key, (main, extra, note) in expected.items():
        detail = f"主矩阵仅 {main}，见 matrix.tsv。补测 {extra}，见 host-encodings.tsv。两种输入均经 Gin 和 Caddy 检查四类场景"
        index[key].update(实测输入="json|multipart", 未测输入="", 输入核对=note, 依据=detail)


def input_gaps(rows):
    gaps = [{k: row[k] for k in GAP_FIELDS} for row in rows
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
    host_note = ("本地 `POST /v1/images/edits` 只测了 multipart，JSON 未测。"
                 "`POST /v1/videos` 只测了 JSON，multipart 未测。")
    if "host_encodings" in summary:
        host_note = ("[两种补充编码](host-encodings.tsv) 分别经 Gin 和 Caddy 核对成功、未认证、能力不可用及上游失败。"
                     "另测图片编辑缺图。共 18 条，不计入主矩阵及准备样本。图片编辑 JSON 无路由返回 503，缺图返回 400。"
                     "视频创建 multipart 为条件支持，未开通返回 422。显式允许后可提交，轮询后查得成功。"
                     "两种输入未认证均返回 401。以上本地拒绝没有外发和实扣。上游返回无效图片结果或明确拒绝视频时，"
                     "分别返回 502 和 400，均只提交一次、释放一次且未实扣。\n\n")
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
        "## 补充输入与验证边界" if "host_encodings" in summary else "## 仍需独立验证",
        "",
        host_note + note,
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


def build(root, candidate, reference_formats=None, host_encodings=None):
    info, catalog, raw = inventory(root / "inventory", candidate)
    host = decode((root / "host/summary.json").read_bytes())
    tools = tool_versions(host)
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
    if host_encodings:
        encodings = verify_encodings(host_encodings, candidate, tools)
        match_encodings(rows)
        for name in ("summary.json", "events.jsonl"):
            inputs["host-encodings/" + name] = digest(encodings[name])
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
             "input-gaps.tsv": tsv(unresolved, GAP_FIELDS), "dimensions.tsv": tsv(gaps)}
    if host_encodings:
        measured = decode(encodings["summary.json"])
        summary["host_encodings"] = {k: measured[k] for k in ("paths", "cases", "transports", "outcomes")}
        files["host-encodings.tsv"] = encodings["host-encodings.tsv"]
    files["report.md"] = report(summary)
    summary["files"] = {k: digest(v) for k, v in files.items()}
    files["summary.json"] = json_bytes(summary)
    return files


def export(out, files, verify):
    if verify:
        require(set(p.name for p in out.iterdir()) == set(files), "missing or unexpected exports")
        for name, data in files.items():
            require((out / name).read_bytes() == data, f"joined export differs: {name}")
    else:
        out.mkdir(parents=True, mode=0o700)
        for name, data in files.items():
            (out / name).write_bytes(data)


def run(root, out, candidate, verify, reference_formats=None, host_encodings=None):
    export(out, build(root, candidate, reference_formats, host_encodings), verify)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("root", type=Path, help="capture root containing inventory and all five groups")
    parser.add_argument("out", type=Path, help="new directory, or an existing report for --verify")
    parser.add_argument("--candidate", required=True, help="expected full LAIAI commit")
    parser.add_argument("--reference-formats", type=Path, help="re-verify supplementary plugin decoder evidence")
    parser.add_argument("--host-encodings", type=Path, help="re-verify the two extra host wire formats")
    parser.add_argument("--verify", action="store_true", help="compare every existing export, without writing")
    args = parser.parse_args()
    try:
        run(args.root, args.out, args.candidate, args.verify, args.reference_formats, args.host_encodings)
    except (OSError, ValueError, KeyError, TypeError, IndexError, AttributeError, StopIteration, csv.Error) as exc:
        sys.exit(f"E05 拒判，{exc}")
    print("E05 本地合成证据复核通过，150 条入口、191 个变体、1528 格主样本、76 条准备。")
