"""Run two native task operations through pinned, loopback-only media gateways."""
import argparse
import http.client
import json
from pathlib import Path
import platform
import re
import subprocess
import sys
import tempfile

HERE = Path(__file__).resolve().parent
MEDIA = HERE.parent / "media-comparison"
sys.path.insert(0, str(MEDIA))
import run as media  # noqa: E402
import probe  # noqa: E402
import workload as w  # noqa: E402

build = media.build
ACTIONS = {"MUSIC": "default", "LYRICS": "configured"}
PRODUCTS = ("laiai", "new_api")
CHECKS = ("no_identity", "invalid_action", "submit", "initial", "batch_initial", "private",
          "private_batch", "final", "batch_final", "contents", "recorded", "lost_receipt",
          "replay", "no_extra_dispatch", "confirmed_binding", "wire", "clean")
COUNTS = {"posts": 3, "poll_ids": 2, "lost_posts": 1, "lost_tasks": 1, "replay_tasks": 1,
          "first_status": 202, "replay_status": 202}
ORIGIN_KEY = "synthetic-media-origin"
MARKER = "test-marker"


def task_id(value):
    return type(value) is str and re.fullmatch(r"[A-Za-z0-9_-]{1,128}", value) is not None


def hidden(status, obj, local, batch):
    if local.encode() in w.encode(obj):
        return False
    if batch and status == 200:
        return obj.get("code") == "success" and obj.get("data") == []
    return status in (403, 404) and obj.get("data") is None


def matches(obj, states, batch):
    data = obj.get("data") if batch else [obj.get("data")]
    if obj.get("code") != "success" or type(data) is not list or len(data) != len(states):
        return False
    seen = set()
    for task in data:
        if type(task) is not dict or task.get("platform") != "sunoapi":
            return False
        token, status = task.get("task_id"), task.get("status")
        if not task_id(token) or token in seen or token not in states:
            return False
        seen.add(token)
        if status in ("NOT_START", "QUEUED"):
            status = "SUBMITTED"
        if status != states[token]:
            return False
    return True


def pending(status, obj, retry):
    return (status == 202 and obj.get("code") == "pending" and task_id(obj.get("data"))
            and obj.get("phase") == "confirming" and retry == "5")


def blank():
    return {**dict.fromkeys(CHECKS, False), **dict.fromkeys(COUNTS, 0)}


def verdict(row):
    w.require(type(row) is dict and row.keys() == blank().keys(), "invalid check list")
    w.require(all(type(row[field]) is bool for field in CHECKS), "check flags required")
    w.require(all(type(row[k]) is int and row[k] >= 0 for k in COUNTS), "invalid count")
    w.require(all(100 <= row[k] <= 599 for k in ("first_status", "replay_status")), "invalid status")
    if not all(row[k] for k in CHECKS) or any(row[k] != value for k, value in COUNTS.items()):
        return "diff"
    return "pending"  # The third receipt was lost. Do not score it as delivered.


def expected(action):
    return {"gpt_description_prompt" if action == "MUSIC" else "prompt": MARKER}


def accepted(action, local):
    if action == "LYRICS":
        return {"text": MARKER, "title": "test"}
    # Placeholder metadata only. These URLs do not serve any media.
    return [{"id": f"asset-{i}", "audio_url": f"https://example.invalid/{local}-{i}.bin"} for i in (1, 2)]


def contents(action, obj):
    task = obj.get("data")
    body = task.get("data") if type(task) is dict else None
    if action == "LYRICS":
        if isinstance(body, list) and len(body) == 1:
            body = body[0]
        return type(body) is dict and body.get("text") == MARKER
    if type(body) is not list or len(body) != 2 or not all(type(item) is dict for item in body):
        return False
    urls = [item.get("audio_url") for item in body]
    return all(type(url) is str and url for url in urls) and urls[0] != urls[1]


