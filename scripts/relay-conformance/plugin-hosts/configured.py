"""Independent reader for explicitly authorized plugin host samples."""
import base64
import re
import subprocess

from workload import encode, require, sha

PNG = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAAAAAA6fptVAAAACklEQVR4nGOoBwAAgQCA05RTSgAAAABJRU5ErkJggg=="
IMAGE_BYTES = base64.b64decode(PNG, validate=True)
IMAGE_DATA = "data:image/png;base64," + PNG
# A second valid PNG prevents an edit that merely echoes the upload from passing.
EDIT_BYTES = base64.b64decode(
    "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+ip1sAAAAASUVORK5CYII=",
    validate=True,
)


def second_clip(clip):
    # An ISO BMFF free-space box makes the second object distinguishable
    # without changing the encoded pictures or introducing another input.
    return clip + b"\x00\x00\x00\x10freeordinal2"


def check_second_clip(clip, ffmpeg):
    cmd = [ffmpeg, "-nostdin", "-v", "error", "-xerror", "-threads", "1", "-protocol_whitelist", "pipe",
           "-i", "pipe:0", "-map", "0:v:0", "-threads", "1", "-f", "framemd5", "pipe:1"]
    def frames(data):
        return subprocess.run(cmd, input=data, check=True, timeout=20, stdout=subprocess.PIPE,
                              env={"PATH": "/usr/bin:/bin", "LANG": "C"}).stdout
    require(frames(second_clip(clip)) == frames(clip), "second MP4 failed decode control")


def check_media(plugin, observed, hashes):
    expected = hashes if plugin == "vidu" else hashes[:1]
    require(observed == expected, "missing, mismatched or reordered artifact bytes")


def materialize(obj):
    """Resolve the pinned plugin's deferred multipart data URL for the supplied file."""
    if isinstance(obj, list):
        return [materialize(item) for item in obj]
    if not isinstance(obj, dict):
        return obj
    if "__fileRef" not in obj:
        return {name: materialize(item) for name, item in obj.items()}
    require(set(obj) == {"__fileRef", "encoding", "maxBytes", "mimeType"}
            and obj["__fileRef"] == "upload" and obj["encoding"] == "dataUrl"
            and obj["mimeType"] == "image/png" and type(obj["maxBytes"]) is int
            and obj["maxBytes"] >= len(IMAGE_BYTES), "unresolved or invalid file reference")
    return IMAGE_DATA


def restore(shape, model):
    if isinstance(shape, list):
        return [restore(item, model) for item in shape]
    if isinstance(shape, dict):
        return {name: restore(item, model) for name, item in shape.items()}
    if isinstance(shape, str):
        return {"@text": "a sunset", "@model": model, "@png": IMAGE_DATA}.get(shape, shape)
    return shape


# These are provider-specific optional settings, not prescribed candidate
# values. Prompt, references, model selection and operation remain mandatory.
VIDEO_OPTIONS = {
    "alibaba": {"parameters.duration", "parameters.prompt_extend", "parameters.size", "parameters.resolution"},
    "doubao": {"resolution", "execution_expires_after"},
    "google": {"parameters.numberOfVideos", "parameters.sampleCount", "parameters.durationSeconds"},
    "vertex-ai": {"parameters.sampleCount", "parameters.durationSeconds"},
    "hailuo": {"duration", "resolution"},
    "jimeng": {"frames"},
    "kling": {"model", "duration", "mode"},
    "sora": {"seconds", "size"},
    "vidu": {"duration", "resolution"},
    "xai": {"duration", "resolution"},
    "sunoapi": set(),
}


