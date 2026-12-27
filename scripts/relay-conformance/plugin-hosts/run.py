"""Compare plugin host contracts to the candidate's standard HTTP ingress."""
import argparse
import base64
from collections import Counter
import csv
from hashlib import sha256
import io
import json
import os
from pathlib import Path
import re
import shutil
import subprocess
import sys
import tempfile
from urllib.parse import parse_qs, urlsplit

HERE = Path(__file__).resolve().parent
ROOT = HERE.parents[2]
sys.path.insert(0, str(HERE.parent / "media-comparison"))
import workload
import configured
from configured import PNG, materialize, describe_difference

PIN = "0143253591179419b6a1a374ee8e350018dd6c66"
INVENTORY = "064334fdd394602bb180a2ef5f538efc4833d1b2335527a34416da90add86a07"
MODELS = {
    "alibaba": ("dashscope", "wan2.6-t2v"),
    "doubao": ("volcengine", "doubao-seedance-1-0-pro-250528"),
    "google": ("veo", "veo-3.1-generate-preview"),
    "hailuo": ("hailuo", "MiniMax-Hailuo-2.3"),
    "jimeng": ("jimeng_gateway", "jimeng_vgfm_t2v_l20"),
    "kling": ("kling", "kling-v2-6"),
    "sora": ("sora", "sora-2"),
    "sunoapi": ("suno", "suno_lyrics"),
    "vertex-ai": ("vertex", "veo-3.1-generate-preview"),
    "vidu": ("vidu", "viduq2"),
    "xai": ("xai_video", "grok-imagine-video"),
}
IMAGE = {
    "alibaba": {"generate": "qwen-image-plus", "edit": "qwen-image-edit-plus"},
    "doubao": {"generate": "doubao-seedream-4-5-251128", "edit": "doubao-seedream-4-5-251128"},
}
TEST = "TestE05PluginHostContracts"
PACKAGE = "github.com/laiai/laiai-next/core/internal/server"


def require(ok, why):
    if not ok:
        raise ValueError(why)


def inventory():
    data = (HERE / "host-protocols.tsv").read_bytes()
    require(sha256(data).hexdigest() == INVENTORY, "changed reference inventory")
    return list(csv.DictReader(io.StringIO(data.decode()), delimiter="\t"))


def expand(rows):
    require(rows == inventory(), "missing, reordered or unexpected plugin operation")
    vectors = []
    for row in rows:
        plugin, protocol, op, method = (row[k] for k in ("插件", "协议", "操作", "方法"))
        provider, model = MODELS[plugin]
        if protocol == "openai_image":
            model = IMAGE[plugin][op]
        variants = row["模式"].split(",") if row["模式"] else row["输入"].split("|")
        for variant in variants:
            key = "/".join((plugin, protocol, op, method, variant))
            vectors.append(dict(id=key, plugin=plugin, protocol=protocol, operation=op, method=method,
                                path=row["路径"], variant=variant, model=model, provider=provider))
    require(len(vectors) == len({v["id"] for v in vectors}) == 100, "incomplete host variants")
    return vectors


def reference(repository, vectors, enabled=False):
    def blob(path):
        return subprocess.check_output(["git", "--no-replace-objects", "-C", repository,
                                        "show", PIN + ":" + path], timeout=10).decode()
    sources = {name: blob(f"plugins/tasks/{name}/plugin.js") for name in MODELS}
    request = dict(sources=sources, vectors=vectors, png=PNG, enabled=enabled)
    out = subprocess.run(["node", HERE / "reference.mjs"], input=json.dumps(request).encode(),
                         stdout=subprocess.PIPE, timeout=15, check=True, env={"PATH": os.environ["PATH"]})
    result = decode(out.stdout)
    require(list(result) == [v["id"] for v in vectors], "reference vector mismatch")
    return result


MARKER = " PLUGIN_HOST "
FIELDS = {"id", "case", "http", "result", "actions", "wire", "refusal", "captured", "released",
          "task", "sha", "length", "mime"}
NATIVE = {"vertex-ai", "xai"}


def decode(data):
    def unique(pairs):
        require(len(dict(pairs)) == len(pairs), "duplicate JSON member")
        return dict(pairs)

    def invalid(_):
        raise ValueError("non-finite number")

    return json.loads(data, object_pairs_hook=unique, parse_constant=invalid)


