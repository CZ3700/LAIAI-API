"""One client and one isolated origin for all configured video profiles."""

import http.client
from dataclasses import asdict

import probe
import video_wire as wire
import workload as w

CASES = ("unauthorized", "unsupported", "rejected", "json", "multipart", "failed", "expired", "lost")
DIRECT = CASES[2:]
REJECT = w.encode(dict(error=dict(code="invalid_argument", message="invalid input")))


def job_id(name, case):
    return "job-" + w.sha(w.encode([name, case]))[:24]


def pending_receipt(headers, body):
    if headers.get("retry-after") != "5":
        return False
    try:
        data = w.parse(body)
    except (ValueError, UnicodeError):
        return False
    return isinstance(data, dict) and data.get("reason_code") == "acceptance_unknown"


def scenario(name, case, origin):
    events = wire.exchanges(name, job_id(name, case), origin, failed=case == "failed")
    return events[:1] if case in ("lost", "rejected") else events


def outcome(case, role):
    if role == "submit":
        return {"lost": 0, "rejected": 400}.get(case, 200)
    return 410 if case == "expired" and role == "file" else 200


def witness(name, case, role, code, normalized, matches, method):
    return dict(
        role=role,
        method=method,
        job=probe.task_hash(job_id(name, case)),
        http=code,
        accepted=role == "submit" and code in (0, 200),
        matches=matches,
        size=len(normalized),
        reply=w.sha(normalized),
    )


def matches_request(name, spec, method, headers, body):
    if headers.get("Cookie") or headers.get("X-Api-Key") or headers.get("Range"):
        return False
    if method != spec.method and not (spec.role == "file" and method == "HEAD"):
        return False
    if spec.role == "submit":
        return wire.accepts(name, headers.get("Content-Type", ""), body)
    if not spec.body:
        return not body
    try:
        return w.parse(body) == w.parse(spec.body)
    except (ValueError, UnicodeError):
        return False


class VideoOrigin(probe.Origin):
    def __init__(self, name, clip):
        super().__init__(clip)
        self.name = name
        self.accepted = set()

    def handle_wire(self, method, path, headers, body):
        with self.lock:
            w.require(self.active is not None, "out-of-window video request")
            case, _ = self.active
            specs = scenario(self.name, case, self.url)
            spec = next((e for e in specs if e.path == path), None)
            code, reply, mime, matches = 404, REJECT, w.JSON, False
            role = "unknown"
            if spec:
                role = spec.role
                if headers.get_all("Authorization", []) != ([spec.auth] if spec.auth else []):
                    code = 401
                elif role != "submit" and case not in self.accepted:
                    code = 404
                elif not matches_request(self.name, spec, method, headers, body):
                    code = 400
                else:
                    matches = True
                    code = outcome(case, role)
                    if role == "submit" and code in (0, 200):
                        self.accepted.add(case)
                    if code == 0:
                        reply = b""
                    elif code == 200 and role == "file":
                        reply, mime = self.clip, "video/mp4"
                    elif code == 200:
                        reply = spec.reply
            # Normalize only the dynamic port in JSON replies. File evidence
            # always describes the unmodified bytes, also for HEAD metadata.
            normalized = reply.replace(self.url.encode(), b"@origin") if mime == w.JSON else reply
            self.events.append(witness(self.name, case, role, code, normalized, matches, method))
            return code, mime, reply, {}


def origin(name, clip):
    return probe.origin(clip, lambda data: VideoOrigin(name, data))


def exchange(target, method, path, body, mime, auth, extra=None):
    headers = dict(extra or {})
    if auth:
        headers["Authorization"] = auth
    if mime:
        headers["Content-Type"] = mime
    conn = http.client.HTTPConnection("127.0.0.1", w.port(target), timeout=15)
    try:
        conn.request(method, path, body or None, headers)
        response = conn.getresponse()
        payload = response.read(w.LIMIT + 1)
        w.require(len(payload) <= w.LIMIT, "oversized video response")
        return response.status, {k.lower(): v for k, v in response.getheaders()}, payload
    except (http.client.RemoteDisconnected, ConnectionResetError):
        return 0, {}, b""
    finally:
        conn.close()