class Origin(probe.Origin):
    def __init__(self, action):
        super().__init__(action)
        self.action = action
        self.posts = []
        self.polled = []
        self.wire = True
        self.phase = "blocked"

    def handle_wire(self, method, path, headers, raw):
        with self.lock:
            if method != "POST" or headers.get("Authorization") != "Bearer " + ORIGIN_KEY:
                self.wire = False
            try:
                body = w.parse(raw)
            except (ValueError, UnicodeError):
                body = {}
                self.wire = False
            if path == "/suno/submit/" + self.action:
                self.posts.append(self.phase)
                want = dict(expected(self.action), make_instrumental=False)
                if self.action == "MUSIC":
                    want["mv"] = "chirp-v3-0"
                if w.encode(body) != w.encode(want):
                    self.wire = False
                remote = "job-" + str(len(self.posts))
                self.tasks[remote] = self.phase
                if self.phase == "lost":
                    return 0, "", b"", {}
                result = {"code": "success", "message": "ok", "data": remote}
            elif path == "/suno/fetch":
                ids = body.get("ids") if type(body) is dict else None
                if (self.phase != "poll" or type(ids) is not list or not ids or
                        any(not task_id(k) or k not in self.tasks for k in ids)):
                    self.wire = False
                    return 400, "application/json", b"{}", {}
                self.polled.extend(ids)
                rows = []
                for remote in reversed(ids):
                    success = self.tasks[remote] == "success"
                    rows.append(dict(task_id=remote, action=self.action, status="SUCCESS" if success else "FAILURE",
                                     progress="100%", fail_reason="" if success else "synthetic",
                                     data=accepted(self.action, remote) if success else []))
                result = {"code": "success", "data": rows}
            else:
                self.wire = False
                return 404, "application/json", b"{}", {}
            return 200, "application/json", w.encode(result), {}


def exchange(gateway, row, path, body=None, user=0, idempotency=None):
    conn = http.client.HTTPConnection("127.0.0.1", w.port(gateway.url), timeout=10)
    headers = {"Content-Type": "application/json"}
    if user is not None:
        headers["Authorization"] = "Bearer " + gateway.tokens[user]
    if idempotency is not None:
        headers["Idempotency-Key"] = idempotency
    try:
        conn.request("GET" if body is None else "POST", path, None if body is None else w.encode(body), headers)
        resp = conn.getresponse()
        raw = resp.read(w.LIMIT + 1)
        w.require(len(raw) <= w.LIMIT, "oversized response")
        if any(value.encode() in raw for value in (*gateway.tokens, ORIGIN_KEY)):
            row["clean"] = False
        try:
            obj = w.parse(raw)
        except (UnicodeError, ValueError):
            obj = {}
            if resp.status < 400:
                row["clean"] = False
        return resp.status, obj if type(obj) is dict else {}, resp.getheader("Retry-After")
    finally:
        conn.close()