def read_events(events, vectors, enabled=False):
    """Check ownership and order before considering any candidate outcome."""
    steps = [("run", TEST, None)]
    cases = {v["id"]: v for v in vectors}
    methods = ("POST", "GET", "HEAD")
    for plugin in MODELS:
        name = TEST + "/" + plugin
        steps.append(("run", name, None))
        ordered = sorted((v for v in vectors if v["plugin"] == plugin),
                         key=lambda v: (v["protocol"] if enabled else "", methods.index(v["method"])))
        native = not enabled and plugin in NATIVE
        for v in ordered:
            if native and v["method"] == "GET":
                steps.append(("output", name, (plugin + "/openai_video/create/POST/json", "native_setup")))
                native = False
            steps.append(("output", name, (v["id"], "unauthorized")))
            if enabled and v["protocol"] == "openai_responses" and v["method"] == "GET":
                steps.append(("output", name, (v["id"], "other_key")))
            steps.append(("output", name, (v["id"], "probe")))
        steps.append(("pass", name, None))
    steps.extend([("pass", TEST, None), ("pass", "", None)])
    require(len(events) == len(steps), f"incomplete replay, got {len(events)}/{len(steps)} events")
    rows = {}
    for e, (action, owner, key) in zip(events, steps):
        require(e.get("Action") == action and e.get("Test", "") == owner and e.get("Package") == PACKAGE,
                f"wrong, skipped or misplaced test {owner}")
        if action != "output":
            continue
        _, marker, payload = e["Output"].partition(MARKER)
        require(marker and MARKER not in payload, f"missing or repeated marker on {key}")
        row = decode(payload)
        extra = set()
        if enabled and key[1] == "probe":
            if cases[key[0]]["method"] == "POST":
                extra.update({"shape", "raw_sha"})
            if cases[key[0]]["operation"] != "content":
                extra.add("reply")
            if cases[key[0]]["protocol"] == "openai_image":
                extra.add("image_fetch")
        require(isinstance(row, dict) and row.keys() == FIELDS | extra and
                key == (row["id"], row["case"]) and key not in rows,
                f"duplicate, misattributed or incomplete observation {key}")
        numbers = {"http", "captured", "released", "length"}
        require(all(type(row[field]) is int for field in numbers)
                and all(type(row[field]) is str for field in FIELDS - numbers - {"actions"})
                and type(row["actions"]) is list and all(type(a) is str for a in row["actions"]),
                f"invalid fields {key}")
        if extra:
            require(all(type(row[k]) is (str if k == "raw_sha" else dict) for k in extra), f"invalid detail {key}")
        if key[1] in {"unauthorized", "other_key"}:
            denial = 401 if key[1] == "unauthorized" else 404
            require((row["http"], row["result"], row["actions"]) == (denial, "denied", [])
                    and not any(row[f] for f in ("wire", "refusal", "captured", "released", "task", "sha")),
                    f"bad negative control {key}")
        rows[key] = row
    return rows


def vertex_poll():
    return ("POST /v1/projects/lab-vertex/locations/us-east5/publishers/google/models/"
            + MODELS["vertex-ai"][1] + ":fetchPredictOperation")


def check_delivery(v, row, clip, length):
    method, plugin = v["method"], v["plugin"]
    expected = method + " /@id/1"
    if plugin == "sora":
        expected = method + " /v1/videos/@id/content"
    if plugin == "vertex-ai":
        expected = vertex_poll()
    attrs = ("http", "task", "actions", "captured", "released", "mime", "result", "sha")
    require(tuple(row[k] for k in attrs) == (200, "succeeded", [expected], 0, 0, "video/mp4",
                                             "bytes" if method == "GET" else "headers",
                                             clip if method == "GET" else "")
            and (row["length"] == length or plugin == "vertex-ai" and row["length"] == -1),
            f"wrong video or task at {v['id']}")


