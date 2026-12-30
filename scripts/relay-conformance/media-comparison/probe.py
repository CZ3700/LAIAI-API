"""A loopback origin, the same wire client for every arm, and safe projections."""
import base64
from contextlib import contextmanager
import http.client
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
import re
import socket
from threading import Lock, Thread
import time

import workload as w


def steps(case, direct=False):
    family, fault = case.split(".")
    sequence = ["submit"]
    if family != "video" or fault in w.BAD:
        return sequence
    if fault in ("idempotent", "unkeyed", "lost"):
        sequence.append("repeat")
    if fault == "idempotent":
        sequence.append("conflict")
    if fault == "ok":
        sequence += ["read_queued", "poll_running", "read_running"]
    sequence += ["poll", "read_final"]
    if fault == "ok":
        sequence += ["denied_status", "denied_file"]
    if fault == "seek":
        sequence += ["head", "range"]
    if fault == "unkeyed":
        sequence.append("read_second")
    if fault == "remix":
        sequence += ["remix", "poll_remix", "read_remix"]
    if fault != "lost":
        sequence.append("file")
    if direct:
        return [s for s in sequence if not s.startswith(("read_", "denied_"))]
    return sequence


def step_hash(case, step):
    req = w.request(case, step)
    return w.sha(w.encode([case, step, req.method, req.path, req.mime, w.sha(req.body),
                           bool(req.key), req.interval]))


def workload_hash():
    return w.sha(w.encode([step_hash(case, step) for case in w.CASES for step in steps(case)]))


def task_hash(task_id):
    return w.sha(task_id.encode()) if task_id else ""


def video(task_id, state):
    item = dict(id=task_id, model="sora-2", object="video", created_at=1710000000,
                status=state, seconds="4", size="1280x720", progress=0)
    if state in ("failed", "cancelled"):
        item["error"] = dict(code="generation_failed", message="synthetic task ended without media")
    if state == "in_progress":
        item["progress"] = 50
    if state == "completed":
        item.update(progress=100, completed_at=1710000004)
    return w.encode(item)


def rejection():
    return w.encode({"error": {"type": "invalid_request_error", "code": "fixture_rejection",
                                "message": "synthetic upstream rejection"}})


def sync_reply(family, fault):
    if fault == "business":
        return w.JSON, rejection()
    if family == "speech":
        return "audio/wav", {"empty": b"", "invalid": b"RIFFbad"}.get(fault, w.WAVE)
    if family == "transcribe":
        return w.JSON, w.encode({"text": w.TEXT})
    payloads = {"empty": [], "invalid": [b"not-an-image"], "partial": w.IMAGES[:1]}.get(fault, w.IMAGES)
    return w.JSON, w.encode({"created": 1710000000, "data": [
        {"b64_json": base64.b64encode(item).decode()} for item in payloads]})


def operation(method, path):
    for family, route in w.PATHS.items():
        if path == route and method == "POST":
            return family, ""
    match = re.fullmatch(r"/v1/videos/([A-Za-z0-9_-]+)(/content|/remix)?", path)
    if match:
        op = {("GET", None): "poll", ("GET", "/content"): "file", ("HEAD", "/content"): "head",
              ("POST", "/remix"): "remix"}.get((method, match[2]), "other")
        return op, match[1]
    return "other", ""