def run_profile(gateway, origin):
    row = blank()
    row["clean"] = True
    action = origin.action
    payload = expected(action)
    path = "/suno/submit/" + action
    status, _, _ = exchange(gateway, row, path, payload, None)
    row["no_identity"] = status in (401, 403) and not origin.posts
    status, _, _ = exchange(gateway, row, "/suno/submit/unknown", payload)
    row["invalid_action"] = status in (400, 404, 422) and not origin.posts
    ids = []
    for state in ("success", "failure"):
        origin.phase = state
        status, obj, _ = exchange(gateway, row, path if state == "success" else path.lower(), payload)
        if status == 200 and obj.get("code") == "success" and obj.get("message") == "ok" and task_id(obj.get("data")):
            ids.append(obj["data"])
    origin.phase = "read"
    row["submit"] = len(set(ids)) == 2 and origin.posts == ["success", "failure"]
    if row["submit"]:
        first, second = ids
        batch, single = "/suno/fetch", "/suno/fetch/" + first
        status, obj, _ = exchange(gateway, row, single)
        row["initial"] = status == 200 and matches(obj, {first: "SUBMITTED"}, False)
        status, obj, _ = exchange(gateway, row, batch, {"ids": ids})
        row["batch_initial"] = status == 200 and matches(obj, dict.fromkeys(ids, "SUBMITTED"), True)
        status, obj, _ = exchange(gateway, row, single, user=1)
        row["private"] = hidden(status, obj, first, False)
        status, obj, _ = exchange(gateway, row, batch, {"ids": ids}, 1)
        row["private_batch"] = all(hidden(status, obj, token, True) for token in ids)
        origin.phase = "poll"
        gateway.control("poll")
        origin.phase = "read"
        status, obj, _ = exchange(gateway, row, single)
        row["final"] = status == 200 and matches(obj, {first: "SUCCESS"}, False)
        row["contents"] = row["final"] and contents(action, obj)
        status, obj, _ = exchange(gateway, row, batch, {"ids": [second, first]})
        row["batch_final"] = status == 200 and matches(obj, {first: "SUCCESS", second: "FAILURE"}, True)
    snap = gateway.control("sample")
    w.require(not snap["overloaded"], "native resource guard active")
    tasks = snap["tasks"]
    row["recorded"] = len(tasks) == 2 and all(t["owner"] and t["driver"] for t in tasks)
    row["confirmed_binding"] = row["submit"] and row["recorded"] and all(
        (t["id"], t["remote"], t["state"]) == (w.sha(k.encode()), w.sha(f"job-{i+1}".encode()), state)
        for i, (t, k, state) in enumerate(zip(tasks, ids, ("completed", "failed"))))
    origin.phase = "lost"
    idem = "suno-fixture-lost-" + action.lower()
    status, obj, retry = exchange(gateway, row, path, payload, idempotency=idem)
    sample = gateway.control("sample")
    w.require(not sample["overloaded"], "native resource guard active")
    row["first_status"] = status
    row["lost_tasks"] = len(sample["tasks"]) - len(tasks)
    row["lost_receipt"] = (pending(status, obj, retry) and len(sample["tasks"]) == 3 and
                           sample["tasks"][-1]["id"] == w.sha(obj["data"].encode()) and
                           sample["tasks"][-1]["owner"] and sample["tasks"][-1]["driver"] and
                           sample["tasks"][-1]["phase"] == "confirming")
    status, again, retry = exchange(gateway, row, path, payload, idempotency=idem)
    repeated = gateway.control("sample")
    w.require(not repeated["overloaded"], "native resource guard active")
    row["replay_status"] = status
    row["replay_tasks"] = len(repeated["tasks"]) - len(tasks)
    row["replay"] = (pending(status, again, retry) and again.get("data") == obj.get("data")
                     and row["lost_receipt"] and repeated["tasks"] == sample["tasks"])
    gateway.finish()
    with origin.lock:
        w.require(not origin.failed, "upstream fixture failed")
        row.update(posts=len(origin.posts), lost_posts=origin.posts.count("lost"),
                   poll_ids=len(origin.polled), wire=origin.wire,
                   no_extra_dispatch=origin.posts == ["success", "failure", "lost"] and
                   sorted(origin.polled) == ["job-1", "job-2"])
    verdict(row)
    return row


def replace_once(source, marker, text):
    w.require(source.count(marker) == 1, "shared media test fixture changed")
    return source.replace(marker, text)


def build_binary(folder, checkout, product):
    # Reuse the pinned media rigs, process controls and their SQL observations.
    # Only test setup changes. The New API plugin itself is the embedded one.
    path, package = media.overlay(folder, checkout, product)
    mapping = w.parse(path.read_bytes())
    for name, source in mapping["Replace"].items():
        w.require(name.endswith("_test.go") and not Path(name).exists(), "unexpected test overlay")
        code = Path(source).read_text()
        if name.endswith("observer_test.go"):
            code = replace_once(code,
                                'return videoBinding{55, "sora", "sora-2", "/v1"}, ""',
                                '''model := "suno_music"
        if profile == "configured" {model = "suno_lyrics"}
        return videoBinding{36, "suno", model, ""}, "sunoapi"''')
        elif product == "laiai":
            code = replace_once(code, "NewWithServer(db, Options{",
                                'NewWithServer(db, Options{VendorIngress: VendorIngress{"sunoapi":true},')
            code = replace_once(code, 'if f.plugin != "" {\n\t\t\trules,',
                                'if f.plugin == "sunoapi" {grants = []mediaEntry{}} else if f.plugin != "" {\n\t\t\trules,')
        dest = folder / (product + "-" + Path(name).name)
        dest.write_text(code)
        mapping["Replace"][name] = str(dest)
    build.write_json(path, mapping)
    binary = folder / (product + ".test")
    cmd = ["go", "test", "-c", "-p=1", "-mod=readonly", "-tags=sonic", "-buildvcs=false",
           "-overlay=" + str(path), "-o", binary, package]
    if platform.system() == "Darwin":
        rule = f"(version 1)(allow default)(deny network*)(deny file-write* (subpath {json.dumps(str(checkout))}))"
        cmd[:0] = ["/usr/bin/sandbox-exec", "-p", rule]
    subprocess.run(cmd, cwd=checkout, check=True, env=media.BUILD_ENV, timeout=480)
    return binary