def sequence(v):
    polls = {
        "alibaba": ["GET /api/v1/tasks/@id"],
        "doubao": ["GET /api/v3/contents/generations/tasks/@id"],
        "google": [f"GET /v1beta/models/{v['model']}/operations/@id"],
        "hailuo": ["GET /v1/query/video_generation?task_id=@id", "GET /v1/files/retrieve?file_id=file-@id"],
        "jimeng": ["POST /jimeng/api/common/v3/get_result_v2"],
        "kling": ["GET /v1/videos/text2video/@id"],
        "sora": ["GET /v1/videos/@id"],
        "vertex-ai": [vertex_poll()],
        "vidu": ["GET /ent/v2/tasks/@id/creations"],
        "xai": ["GET /v1/videos/@id"],
    }
    prefix = ["POST /token"] if v["plugin"] == "vertex-ai" else []
    return prefix + ["POST " + v["target"]] + polls[v["plugin"]]


def rejected(v, row):
    """Only a characterized refusal qualifies as a measured gap."""
    plugin, variant, protocol = v["plugin"], v["variant"], v["protocol"]
    code, actions, reason, released = 400, [], "", 0
    note = "派发前拒绝"
    if protocol == "openai_responses":
        if variant == "none":
            code, note = 404, "未获媒体 Responses 回执，仅未知 ID 反例"
        elif variant != "background" and plugin != "vertex-ai":
            prefix = {"google": "/v1beta", "doubao": "/api/v3", "sora": "/v1", "xai": "/v1"}.get(plugin, "")
            actions, released = ["POST " + prefix + "/chat/completions"], 1
            reason = "wrong_authority" if plugin in ("google", "vidu") else "wrong_target"
            note = "误投 Chat，未提交媒体任务"
    elif protocol == "openai_video":
        require(v["operation"] == "create" and (plugin in NATIVE or variant == "multipart" and plugin != "sora"),
                f"unexpected video regression {v['id']}")
        code = 502 if plugin == "vertex-ai" else 422
        note = "标准创建未派发，原生创建可用" if plugin in NATIVE else "不接受纯文本 multipart"
    else:
        require(plugin == "alibaba" or v["operation"] == "edit", "unexpected image regression")
        released = 1
        if plugin == "doubao":
            actions, reason, note = ["POST /api/v3/images/edits"], "wrong_target", "误投 edits，参考使用 generations"
        else:
            actions = ["POST " + v["target"]]
            if v["operation"] == "edit":
                reason, note = "wrong_payload", "未转成 input.messages 图文块"
            else:
                code, note = 502, "上游成功返回 output.choices，网关未交付图片"
    receiptless = v["method"] != "POST"
    require((row["http"], row["actions"], row["refusal"], row["captured"], row["released"],
             row["task"], row["sha"], row["result"]) ==
            (code, actions, reason, 0, released, "", "", "no_receipt" if receiptless else "rejected"),
            f"unrecognized failure or charge {v['id']}")
    wire = bool(row["wire"])
    require(wire == (protocol == "openai_image" and v["operation"] == "generate" and plugin == "alibaba"),
            f"unexpected vendor acceptance {v['id']}")
    return ("未测" if receiptless else "未支持"), note


def wire_difference(v, actual, reference_body):
    """Rebuild the entire expected JSON body, including known candidate defaults."""
    plugin = v["plugin"]
    if v["variant"] == "multipart" and plugin == "sora":
        require(actual == "multipart", "missing Sora form")
        return "提交为 multipart，参考为 JSON"
    if not actual:
        return "无有效提交"
    body = dict(reference_body)
    if v["protocol"] == "openai_image":
        if plugin == "doubao":
            body.update(size="2k")
    elif plugin == "alibaba":
        body.update(parameters=dict(duration=5, resolution="720P"))
    elif plugin == "doubao":
        body.update(resolution="720p", execution_expires_after=3600)
    elif plugin == "google":
        body.update(parameters=dict(sampleCount=1))
    elif plugin == "hailuo":
        body.pop("duration")
        body.pop("resolution")
    elif plugin == "jimeng":
        body.update(frames=121)
    elif plugin == "kling":
        body.update(model=body["model_name"])
    elif plugin == "sora":
        body.update(seconds="4", size="720x1280")
    elif plugin == "vertex-ai":
        body.update(parameters=dict(sampleCount=1, durationSeconds=8))
    elif plugin == "vidu":
        body.update(resolution="540p")
        body.pop("duration")
    require(workload.sha(workload.encode(body)) == actual, f"unrecognized provider request {v['id']}")
    changes = [f"{field}={workload.encode(body.get(field)).decode()}" if field in body else f"缺少 {field}"
               for field in sorted(reference_body.keys() | body.keys())
               if body.get(field) != reference_body.get(field)]
    return "，".join(changes) or "相同"