class Origin(ThreadingHTTPServer):
    """No information about the gateway or its result is passed to the origin."""
    def __init__(self, clip):
        super().__init__(("127.0.0.1", 0), Handler)
        self.url = "http://127.0.0.1:%d" % self.server_port
        self.lock = Lock()
        self.clip = clip
        self.tasks = {}
        self.active = None
        self.events = []
        self.failed = False

    def handle_error(self, request, client_address):
        self.failed = True  # never print headers or bodies in an exception

    @contextmanager
    def capture(self, case, step):
        with self.lock:
            w.require(self.active is None and not self.failed, "origin failed before step")
            self.active = case, step
            self.events = []
        try:
            yield self.events
        finally:
            with self.lock:
                self.active = None
                w.require(not self.failed, "unexpected origin activity")

    def handle_wire(self, method, path, headers, body):
        with self.lock:
            w.require(self.active is not None, "out-of-window request")
            case, step = self.active
            family, fault = case.split(".")
            req = w.request(case, step)
            op, ref = operation(method, path)
            mismatches = w.validate_body(req, headers.get("Content-Type", ""), body)
            auth = headers.get_all("Authorization", [])
            authorized = auth == ["Bearer " + w.UPSTREAM]
            if not authorized and not (fault == "unauthorized" and not auth):
                mismatches.append("auth")
            expected_op, _ = operation(req.method, req.path.format(id="expected"))
            if op != expected_op or method != req.method:
                mismatches.append("route")
            if headers.get("Range", "") != req.interval:
                mismatches.append("range")
            task = self.tasks.get(ref)
            if ref and (not task or task["case"] != case):
                mismatches.append("binding")
            event = dict(op=op, parent=task_hash(ref), id="", accepted=False, state="", mismatch=mismatches)
            code, mime, reply, extra = 200, w.JSON, b"", {}
            if not authorized:
                code, reply = 401, rejection()
            elif fault == "unsupported" or op == "other" or ref and not task:
                code, reply = 404, rejection()
            elif fault == "rejected":
                code, reply = 400, rejection()
            elif op in ("video", "remix"):
                remote = f"video_mock_{len(self.tasks)+1:04}"
                first = not any(t["case"] == case for t in self.tasks.values())
                self.tasks[remote] = dict(case=case, state="queued")
                event.update(id=task_hash(remote), accepted=True)
                if first and fault == "lost":
                    code = 0  # accepted, connection closes before status line
                else:
                    event["state"] = "queued"
                    reply = video(remote, "queued")
            elif op == "poll":
                state = fault if fault in ("cancelled", "failed") else "completed"
                if fault == "ok" and task["state"] == "queued":
                    state = "in_progress"
                task["state"] = state
                event["state"] = state
                reply = video(ref, state)
            elif op in ("file", "head"):
                if task["state"] != "completed":
                    code, reply = 409, rejection()
                else:
                    mime = "video/mp4"
                    extra = {"Accept-Ranges": "bytes", "ETag": '"fixture-video"'}
                    if fault == "invalid":
                        reply = rejection()
                    elif headers.get("Range") == w.INTERVAL:
                        code, reply = 206, self.clip[100:200]
                        extra["Content-Range"] = f"bytes 100-199/{len(self.clip)}"
                    else:
                        reply = self.clip
            else:
                mime, reply = sync_reply(family, fault)
            event.update(http=code, mime=mime if code else "", size=len(reply), sha=w.sha(reply))
            self.events.append(event)
            return code, mime, reply, extra


class Handler(BaseHTTPRequestHandler):
    def log_message(self, *args):
        pass

    def read_body(self):
        if self.headers.get("Transfer-Encoding", "").lower() == "chunked":
            body = bytearray()
            while True:
                n = int(self.rfile.readline(80).split(b";")[0], 16)
                w.require(0 <= n <= w.LIMIT - len(body), "invalid chunk")
                body += self.rfile.read(n)
                w.require(self.rfile.read(2) == b"\r\n", "invalid chunk framing")
                if not n:
                    return bytes(body)
        size = int(self.headers.get("Content-Length", 0))
        w.require(0 <= size <= w.LIMIT, "oversized upstream request")
        return self.rfile.read(size)

    def respond(self):
        self.connection.settimeout(5)
        code, mime, reply, extra = self.server.handle_wire(
            self.command, self.path, self.headers, self.read_body())
        if not code:
            self.close_connection = True
            self.connection.shutdown(socket.SHUT_RDWR)
            return
        self.send_response(code)
        self.send_header("Content-Type", mime)
        self.send_header("Content-Length", str(len(reply)))
        for k, v in extra.items():
            self.send_header(k, v)
        self.end_headers()
        if self.command != "HEAD":
            self.wfile.write(reply)

    do_GET = do_POST = do_HEAD = do_DELETE = respond


@contextmanager
def origin(clip, factory=Origin):
    with factory(clip) as server:
        thread = Thread(target=server.serve_forever, args=(0.02,), daemon=True)
        thread.start()
        try:
            yield server
        finally:
            server.shutdown()
            thread.join()
            w.require(not server.failed, "origin handler failed")