def declaration(candidate):
    return {"schema": 2, "candidate": candidate, "reference": build.NEW, "counts": COUNTS,
            "actions": list(ACTIONS), "checks": list(CHECKS), "go": build.TOOLCHAIN,
            "harness": media.harness_digest(), "suite": build.digest(Path(__file__))}


def table(bundle):
    w.require(bundle.keys() == {"plan", "binary", "results"}, "invalid observation set")
    plan = bundle["plan"]
    w.require(re.fullmatch("[0-9a-f]{40}", plan["candidate"]) and
              w.encode(declaration(plan["candidate"])) == w.encode(plan), "bad plan")
    w.require(set(bundle["results"]) == set(PRODUCTS) == set(bundle["binary"]), "missing arm")
    lines = ["action\tcheck\t" + "\t".join(PRODUCTS)]
    totals = {}
    for product in PRODUCTS:
        w.require(re.fullmatch("[a-f0-9]{64}", bundle["binary"][product]), "invalid binary digest")
        values = bundle["results"][product]
        w.require(set(values) == set(ACTIONS), "incomplete actions")
        totals[product] = {}
        for key, row in values.items():
            totals[product][key] = {"state": verdict(row), "failed": [f for f in CHECKS if not row[f]]
                                    + [f for f in COUNTS if row[f] != COUNTS[f]]}
    for action in ACTIONS:
        for field in list(CHECKS) + list(COUNTS):
            lines.append("\t".join([action, field] + [str(bundle["results"][p][action][field]) for p in PRODUCTS]))
    return dict(summary=totals, sha256=w.sha(w.encode(bundle))), ("\n".join(lines) + "\n").encode()


def capture(args, out):
    media.ROOT = args.candidate.resolve()
    w.require(build.run("go", "env", "GOVERSION") == build.TOOLCHAIN, "wrong toolchain")
    sources = {"laiai": media.ROOT, "new_api": args.new_api.resolve()}
    plan = declaration(build.revision(media.ROOT, "candidate"))
    build.write_json(out / "plan.json", plan)
    results, digests = {}, {}
    with tempfile.TemporaryDirectory(prefix="g2-task-native-", dir="/tmp") as temp:
        for product, checkout in sources.items():
            key = "reference" if product == "new_api" else "candidate"
            w.require(build.revision(checkout, product if product == "new_api" else key) == plan[key], "revision")
            binary = build_binary(Path(temp), checkout, product)
            digests[product] = build.digest(binary)
            results[product] = {}
            for action, label in ACTIONS.items():
                print(product, action, flush=True)
                with probe.origin(action, Origin) as origin, media.isolated_arm(args, binary, label, origin.url) as g:
                    w.require(g.settings["driver"] in ("suno", "sunoapi") and
                              g.settings["model"] == "suno_" + action.lower() and g.settings["code"] == 36,
                              "bad binding")
                    row = run_profile(g, origin)
                    results[product][action] = row
                    print(verdict(row), [k for k in CHECKS if not row[k]], row["posts"], row["poll_ids"], flush=True)
            w.require(build.revision(checkout, product if product == "new_api" else key) == plan[key], "revision changed")
    bundle = dict(plan=plan, binary=digests, results=results)
    report, matrix = table(bundle)
    build.write_json(out / "evidence.json", bundle)
    build.write_json(out / "summary.json", report)
    (out / "matrix.tsv").write_bytes(matrix)


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("output", type=Path)
    for option in ("new-api", "candidate", "pg-bin", "redis"):
        parser.add_argument("--" + option, type=Path)
    args = parser.parse_args()
    out = args.output.resolve()
    paths = (args.new_api, args.candidate, args.pg_bin, args.redis)
    if any(paths):
        w.require(all(paths), "supply both trees and both local database tools")
        args.pg_bin, args.redis = args.pg_bin.resolve(), args.redis.resolve()
        out.mkdir(parents=True, exist_ok=False)
        capture(args, out)
    w.require({p.name for p in out.iterdir()} == {"summary.json", "evidence.json", "matrix.tsv", "plan.json"},
              "missing or unexpected files")
    bundle = w.parse((out / "evidence.json").read_bytes())
    report, matrix = table(bundle)
    w.require(w.encode(bundle["plan"]) == w.encode(w.parse((out / "plan.json").read_bytes())) and
              (out / "matrix.tsv").read_bytes() == matrix and
              w.encode(report) == w.encode(w.parse((out / "summary.json").read_bytes())), "inconsistent evidence")
    print(json.dumps(report, sort_keys=True))


if __name__ == "__main__":
    main()