def judge(v, row, clip, length):
    key, plugin, op = v["id"], v["plugin"], v["operation"]
    if row["wire"]:
        require(re.fullmatch("[0-9a-f]{64}", row["wire"]) or
                (plugin == "sora" and v["variant"] == row["wire"] == "multipart"), f"invalid request hash {key}")
    if row["http"] >= 400:
        require(row["case"] == "probe", f"native precondition failed {key}")
        require(row["mime"] == "application/json", f"bad error MIME {key}")
        return rejected(v, row)
    require(not row["refusal"] and not row["released"] and
            (v["method"] == "POST") == bool(row["wire"]), f"invalid dispatch {key}")
    if op == "content":
        check_delivery(v, row, clip, length)
        note = "校验可解码 MP4 摘要" if v["method"] == "GET" else "校验媒体头且无正文"
        if plugin == "vertex-ai":
            note += "，未声明长度"
    elif v["protocol"] == "openai_image":
        require((row["http"], row["result"], row["actions"], row["captured"], row["sha"], row["task"], row["mime"])
                == (200, "image", ["POST " + v["target"], "GET /frame.png"], 1, workload.sha(base64.b64decode(PNG)), "", "application/json"),
                f"image not delivered {key}")
        note = "校验单张 PNG 摘要"
    else:
        require(v["protocol"] == "openai_video" and row["task"] == "succeeded" and not row["sha"]
                and row["mime"] == "application/json", f"missing terminal task {key}")
        setup = row["case"] == "native_setup"
        require(setup or plugin not in NATIVE or op != "create", f"new standard receipt requires review {key}")
        if op == "create":
            require(row["actions"] == sequence(v) and row["captured"] == 1 and
                    (row["http"], row["result"]) == ((200, "native_receipt") if setup else (202, "legacy_video")),
                    f"incorrect submission, poll or charge {key}")
        else:
            require((row["actions"], row["http"], row["result"], row["captured"]) ==
                    ([], 200, "xai_video" if plugin == "xai" else "legacy_video", 0), f"wrong retrieval {key}")
        note = "返回 video.generation 和 task_id，非标准 video 对象"
        if setup:
            note = "仅校验原生创建"
        elif plugin == "xai":
            note = "厂商 done 格式，无标准视频对象"
    if plugin in NATIVE and op != "create":
        note = "前置为独立原生提交。" + note
    return "条件支持", note


def tsv(rows):
    buf = io.StringIO(newline="")
    writer = csv.DictWriter(buf, fieldnames=list(rows[0]), delimiter="\t", lineterminator="\n")
    writer.writeheader()
    writer.writerows(rows)
    return buf.getvalue().encode()