def describe_difference(v, expected, submitted):
    """Only measured settings and the precise single-image form can differ."""
    plugin = v["plugin"]
    changes = []
    options = VIDEO_OPTIONS[plugin]
    if v["protocol"] == "openai_image":
        options = {"size"} if plugin == "doubao" else set()
        if plugin == "doubao" and v["operation"] == "edit" and expected.get("image") != submitted.get("image"):
            pair = expected.get("image"), submitted.get("image")
            require(pair in (([IMAGE_DATA], IMAGE_DATA), (IMAGE_DATA, [IMAGE_DATA])), "wrong single image")
            direction = "数组→字符串" if type(pair[0]) is list else "字符串→数组"
            changes.append("单图" + direction + "，PNG 字节相同")
            submitted = {**submitted, "image": expected["image"]}

    def option(name, obj):
        if name not in obj:
            return "无"
        value = obj[name]
        if name == "model":
            valid = value == v["model"]
        elif name in {"sampleCount", "numberOfVideos"}:
            valid = type(value) is int and value == 1
        elif name == "prompt_extend":
            valid = type(value) is bool
        elif name == "mode":
            valid = value in ("std", "pro")
        elif name in {"size", "resolution"}:
            valid = type(value) is str and re.fullmatch(r"[0-9]{1,7}([pPkK]|[x*][0-9]{1,7})", value)
        else:
            valid = type(value) in {str, int} and re.fullmatch(r"[1-9][0-9]{0,6}", str(value))
        require(valid, f"invalid setting {name}")
        return str(value)

    def compare(left, right, prefix=""):
        for name in sorted(left.keys() | right.keys()):
            key = prefix + name
            if name in left and name in right and encode(left[name]) == encode(right[name]):
                continue
            if key == "parameters" and isinstance(left.get(name), dict) and isinstance(right.get(name), dict):
                compare(left[name], right[name], key + ".")
                continue
            require(key in options, f"changed submit semantics at {key}")
            changes.append(f"{key} {option(name, left)}→{option(name, right)}")

    compare(expected, submitted)
    return "，".join(changes) or "相同"


def submitted_body(v, row, descriptor):
    expected = materialize(descriptor["wire"])
    observed = restore(row.get("shape"), v["model"])
    require(isinstance(observed, dict) and sha(encode(observed)) == row["wire"], f"wrong wire digest {v['id']}")
    difference = describe_difference(v, expected, observed)
    return sha(encode(expected)), difference



def bindings(vectors):
    """One exact startup rule set per schema, including colliding Google models."""
    targets = {}
    for v in vectors:
        if v["method"] != "POST":
            continue
        protocol = v["protocol"]
        operation = protocol.removeprefix("openai_")
        if protocol == "openai_image":
            operation += "_" + v["operation"]
        models = targets.setdefault(v["plugin"], {})
        models.setdefault(v["model"], set()).add(operation)
    return {plugin: [dict(vendor=plugin, model=model, operations=sorted(ops))
                     for model, ops in models.items()] for plugin, models in targets.items()}



SSE = [
    "response.created", "response.in_progress", "response.output_item.added",
    "response.content_part.added", "response.output_text.delta", "response.output_text.done",
    "response.content_part.done", "response.output_item.done", "response.completed",
]
REPLY_KEYS = {"media_hashes", "root_fields", "item_fields", "part_fields", "metadata_fields", "object", "status", "vendor",
              "artifact_mode", "output", "artifacts", "events", "background"}


def valid_stream(events):
    return (type(events) is list and len(events) >= len(SSE)
            and events[:4] == SSE[:4] and events[-4:] == SSE[-4:]
            and all(name == "response.output_text.delta" for name in events[4:-4]))


def field_diff(reference, observed):
    require(type(observed) is list and all(type(k) is str for k in observed)
            and len(set(observed)) == len(observed), "malformed public fields")
    changes = ["少 " + key for key in sorted(set(reference) - set(observed))]
    changes += ["多 " + key for key in sorted(set(observed) - set(reference))]
    return "，".join(changes)


def schema(value):
    if isinstance(value, dict):
        return {k: schema(v) for k, v in value.items()}
    if isinstance(value, list):
        return [schema(v) for v in value]
    return type(value).__name__


def delivery_actions(v, query):
    """Actual artifact bytes are read after the completed public response."""
    plugin = v["plugin"]
    method = "GET" if v["protocol"] == "openai_responses" else v["method"]
    if plugin == "sunoapi":
        return []
    if plugin == "vertex-ai":
        return [query]
    if plugin == "google":
        return ["GET /v1beta/files/@id:download?alt=media"]
    if plugin == "sora":
        return [method + " /v1/videos/@id/content"]
    if plugin == "vidu" and v["protocol"] == "openai_responses":
        return ["GET /@id/1", "GET /@id/2"]
    return [method + " /@id/1"]