def direct(server):
    data = {}
    for case in DIRECT:
        with server.capture(case, "control") as calls:
            for spec in scenario(server.name, case, server.url):
                mime, body = w.JSON if spec.body else "", spec.body
                if spec.role == "submit" and case == "multipart" and server.name == "sora":
                    mime, body = w.form(wire.canonical_submit("sora"), [])
                code, headers, payload = exchange(server.url, spec.method, spec.path, body, mime, spec.auth)
                w.require(code == outcome(case, spec.role), "bad direct status")
                if code:
                    file = spec.role == "file" and code == 200
                    expected = server.clip if file else spec.reply if code == 200 else REJECT
                    w.require(
                        payload == expected and headers["content-type"] == ("video/mp4" if file else w.JSON),
                        "bad direct response",
                    )
                else:
                    w.require(not payload, "lost receipt unexpectedly received")
            data[case] = calls
    return data


def check_direct(name, data, media):
    w.require(data.keys() == set(DIRECT), "missing or unexpected direct control")
    for case in DIRECT:
        expected = []
        for spec in scenario(name, case, "@origin"):
            code = outcome(case, spec.role)
            payload = b"" if not code else spec.reply if code == 200 else REJECT
            record = witness(name, case, spec.role, code, payload, True, spec.method)
            if spec.role == "file" and code == 200:
                record.update(reply=media["clip"], size=media["size"])
            expected.append(record)
        w.require(w.encode(data[case]) == w.encode(expected), "inconsistent video origin observations")


def steps(case):
    w.require(case in CASES, "unregistered workflow")
    if case in ("unauthorized", "unsupported", "rejected", "lost"):
        return ["submit"]
    base = ["submit", "poll", "read"]
    if case == "json":
        base += ["anon_read", "anon_file", "denied_read", "denied_file", "head"]
    return base + ["file"]


def request(name, case, step):
    if step == "submit":
        model = "unregistered-g2-video" if case == "unsupported" else wire.PROFILES[name].model
        body = dict(model=model, prompt=wire.PROMPT)
        mime, data = w.form(body, []) if case == "multipart" else (w.JSON, w.encode(body))
        return w.Request("POST", "/v1/videos", mime, data)
    if step == "poll":
        return w.Request("NATIVE", "")
    path = "/v1/videos/{id}" + ("/content" if step == "head" or step.endswith("file") else "")
    return w.Request("HEAD" if step == "head" else "GET", path)


def principal(case, step):
    if case == "unauthorized" or step.startswith("anon_"):
        return "none"
    if step == "poll":
        return "worker"
    return "peer" if step.startswith("denied_") else "owner"


def step_hash(name, case, step):
    req = asdict(request(name, case, step))
    req["body"] = w.sha(req["body"])
    return w.sha(w.encode([name, case, step, principal(case, step), req]))


def registration():
    return w.sha(
        w.encode(
            {
                name: {
                    "profile": asdict(profile),
                    "plan": {case: [step_hash(name, case, step) for step in steps(case)] for case in CASES},
                }
                for name, profile in wire.PROFILES.items()
            }
        )
    )


def exercise(name, server, gateway):
    data = {}
    roles = {"owner": gateway.tokens[0], "peer": gateway.tokens[1], "none": ""}
    for case in CASES:
        data[case] = []
        public = ""
        for step in steps(case):
            req = request(name, case, step)
            reply = None
            with server.capture(case, step) as calls:
                if step == "poll":
                    gateway.control("poll")
                elif step == "submit" or public:
                    token = roles[principal(case, step)]
                    path = req.path.format(id=public)
                    code, headers, body = exchange(
                        gateway.url, req.method, path, req.body, req.mime, "Bearer " + token if token else ""
                    )
                    reply, identity = probe.project("video.ok", code, headers, body, wire.PROFILES[name].model)
                    reply["redirect"] = "location" in headers
                    reply["pending"] = pending_receipt(headers, body)
                    reply["exposed"] = any(
                        value.encode() in body for value in (server.url, w.UPSTREAM, *gateway.tokens)
                    )
                    if step == "submit":
                        public = identity
                observed = gateway.control("sample")
            data[case].append(
                dict(
                    step=step,
                    step_sha=step_hash(name, case, step),
                    client=reply,
                    origin=calls,
                    gateway=observed,
                )
            )
    return data