def analyze(vectors, ref, events, clip, enabled=False):
    rows = read_events(events, vectors, enabled)
    annotated, by_route = [], {}
    clip_sha = workload.sha(clip)
    hashes = [clip_sha, workload.sha(configured.second_clip(clip))] if enabled else []
    for v in vectors:
        key = v["id"]
        descriptor = ref[key]
        row = rows[key, "probe"]
        extra = {}
        if enabled:
            query = ref[v["plugin"] + "/openai_responses/create/POST/sync"]["query"]
            note, expected, comparison, extra = configured.judge(v, row, descriptor, query, hashes, len(clip))
            state = "条件支持"
        else:
            state, note = judge(v, row, clip_sha, len(clip))
            expected, comparison = "", "无请求体"
            if v["method"] == "POST":
                body = descriptor["wire"]
                expected = workload.sha(workload.encode(body))
                comparison = wire_difference(v, row["wire"], body)
                if (key, "native_setup") in rows:
                    setup = rows[key, "native_setup"]
                    judge(v, setup, clip_sha, len(clip))
                    wire_difference(v, setup["wire"], body)
        annotated.append({"样本": key, "模型": v["model"], "驱动": v["provider"],
                          "参考版本": descriptor["version"], "参考动作": descriptor.get("action", ""),
                          "参考上游": v["target"], "参考提交摘要": expected, "候选提交摘要": row["wire"],
                          "候选提交差异": comparison, "候选上游动作": " → ".join(row["actions"]) or "无",
                          "HTTP": row["http"], "结果": row["result"], "扣款次数": row["captured"],
                          "释放次数": row["released"], "状态": state, "依据": note, **extra})
        by_route.setdefault(key.rsplit("/", 1)[0], []).append((v["variant"], state, note))
    matrix = []
    for row in inventory():
        key = "/".join(row[f] for f in ("插件", "协议", "操作", "方法"))
        cells = by_route[key]
        states = {s for _, s, _ in cells}
        state = next(status for status in ("条件支持", "未测", "未支持") if status in states)
        matrix.append({**row, "状态": state, "实测": " | ".join(f"{var} {s} {note}" for var, s, note in cells)})
    require(len(matrix) == 66 and len(annotated) == 100, "incomplete host result")
    counts = dict(routes=Counter(r["状态"] for r in matrix), variants=Counter(r["状态"] for r in annotated),
                  probes=len(annotated), controls=len(annotated), native_setup=0 if enabled else len(NATIVE))
    if enabled:
        posts = [r for r in annotated if r["参考提交摘要"]]
        counts.update(profile="enabled", other_key=len(MODELS), submits=len(posts),
                      same_canonical=sum(r["候选提交差异"] == "相同" for r in posts),
                      same_schema=sum(r["请求结构"] == "相同" for r in posts),
                      raw_matches_reference_json=sum(r["原始字节与规范参考 JSON"] == "相同" for r in posts))
    return {"matrix.tsv": tsv(matrix), "variants.tsv": tsv(annotated)}, counts


GO = ["go", "test", "-p", "1", "-tags=sonic", "-race", "-count=1", "-timeout=5m",
      "-json", "-run", "^" + TEST + "$", "./core/internal/server"]


def test_env(folder):
    dsn = os.environ.get("LAIAI_PG_TEST_DSN", "")
    u = urlsplit(dsn)
    q = parse_qs(u.query, keep_blank_values=True, strict_parsing=True)
    require(u.scheme == "postgres" and not u.hostname and u.username and u.password is None
            and u.path == "/postgres" and not u.fragment and set(q) == {"host", "port", "sslmode"}
            and all(len(values) == 1 for values in q.values())
            and re.fullmatch(r"/tmp/laiai-relay-test\.[A-Za-z0-9]+", q["host"][0])
            and q["sslmode"] == ["disable"] and q["port"][0].isdigit()
            and 0 < int(q["port"][0]) <= 65535, "dedicated LAIAI_PG_TEST_DSN Unix socket required")
    env = {k: os.environ[k] for k in ("PATH", "HOME", "TMPDIR", "LANG", "GOPATH", "GOCACHE",
                                      "GOMODCACHE", "GOROOT", "CGO_ENABLED", "CC", "CXX",
                                      "DEVELOPER_DIR", "SDKROOT") if k in os.environ}
    env.update(LAIAI_PG_TEST_DSN=dsn, LAIAI_TEST_PLUGIN_HOSTS=str(folder), GOMAXPROCS="2",
               GIN_MODE="release", GOWORK=str(ROOT / "go.work"), GOPROXY="off", GOTOOLCHAIN="local")
    return env


def observations(events):
    """test2json may split a long log line across consecutive output events."""
    result = []
    stream = iter(events)
    for e in stream:
        if e["Action"] in {"run", "pass", "fail", "skip"}:
            result.append(e)
        elif MARKER in e.get("Output", ""):
            text = e["Output"]
            while not text.endswith("\n"):
                tail = next(stream, None)
                require(tail and e["Action"] == tail["Action"] == "output" and
                        e["Package"] == tail["Package"] == PACKAGE and e["Test"] == tail.get("Test") and
                        tail.get("Output") and MARKER not in tail["Output"] and len(text) < 8192,
                        "incomplete or misattributed Go observation")
                text += tail["Output"]
            require(text.count("\n") == 1 and len(text) <= 8192, "unexpected multiline observation")
            result.append({**e, "Output": text})
    return result