def expected_actions(v, ref, query):
    result = []
    if v["method"] == "POST":
        if v["plugin"] == "vertex-ai" and v["variant"] == "stream":
            result.append("POST /token")  # first use of the isolated service account
        result.append("POST " + ref["target"])
        if v["protocol"] == "openai_image":
            return result + ["GET /frame.png"]
        result.append(ref["query"])
        if v["plugin"] == "hailuo":
            result.append("GET /v1/files/retrieve?file_id=file-@id")
    if v["operation"] == "content" or v["protocol"] == "openai_responses" and v["variant"] != "background":
        result.extend(delivery_actions(v, query))
    return result


def check_response(v, row, ref, hashes):
    reply = row["reply"]
    render = ref["render"]
    expected_vendor = render["metadata"]["vendor"]
    expected_mode = render["metadata"].get("artifact_mode", "")
    require((reply["object"], reply["vendor"], reply["artifact_mode"], reply["background"]) ==
            ("response", expected_vendor, expected_mode, v["variant"] == "background" or v["method"] == "GET")
            and row["result"] == "media_response", "wrong response owner or mode")
    require({"id", "object", "created_at", "model", "background", "metadata", "status", "output"} <=
            set(reply["root_fields"]) and {"vendor"} <= set(reply["metadata_fields"]), "incomplete response")
    if v["variant"] == "stream":
        require(valid_stream(reply["events"]), "incomplete stream")
    else:
        require(reply["events"] is None, "unexpected stream")
    if v["variant"] == "background":
        require(reply["status"] in {"queued", "in_progress"} and not reply["output"]
                and not reply["artifacts"] and not row["sha"] and reply["item_fields"] is None,
                "premature or unbound background result")
        return "返回原密钥可查的后台回执", "仅受理，终态见 GET", "待按回执查询"
    require(reply["status"] == "completed" and "completed_at" in reply["root_fields"]
            and {"type", "id", "role", "status", "content"} <= set(reply["item_fields"])
            and {"type", "text", "annotations"} <= set(reply["part_fields"]), "missing terminal message")
    item = render["output"][0]
    part = item["content"][0]
    fields = []
    for kind, left, right in [("metadata", render["metadata"], reply["metadata_fields"]),
                              ("message", item, reply["item_fields"]),
                              ("output_text", part, reply["part_fields"])]:
        change = field_diff(left, right)
        if change:
            fields.append(kind + " " + change)
    if ref["output"] == "text":
        require(reply["output"] == "text" and reply["artifacts"] == 0
                and row["sha"] == sha(part["text"].encode()), "wrong authorized text")
        delivered, rendering = "授权文本摘要相同", "文本相同"
    else:
        check_media(v["plugin"], reply["media_hashes"], hashes)
        count = len(reply["media_hashes"])
        require(reply["output"] in {"artifact", "native_videos"} and reply["artifacts"] == count
                and row["sha"] == hashes[0], "incorrect response video count or bytes")
        delivered = "两个路径分别取回匹配的 MP4" if count == 2 else "已从受控路径取回匹配的 MP4"
        if ref["output"] == "native_videos":
            rendering = "参考为原生取件提示，候选返回鉴权路径"
        else:
            require('<video controls src="/video/control"></video>' == part["text"], "unrecognized video rendering")
            rendering = f"参考为单个 video 标签，候选返回 {count} 个鉴权路径"
    return delivered, "；".join(fields) or "相同", rendering


