#!/usr/bin/env python3
"""Replay declared task models against the local gateway and synthetic upstreams."""
import argparse
from collections import Counter
import csv
import hashlib
import io
import json
import os
from pathlib import Path
import re
import subprocess
import sys
from urllib.parse import parse_qs, urlsplit

ROOT = Path(__file__).resolve().parents[3]
PACKAGE = "github.com/laiai/laiai-next/core/internal/server"
TEST = "TestE05ModelDeclarations"
PIN = "0143253591179419b6a1a374ee8e350018dd6c66"
SHA = "9f8b20db6c1040b148cb74d2141a056d49841a89bdb6da2cd785b747456ac256"
OMNI = {"gemini-omni-1.1-flash-preview", "gemini-omni-1.2-flash", "gemini-omni-flash-preview"}
GAP = "需 Vertex v1beta1 /interactions 异步视频和 background=true。现有 Veo 仅接受 veo-*，同步交互不接后台任务。"
COMMAND = ["go", "test", "-p", "1", "-tags=sonic", "-race", "-count=1", "-timeout=5m",
           "-json", "-run", f"^{TEST}$", "./core/internal/server"]


def sha(data):
    return hashlib.sha256(data).hexdigest()


def parse(data):
    def unique(pairs):
        obj = dict(pairs)
        if len(obj) != len(pairs):
            raise ValueError("duplicate JSON field")
        return obj

    return json.loads(data, object_pairs_hook=unique)


def inventory(folder):
    meta = parse((folder / "manifest.json").read_bytes())
    data = (folder / "models.tsv").read_bytes()
    if (meta["reference"] != PIN or meta["dirty"] is not False or not re.fullmatch("[0-9a-f]{40}", meta["candidate"])
            or meta["files"]["models.tsv"] != SHA or sha(data) != SHA):
        raise ValueError("use the pinned clean E05 inventory")
    cases = [(r["插件"], r["模型"]) for r in csv.DictReader(io.StringIO(data.decode()), delimiter="\t")]
    if len(set(cases)) != 121 or len(cases) != 121:
        raise ValueError("need exactly 121 distinct plugin/model declarations")
    return meta["candidate"], cases


def expected(plugin, model):
    """Independent checks for the public operation, model selector and physical service."""
    if plugin == "vertex-ai" and model in OMNI:
        return None
    provider, selector, value, product, polls = plugin, "model", model, "video", 1
    target = None
    if plugin == "alibaba":
        provider = "dashscope"
        if model.startswith(("qwen-", "z-image", "wan2.7-image", "wan2.6-image", "wan2.6-t2i")):
            service, product, polls = "multimodal-generation/generation", "image", 0
        elif model in {"wan2.5-i2i-preview", "wanx2.1-imageedit"}:
            service, product = "image2image/image-synthesis", "image"
        elif "-t2i-" in model:
            service, product = "text2image/image-synthesis", "image"
        elif model in {"wan2.2-kf2v-flash", "wan2.2-s2v"}:
            service = "image2video/video-synthesis"
        else:
            service = "video-generation/video-synthesis"
        path = "/api/v1/services/aigc/" + service
    elif plugin == "doubao":
        provider = "volcengine"
        path = "/api/v3/contents/generations/tasks"
        if model.startswith("doubao-seedream-"):
            path, product, polls = "/api/v3/images/generations", "image", 0
    elif plugin in ("google", "vertex-ai"):
        selector = "path"
        suffix = f"models/{model}:predictLongRunning"
        if plugin == "google":
            provider, path = "veo", "/v1beta/" + suffix
        else:
            provider, path = "vertex", "/v1/projects/-/locations/global/publishers/google/" + suffix
            target = "/v1/projects/lab-vertex/locations/us-east5/publishers/google/" + suffix
    elif plugin == "hailuo":
        path = "/v1/video_generation"
        if model.startswith("MiniMax-H3"):
            provider, path = "minimax_video", "/v2/video_generation"
    elif plugin == "jimeng":
        provider, path, selector = "jimeng_gateway", "/api/common/v3/submit_task_v2", "req_key"
        target = "/jimeng" + path
    elif plugin == "kling":
        if model == "kling-4.0":
            provider, path, selector = "kling_video", "/text-to-video/kling-4.0", "path"
        else:
            path, selector = "/v1/videos/text2video", "model_name"
    elif plugin == "sora":
        path = "/v1/videos"
    elif plugin == "sunoapi":
        provider, selector, value = "suno", "action", model.split("_")[1].upper()
        path, product = "/suno/submit/" + value, "audio" if value == "MUSIC" else "text"
    elif plugin == "vidu":
        if model in {"viduq3", "viduq3-ad", "viduq3-mix", "viduq3-drama"}:
            op = "reference2video"
        elif model == "viduq2-pro-fast":
            op = "start-end2video"
        elif model in {"vidu1.5", "viduq1", "viduq2", "viduq3-pro", "viduq3-turbo"}:
            op = "text2video"
        else:
            op = "img2video"
        path = "/ent/v2/" + op
    elif plugin == "xai":
        provider, path = "xai_video", "/v1/videos/generations"
    else:
        raise ValueError(f"unknown plugin {plugin}")
    public = path if plugin in {"sunoapi", "sora"} else "/" + plugin + path
    return dict(plugin=plugin, model=model, provider=provider, ingress=public, upstream=target or path,
                selector=selector, value=value, product=product, missing=401, denied=403,
                http=202 if plugin == "sora" else 200, submits=1, polls=polls, captures=1,
                attempts=1, delivery="available" if polls else "delivered")