def collect(vectors, clip, enabled=False):
    with tempfile.TemporaryDirectory() as tmp:
        tmp = Path(tmp)
        (tmp / "vectors.json").write_bytes(workload.encode(vectors))
        (tmp / "clip.mp4").write_bytes(clip)
        env = test_env(tmp)
        if enabled:
            env["LAIAI_TEST_PLUGIN_PROFILE"] = "enabled"
            (tmp / "second.mp4").write_bytes(configured.second_clip(clip))
            (tmp / "bindings.json").write_bytes(workload.encode(configured.bindings(vectors)))
        proc = subprocess.run(GO, cwd=ROOT, env=env, stdout=subprocess.PIPE, timeout=360)
    events = [decode(line) for line in proc.stdout.splitlines()]
    if proc.returncode:
        failed = sorted({e.get("Test") or e.get("ImportPath") or e.get("Package")
                         for e in events if e["Action"] in {"fail", "build-fail"}})
        raise ValueError(f"targeted Go test failed {failed}")
    # Do not archive incidental output from PostgreSQL, Gin or the compiler.
    return observations(events)


def rejection_controls(vectors, ref, events, clip, enabled=False):
    """Corrupt the current run in memory, before any archive digest is considered."""
    def refuse(reason, altered):
        try:
            analyze(vectors, ref, altered, clip, enabled)
        except ValueError:
            return
        raise ValueError(f"reader accepted {reason}")

    refuse("missing package verdict", events[:-1])
    refuse("skipped package", events[:-1] + [{**events[-1], "Action": "skip"}])
    index = {}
    for i, event in enumerate(events):
        if event["Action"] == "output":
            row = decode(event["Output"].split(MARKER)[1])
            index[row["id"], row["case"]] = (i, row)
    video = "sora/openai_video/create/POST/json"
    mutations = [
        (video, "unauthorized", dict(captured=1)),
        (video, "probe", dict(id="xai/openai_video/create/POST/json")),
        (video, "probe", dict(wire="1" * 64)),
        (video, "probe", dict(task="queued")),
        (video, "probe", dict(actions=["POST /v1/videos"])),
        ("sora/openai_video/content/GET/none", "probe", dict(sha="1" * 64)),
        ("doubao/openai_image/generate/POST/json", "probe", dict(actions=[])),
        ("alibaba/openai_responses/create/POST/stream", "probe", dict(http=200, result="accepted")),
    ]
    if enabled:
        stream = "google/openai_responses/create/POST/stream"
        reply = index[stream, "probe"][1]["reply"]
        vidu = "vidu/openai_responses/retrieve/GET/none"
        media = index[vidu, "probe"][1]["reply"]
        image = "alibaba/openai_image/edit/POST/json"
        observation = index[image, "probe"][1]
        fetch, item = observation["image_fetch"], observation["reply"]
        uploaded = configured.IMAGE_BYTES
        echo = {**fetch, "bytes": len(uploaded), "sha": workload.sha(uploaded)}
        mutations.extend([
            (image, "probe", dict(sha=echo["sha"], image_fetch=echo)),
            (image, "probe", dict(reply={**item, "item_fields": ["b64_json", "url"]})),
            (image, "probe", dict(reply={**item, "output": "image_url"})),
            (image, "probe", dict(image_fetch={**fetch, "headers": ["Authorization"]})),
            (image, "probe", dict(image_fetch={**fetch, "bytes": fetch["bytes"] + 1})),
            (image, "probe", dict(image_fetch={**fetch, "sha": "1" * 64})),
            (image, "probe", dict(sha="1" * 64)),
            (image, "probe", dict(actions=observation["actions"][:-1])),
            (vidu, "probe", dict(reply={**media, "media_hashes": media["media_hashes"][::-1]})),
            ("xai/openai_responses/retrieve/GET/none", "other_key", dict(http=200)),
            (stream, "probe", dict(reply={**reply, "events": reply["events"][:-1]})),
            (stream, "probe", dict(reply={**reply, "vendor": "vertex"})),
            ("vidu/openai_responses/retrieve/GET/none", "probe", dict(actions=["GET /@id/1"])),
            ("sunoapi/openai_responses/create/POST/sync", "probe", dict(sha="")),
            ("doubao/openai_image/edit/POST/multipart", "probe", dict(shape={})),
        ])
    else:
        mutations.append(("xai/openai_video/create/POST/json", "native_setup",
                          dict(http=422, result="rejected", actions=[], captured=0, task="", wire="")))
    for key, scenario, changes in mutations:
        i, original = index[key, scenario]
        altered = events.copy()
        altered[i] = {**events[i], "Output": MARKER + json.dumps({**original, **changes})}
        refuse(f"{key}/{scenario} changed {list(changes)}", altered)
    return len(mutations) + 2