def check_image(row, ref, operation):
    """Both the origin write and the client's decoded bytes must be the original PNG."""
    reply = row["reply"]
    fetch = row["image_fetch"]
    require(EDIT_BYTES != IMAGE_BYTES and operation in {"generate", "edit"}, "ambiguous image fixture")
    expected = EDIT_BYTES if operation == "edit" else IMAGE_BYTES
    digest = sha(expected)
    require(fetch.keys() == {"headers", "bytes", "sha"} and type(fetch["bytes"]) is int
            and fetch["bytes"] == len(expected) and fetch["sha"] == digest,
            "missing or changed gateway image download")
    headers = fetch["headers"]
    require(type(headers) is list and all(h in ("Accept-Encoding", "User-Agent") for h in headers)
            and headers == sorted(set(headers)), "unexpected image download headers")
    require((row["result"], row["sha"], reply["artifacts"], reply["output"]) ==
            ("image", digest, 1, "image_b64_json") and reply["item_fields"] == ["b64_json"]
            and reply["root_fields"] == ["created", "data"], "expected inline PNG without URL")
    render = ref["render"]
    require(ref["output"] == "image_url" and render["data"] == [{"url": "http://127.0.0.1/frame.png"}],
            "unexpected reference image projection")
    root = field_diff(render, reply["root_fields"])
    entry = field_diff(render["data"][0], reply["item_fields"])
    note = f"网关无凭证下载 {fetch['bytes']} 字节，客户端解码 PNG 后逐字节相同"
    return note, "；".join(filter(None, (root, entry))), "参考为图片 URL，候选仅返回 b64_json"


def check_public(v, row, ref, hashes, length):
    reply = row.get("reply")
    if v["operation"] == "content":
        download = v["method"] == "GET"
        require((row["result"], row["sha"]) == (("bytes", hashes[0]) if download else ("headers", ""))
                and (row["length"] == length or v["plugin"] in {"vertex-ai", "google"} and row["length"] == -1),
                "wrong video identity or length")
        note = "取回匹配的 MP4" if download else "媒体头正确且无正文"
        if row["length"] == -1:
            note += "，未声明长度"
        return note, "二进制", "不适用"
    require(reply.keys() == REPLY_KEYS and type(reply["artifacts"]) is int
            and type(reply["background"]) is bool, "bad client record")
    if reply["output"] not in {"artifact", "native_videos"}:
        require(reply["media_hashes"] is None, "unexpected media receipts")
    if v["protocol"] == "openai_responses":
        return check_response(v, row, ref, hashes)
    require(reply["events"] is None and not reply["background"], "unexpected response mode")
    if v["protocol"] == "openai_image":
        return check_image(row, ref, v["operation"])
    fields = {"id", "object", "model", "created_at", "status", "progress"}
    status = "queued"
    if v["operation"] == "retrieve":
        fields.add("completed_at")
        status = "completed"
        require("result_url" in reply["root_fields"], "missing controlled result URL")
    require((row["result"], row["sha"], reply["object"], reply["status"]) == ("video", "", "video", status)
            and fields <= set(reply["root_fields"]) and "task_id" not in reply["root_fields"],
            "legacy or incomplete hosted video")
    return "标准 video 对象，终态与产物已核验", field_diff(fields, reply["root_fields"]) or "相同", status


def judge(v, row, ref, query, hashes, length):
    """Fail closed. Dispatch and delivery must hold before any difference is classified."""
    key = v["id"]
    mime = "application/json"
    if v["variant"] == "stream":
        mime = "text/event-stream"
    if v["operation"] == "content":
        mime = "video/mp4"
    task = "" if v["protocol"] == "openai_image" else "succeeded"
    require((row["http"], row["captured"], row["released"], row["task"], row["refusal"], row["mime"]) ==
            (200, int(v["method"] == "POST"), 0, task, "", mime), f"incorrect status or settlement {key}")
    require(row["actions"] == expected_actions(v, ref, query), f"wrong submit, poll or delivery {key}")
    delivered, field_changes, rendering = check_public(v, row, ref, hashes, length)
    expected, diff, shape, raw = "", "无请求体", "不适用", "不适用"
    if v["method"] == "POST":
        expected, diff = submitted_body(v, row, ref)
        observed = restore(row["shape"], v["model"])
        shape = "相同" if schema(observed) == schema(materialize(ref["wire"])) else "不同"
        require(re.fullmatch("[0-9a-f]{64}", row["raw_sha"]), "invalid observed body digest")
        raw = "相同" if row["raw_sha"] == expected else "不同"
    else:
        require(row["wire"] == "", f"unexpected submit body {key}")
    extra = {"参考轮询": ref.get("query", ""), "请求结构": shape, "候选原始摘要": row.get("raw_sha", ""),
             "原始字节与规范参考 JSON": raw, "响应字段差异": field_changes,
             "输出呈现": rendering, "取件或回执": delivered}
    return delivered, expected, diff, extra