def report(cases, binding, events):
    # A serial test has one legal order. Even a complete-looking set of model
    # rows cannot compensate for a skipped, interrupted or failed subtest.
    stream = iter(events)

    def take(action, test, marker=None, want=None):
        event = next(stream, {})
        if not isinstance(event, dict) or not isinstance(event.get("Output", ""), str):
            raise ValueError("invalid Go test event")
        if (event.get("Package"), event.get("Action"), event.get("Test", "")) != (PACKAGE, action, test):
            raise ValueError(f"expected {action} {test or PACKAGE}")
        if marker is None:
            return
        _, seen, payload = event.get("Output", "").partition(f" {marker} ")
        if not seen:
            raise ValueError(f"missing {marker} for {test}")
        actual = parse(payload)
        if actual != want or any(type(actual[k]) is not type(v) for k, v in want.items()):
            raise ValueError(f"incorrect {marker} for {test}")
        return {key: actual[key] for key in want}

    take("run", TEST)
    take("output", TEST, "BINDING", binding)
    rows = []
    for plugin, model in cases:
        want = expected(plugin, model)
        if want is None:
            rows.append(dict(plugin=plugin, model=model, status="未测", live="未测", reason=GAP))
            continue
        name = f"{TEST}/{plugin}/{model}"
        take("run", name)
        observed = take("output", name, "MODEL", want)
        take("pass", name)
        rows.append(dict(**observed, status="合成回放通过", live="未测", reason=""))
    take("pass", TEST)
    take("pass", "")
    for _ in stream:
        raise ValueError("trailing events")
    return rows


def local_env():
    dsn = urlsplit(os.environ.get("LAIAI_PG_TEST_DSN", ""))
    options = parse_qs(dsn.query, keep_blank_values=True)
    hosts = options.get("host", [dsn.hostname or ""])
    if (dsn.scheme not in ("postgres", "postgresql") or dsn.fragment or len(hosts) != 1 or "," in hosts[0]
            or (dsn.hostname and "host" in options) or options.keys() & {"search_path", "hostaddr", "options", "service"}
            or not (hosts[0].startswith("/") or hosts[0] in ("localhost", "::1", "127.0.0.1"))):
        raise ValueError("need a disposable local LAIAI_PG_TEST_DSN without search_path")
    toolchain = ("HOME", "PATH", "TMPDIR", "GOPATH", "GOCACHE", "GOMODCACHE",
                 "SDKROOT", "DEVELOPER_DIR", "CC", "CXX")
    env = {key: os.environ[key] for key in toolchain if key in os.environ}
    env.update(LAIAI_PG_TEST_DSN=os.environ["LAIAI_PG_TEST_DSN"], GIN_MODE="release",
               GOWORK=str(ROOT / "go.work"), GOMAXPROCS="2", GOPROXY="off", GOTOOLCHAIN="local")
    return env