def execute(repository, out, verify, ffmpeg, enabled=False):
    def version(*args):
        return subprocess.check_output(args, cwd=ROOT, text=True, timeout=10).strip()

    vectors = expand(inventory())
    ref = reference(repository, vectors, enabled)
    for v in vectors:
        v["target"] = ref[v["id"]].get("target", "")
    clip = workload.make_clip(ffmpeg)
    if enabled:
        configured.check_second_clip(clip, ffmpeg)
    if verify:
        events = [decode(line) for line in (out / "events.jsonl").read_bytes().splitlines()]
        previous = decode((out / "summary.json").read_bytes())
        origin = {k: previous[k] for k in ("candidate", "dirty", "go", "node")}
        require(re.fullmatch("[0-9a-f]{40}", origin["candidate"]) and type(origin["dirty"]) is bool,
                "invalid candidate provenance")
    else:
        require(not out.exists(), "write to a new directory")
        origin = dict(candidate=version("git", "rev-parse", "HEAD"),
                      dirty=bool(version("git", "status", "--porcelain")),
                      go=version("go", "version"), node=version("node", "--version"))
        events = collect(vectors, clip, enabled)
        require(origin["candidate"] == version("git", "rev-parse", "HEAD") and
                origin["dirty"] == bool(version("git", "status", "--porcelain")), "candidate changed during test")
    files, counts = analyze(vectors, ref, events, clip, enabled)
    counts["rejected_mutations"] = rejection_controls(vectors, ref, events, clip, enabled)
    if enabled:
        counts["second_clip_sha256"] = workload.sha(configured.second_clip(clip))
        files["bindings.json"] = workload.encode(configured.bindings(vectors)) + b"\n"
    files.update({"events.jsonl": b"".join(workload.encode(e) + b"\n" for e in events),
                  "reference.json": workload.encode(ref) + b"\n",
                  "vectors.json": workload.encode(vectors) + b"\n",
                  "host-protocols.tsv": (HERE / "host-protocols.tsv").read_bytes()})
    summary = dict(**origin, **counts, reference=PIN, scope="plugin-hooks-vs-loopback-gin", command=GO,
                   clip_sha256=workload.sha(clip), clip_bytes=len(clip),
                   files={name: workload.sha(data) for name, data in files.items()})
    files["summary.json"] = workload.encode(summary) + b"\n"
    if verify:
        require({p.name for p in out.iterdir()} == set(files), "unexpected archive contents")
        for name, data in files.items():
            require((out / name).read_bytes() == data, f"{name} differs from recomputed evidence")
    else:
        out.mkdir(parents=True, mode=0o700)
        for name, data in files.items():
            (out / name).write_bytes(data)
    print(json.dumps(counts, ensure_ascii=False))


if __name__ == "__main__":
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument("--new-api", required=True, type=Path)
    p.add_argument("--out", required=True, type=Path)
    p.add_argument("--verify", action="store_true")
    p.add_argument("--profile", choices=("baseline", "enabled"), default="baseline")
    p.add_argument("--ffmpeg", default=shutil.which("ffmpeg"), type=Path)
    args = p.parse_args()
    try:
        require(args.ffmpeg, "ffmpeg is required to generate and decode the clip")
        execute(args.new_api, args.out, args.verify, args.ffmpeg, args.profile == "enabled")
    except (ValueError, KeyError, TypeError, OSError, subprocess.SubprocessError) as exc:
        raise SystemExit(f"unverified: {exc}")