STATES = {"queued": "queued", "submitted": "queued", "pending": "queued",
          "in_progress": "running", "running": "running", "processing": "running",
          "completed": "completed", "succeeded": "completed", "failed": "failed",
          "cancelled": "cancelled", "canceled": "cancelled"}


def project(case, code, headers, body, model="sora-2"):
    data = {}
    if body.startswith((b"{", b" ", b"\r", b"\n", b"\t")):
        try:
            parsed = w.parse(body)
            if isinstance(parsed, dict):
                data = parsed
        except ValueError:
            pass
    raw_id = data.get("id") or data.get("task_id")
    public = raw_id if isinstance(raw_id, str) and re.fullmatch(r"[A-Za-z0-9_-]{1,128}", raw_id) else ""
    phase = data.get("phase")
    mime = headers.get("content-type", "").split(";")[0].strip().lower()
    interval = headers.get("content-range", "")
    length = headers.get("content-length", "")
    out = dict(http=code, size=len(body), sha=w.sha(body), id=task_hash(public),
               mime=mime if mime in (w.JSON, "audio/wav", "audio/x-wav", "video/mp4",
                                     "application/octet-stream", "text/plain", "") else "other",
               interval=interval if re.fullmatch(r"bytes \d+-\d+/\d+", interval) else "",
               length=int(length) if re.fullmatch(r"\d{1,10}", length) else None,
               error=bool(data.get("error") or (code >= 400 and (data.get("message") or data.get("code")))),
               state=STATES.get(str(data.get("status")), ""),
               phase=phase if phase in ("confirming", "bound", "running", "terminal", "cancel_pending") else "",
               model_ok=data.get("model") == model, text_ok=data.get("text") == w.TEXT,
               images=[], has_data=bool(data.get("data") or data.get("text") or data.get("result_url")))
    if case.startswith(("image.", "edit.")) and isinstance(data.get("data"), list):
        out["images"] = w.image_hashes(data["data"])
    return out, public


def send(target, token, case, step, ref=""):
    req = w.request(case, step)
    headers = {}
    if token:
        headers["Authorization"] = "Bearer " + token
    if req.mime:
        headers["Content-Type"] = req.mime
    if req.key:
        headers["Idempotency-Key"] = req.key
    if req.interval:
        headers["Range"] = req.interval
    conn = http.client.HTTPConnection("127.0.0.1", w.port(target), timeout=15)
    try:
        conn.request(req.method, req.path.format(id=ref), req.body or None, headers)
        resp = conn.getresponse()
        body = resp.read(w.LIMIT + 1)
        w.require(len(body) <= w.LIMIT, "oversized reply")
        return project(case, resp.status, {k.lower(): v for k, v in resp.getheaders()}, body)
    except (http.client.RemoteDisconnected, ConnectionResetError):
        return project(case, 0, {}, b"")
    finally:
        conn.close()


def exercise(server, gateway=None):
    direct = gateway is None
    target, tokens = (server.url, (w.UPSTREAM,)) if direct else (gateway.url, gateway.tokens)
    out = {}
    for case in w.CASES:
        out[case] = []
        primary = second = child = ""
        for step in steps(case, direct):
            req = w.request(case, step)
            bound = primary
            if step in ("read_remix", "poll_remix") or step == "file" and case == "video.remix":
                bound = child
            elif step == "read_second":
                bound = second
            token = tokens[0]
            if case.endswith(".unauthorized"):
                token = ""
            elif step.startswith("denied_"):
                token = tokens[1]
            result, observed = None, None
            with server.capture(case, step) as calls:
                if step in w.POLL and not direct:
                    if step == "poll" and case == "video.ok":
                        time.sleep(2.7)  # same interval, covers both products' second-poll cooldown
                    gateway.control("poll")
                elif "{id}" not in req.path or bound:
                    result, identity = send(target, token, case, step, bound)
                    if step == "submit":
                        primary = identity
                    elif step == "repeat":
                        second = identity
                        primary = primary or second
                    elif step == "remix":
                        child = identity
                if not direct:
                    observed = gateway.control("sample")
            out[case].append(dict(step=step, step_sha=step_hash(case, step), client=result,
                                  origin=calls, gateway=observed))
    return out