def revision():
    def git(*args):
        return subprocess.check_output(["git", *args], cwd=ROOT, text=True).strip()

    if git("status", "--porcelain"):
        raise ValueError("run from a clean checkout")
    return git("rev-parse", "HEAD")


def evidence(cases, inventory_candidate, binding, events):
    rows = report(cases, binding, (parse(line) for line in events.splitlines()))
    dst = io.StringIO()
    writer = csv.DictWriter(dst, fieldnames=rows[0].keys(), delimiter="\t", lineterminator="\n")
    writer.writeheader()
    writer.writerows(rows)
    files = {"events.jsonl": events, "models.tsv": dst.getvalue().encode()}
    tested = [r for r in rows if r["status"] == "合成回放通过"]
    summary = dict(scope="synthetic-loopback-gin", **binding, inventory_candidate=inventory_candidate,
                   command=COMMAND, declarations=len(rows), synthetic_passed=len(tested), live_tested=0,
                   untested=len(rows) - len(tested), by_plugin=Counter(r["plugin"] for r in tested),
                   by_product=Counter(r["product"] for r in tested), by_delivery=Counter(r["delivery"] for r in tested),
                   totals={name: sum(r[name] for r in tested) for name in ("submits", "polls", "attempts", "captures")},
                   files={name: sha(data) for name, data in files.items()})
    files["summary.json"] = (json.dumps(summary, ensure_ascii=False, indent=2) + "\n").encode()
    return files


def run(folder, out, verify=False):
    inventory_candidate, cases = inventory(folder)
    if verify:
        previous = parse((out / "summary.json").read_bytes())
        events = (out / "events.jsonl").read_bytes()
        version = previous["go"]
        if not re.fullmatch(r"go1\.\d+(?:\.\d+)?", version):
            raise ValueError("invalid Go version")
    else:
        if out.exists():
            raise ValueError("choose a new output directory")
        env = local_env()
        version = subprocess.check_output(["go", "env", "GOVERSION"], cwd=ROOT, env=env, text=True).strip()
    binding = dict(reference=PIN, candidate=revision(), inventory=SHA, go=version)
    if not verify:
        env.update(LAIAI_TEST_MODEL_INVENTORY=str((folder / "models.tsv").resolve()),
                   LAIAI_TEST_MODEL_REVISION=binding["candidate"])
        proc = subprocess.run(COMMAND, env=env, cwd=ROOT, stdout=subprocess.PIPE)
        selected = []
        for line in proc.stdout.splitlines(keepends=True):
            event = parse(line)
            if event["Action"] in {"run", "pass", "fail", "skip"} or any(
                    tag in event.get("Output", "") for tag in (" BINDING ", " MODEL ")):
                selected.append(line)
            if proc.returncode and event["Action"] == "build-output":
                print(event["Output"], file=sys.stderr, end="")
            if proc.returncode and event["Action"] == "fail":
                print("failed:", event.get("Test", event.get("Package", PACKAGE)), file=sys.stderr)
        if proc.returncode or revision() != binding["candidate"]:
            raise ValueError("targeted Go run failed or source changed")
        events = b"".join(selected)
    files = evidence(cases, inventory_candidate, binding, events)
    if verify:
        for name, data in files.items():
            if (out / name).read_bytes() != data:
                raise ValueError(f"{name} disagrees with inventory, revision or observations")
    else:
        out.mkdir(parents=True)
        for name, data in files.items():
            (out / name).write_bytes(data)
    summary = parse(files["summary.json"])
    print(f"{TEST} {'VERIFIED' if verify else 'RECORDED'} "
          f"{summary['synthetic_passed']}/{len(cases)} loopback, {summary['untested']} pending, 0 live")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("inventory", type=Path)
    parser.add_argument("out", type=Path)
    parser.add_argument("--verify", action="store_true", help="recompute without Go or PostgreSQL")
    args = parser.parse_args()
    try:
        run(args.inventory, args.out, args.verify)
    except (ValueError, KeyError, TypeError, OSError, subprocess.CalledProcessError) as error:
        sys.exit(str(error))
