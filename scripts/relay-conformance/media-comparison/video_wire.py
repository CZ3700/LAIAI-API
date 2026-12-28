"""Pinned video generation profiles and the provider-side wire contracts.

The fixture is blind to the gateway. A storage read is independent of a
channel-authenticated API call, including when they use the same test port.
"""

from dataclasses import dataclass

import workload as w

PROMPT = "a sunset"


@dataclass(frozen=True)
class Profile:
    code: int
    provider: str
    model: str
    base: str
    create: str
    poll: str

    def binding(self):
        return dict(code=self.code, provider=self.provider, model=self.model, base=self.base)


PROFILES = {
    "alibaba": Profile(
        17,
        "dashscope",
        "wan2.6-t2v",
        "",
        "/api/v1/services/aigc/video-generation/video-synthesis",
        "/api/v1/tasks/@id",
    ),
    "hailuo": Profile(
        35, "hailuo", "MiniMax-Hailuo-2.3", "", "/v1/video_generation", "/v1/query/video_generation?task_id=@id"
    ),
    "xai": Profile(48, "xai_video", "grok-imagine-video", "/v1", "/v1/videos/generations", "/v1/videos/@id"),
    "kling": Profile(50, "kling", "kling-v2-6", "", "/v1/videos/text2video", "/v1/videos/text2video/@id"),
    "jimeng": Profile(
        51,
        "jimeng_gateway",
        "jimeng_vgfm_t2v_l20",
        "",
        "/jimeng/api/common/v3/submit_task_v2",
        "/jimeng/api/common/v3/get_result_v2",
    ),
    "vidu": Profile(52, "vidu", "viduq2", "", "/ent/v2/text2video", "/ent/v2/tasks/@id/creations"),
    "doubao": Profile(
        54,
        "volcengine",
        "doubao-seedance-1-0-pro-250528",
        "/api/v3",
        "/api/v3/contents/generations/tasks",
        "/api/v3/contents/generations/tasks/@id",
    ),
    "sora": Profile(55, "sora", "sora-2", "/v1", "/v1/videos", "/v1/videos/@id"),
}


def canonical_submit(name):
    model = PROFILES[name].model
    if name == "alibaba":
        return dict(model=model, input=dict(prompt=PROMPT))
    if name == "doubao":
        return dict(model=model, content=[dict(type="text", text=PROMPT)])
    if name == "jimeng":
        return dict(req_key=model, prompt=PROMPT)
    if name == "kling":
        return dict(model_name=model, prompt=PROMPT)
    return dict(model=model, prompt=PROMPT)


def accepts(name, mime, body):
    expected = canonical_submit(name)
    try:
        kind = mime.partition(";")[0].strip().lower()
        if kind == w.JSON:
            doc = w.parse(body)
        elif kind == "multipart/form-data" and name == "sora":
            form = w.parse_form(mime, body)
            if form["files"]:
                return False
            doc = form["fields"]
        else:
            return False
        if not isinstance(doc, dict) or any(doc.get(k) != v for k, v in expected.items()):
            return False
        # Allow provider defaults for size, duration, etc. Alternate prompt
        # fields must never replace or augment the requested single text.
        fields = {"messages", "input", "prompt", "content", "model_name", "model", "req_key"}
        if name == "kling" and doc.get("model") == expected["model_name"]:
            fields.remove("model")
        return not ((fields - expected.keys()) & doc.keys())
    except (ValueError, UnicodeError):
        return False


@dataclass(frozen=True)
class Exchange:
    role: str
    method: str
    path: str
    auth: str
    body: bytes = b""
    reply: bytes = b""


def responses(name, job, url):
    if name == "alibaba":
        return (
            dict(output=dict(task_id=job, task_status="PENDING")),
            dict(
                output=dict(task_id=job, task_status="SUCCEEDED", video_url=url),
                usage=dict(duration=5, SR=1080),
            ),
        )
    if name == "hailuo":
        return (
            dict(task_id=job, base_resp=dict(status_code=0)),
            dict(task_id=job, status="Success", file_id="file-" + job, base_resp=dict(status_code=0)),
        )
    if name == "xai":
        return (
            dict(request_id=job),
            dict(
                request_id=job,
                status="done",
                video=dict(respect_moderation=True, url=url, duration=5.5),
                usage=dict(cost_in_usd_ticks=9007199254740993),
            ),
        )
    if name == "kling":
        return (
            dict(code=0, data=dict(task_id=job, task_status="submitted")),
            dict(
                code=0,
                data=dict(
                    task_id=job, task_status="succeed", task_result=dict(videos=[dict(url=url, duration="5")])
                ),
            ),
        )
    if name == "jimeng":
        return (
            dict(code=10000, message="Success", data=dict(task_id=job)),
            dict(code=10000, data=dict(task_id=job, status="done", video_url=url)),
        )
    if name == "vidu":
        return (
            dict(task_id=job, state="created"),
            dict(task_id=job, state="success", creations=[dict(url=url, duration=8)]),
        )
    if name == "doubao":
        return (
            dict(id=job, status="queued"),
            dict(id=job, status="succeeded", duration=8.5, content=dict(video_url=url)),
        )
    if name == "sora":
        return dict(id=job, status="queued"), dict(id=job, status="completed", seconds="4", size="720x1280")
    raise ValueError("unknown submission dialect")


def failure(name, job):
    return {
        "alibaba": dict(
            output=dict(task_id=job, task_status="FAILED", code="InvalidParameter", message="invalid")
        ),
        "hailuo": dict(task_id=job, status="Fail", base_resp=dict(status_code=0)),
        "xai": dict(request_id=job, status="failed", error=dict(message="invalid")),
        "kling": dict(code=0, data=dict(task_id=job, task_status="failed", task_status_msg="invalid")),
        "jimeng": dict(code=10000, data=dict(task_id=job, status="failed")),
        "vidu": dict(task_id=job, state="failed", err_code="invalid_input", creations=[]),
        "doubao": dict(id=job, status="failed", error=dict(code="InvalidParameter", message="invalid")),
        "sora": dict(id=job, status="failed", error=dict(code="invalid_input", message="invalid")),
    }[name]


def exchanges(name, job, origin, failed=False):
    p = PROFILES[name]
    auth = ("Token " if name == "vidu" else "Bearer ") + w.UPSTREAM
    file = "/v1/videos/" + job + "/content" if name == "sora" else "/" + job + "/1"
    ack, done = responses(name, job, origin + file)
    if failed:
        done = failure(name, job)
    query = w.encode(dict(req_key=p.model, task_id=job)) if name == "jimeng" else b""
    out = [
        Exchange("submit", "POST", p.create, auth, w.encode(canonical_submit(name)), w.encode(ack)),
        Exchange("poll", "POST" if query else "GET", p.poll.replace("@id", job), auth, query, w.encode(done)),
    ]
    if failed:
        return out
    if name == "hailuo":
        path = "/v1/files/retrieve?file_id=file-" + job
        data = dict(file=dict(file_id="file-" + job, download_url=origin + file), base_resp=dict(status_code=0))
        out.append(Exchange("resolve", "GET", path, auth, reply=w.encode(data)))
    out.append(Exchange("file", "GET", file, auth if name == "sora" else ""))
    return out
