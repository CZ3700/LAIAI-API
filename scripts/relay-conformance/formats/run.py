"""Replay request body formats at pinned native POST decoders, without any provider access."""

import argparse
from collections import Counter
import csv
from hashlib import sha256
from io import StringIO
import json
import os
from pathlib import Path
import re
import subprocess
import sys
import tempfile

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE.parent / "replay"))
from build import NEW, ENV, digest, revision, run, write_json
from cluster import clean_env, isolation

FIXTURE = HERE / "decoders_test.go.txt"
REGISTRY = "9cb37aa82c245cc0682d8ba5aabfb3686a9ee52654fe519dc08f25706027ed81"
KINDS = ("json", "multipart", "form", "none")
VIDEO = "https://assets.invalid/input.mp4"
PHOTO = "https://assets.invalid/frame.png"
TASK = "task_0123456789abcdefghijklmnop"


def require(ok, why):
    if not ok:
        raise ValueError(why)


def definitions():
    with (HERE / "routes.tsv").open() as f:
        reader = csv.reader(f, delimiter="\t")
        require(next(reader) == ["plugin", "path", "decoder"], "registry columns")
        return list(reader)


def encode(value):
    return json.dumps(value, sort_keys=True, separators=(",", ":"), allow_nan=False)


def examples(plugin, path, decoder):
    """Return (operation, expected intent, expected served model, JSON value)."""
    prompt = dict(prompt="dawn over the city")
    text = [dict(type="text", text=prompt["prompt"])]
    if plugin == "sunoapi":
        if decoder == "decodeBatch":
            yield decoder, "query", "", dict(ids=[TASK])
        else:
            for action in ("music", "lyrics"):
                yield action, "submit", "suno_" + action, prompt
        return
    if plugin in {"vertex-ai", "google"}:
        yield "predictLongRunning", "submit", "veo-3.0-generate-001", dict(instances=[prompt])
        if plugin == "vertex-ai":
            yield (
                "fetchPredictOperation",
                "query",
                "",
                dict(operationName="projects/local/operations/" + TASK),
            )
        return
    if plugin == "jimeng":
        model = "jimeng_vgfm_t2v_l20"
        if decoder == "getResult":
            yield decoder, "query", "", dict(req_key=model, task_id=TASK)
        else:
            yield decoder, "submit", model, dict(req_key=model, **prompt)
        return
    if plugin == "alibaba":
        video = decoder == "createVideoTask"
        image = "image2video" in path
        model = ("wan2.6-i2v" if image else "wan2.6-t2v") if video else "wan2.6-t2i"
        if "text2image" in path:
            model = "wan2.2-t2i-flash"
        if "image2image" in path:
            model = "wan2.5-i2i-preview"
        body = dict(model=model, input=dict(**prompt), parameters={})
        if image or "image2image" in path:
            body["input"]["img_url"] = PHOTO
    elif plugin == "doubao":
        if decoder == "createImage":
            model = "doubao-seedream-4-0-250828"
            body = dict(model=model, **prompt)
        else:
            model = "doubao-seedance-1-0-pro-250528"
            body = dict(model=model, content=text)
    elif plugin == "kling":
        if decoder == "decodeSubmit":
            model = "kling-v3"
            body = dict(model_name=model, **prompt)
            if "image2video" in path:
                body["image"] = PHOTO
        else:
            model = "kling-4.0"
            body = dict(inputs=prompt, settings={"duration": 5})
    elif plugin == "hailuo":
        h3 = decoder == "createH3Task"
        model = "MiniMax-H3" if h3 else "MiniMax-Hailuo-2.3"
        body = dict(model=model, content=text, duration=6) if h3 else dict(model=model, **prompt)
    elif plugin == "vidu":
        model = "viduq3-pro"
        body = dict(model=model, **prompt)
    elif plugin == "xai":
        model = "grok-imagine-video"
        body = dict(model=model, **prompt)
        if decoder != "createGeneration":
            body["video"] = {"url": VIDEO}
    else:
        raise ValueError("unregistered plugin")
    yield decoder, "submit", model, body


def matrix(routes):
    require(REGISTRY == sha256(encode(sorted(routes)).encode()).hexdigest(), "reference route drift")
    cases = []
    for vendor, path, decoder in routes:
        for variant, intent, model, body in examples(vendor, path, decoder):
            cases.append(
                dict(
                    plugin=vendor,
                    path=path,
                    decoder=decoder,
                    variant=variant,
                    intent=intent,
                    model=model,
                    body=body,
                )
            )
    require(
        len(cases) == 67 and len({(r["plugin"], r["path"], r["variant"]) for r in cases}) == 67,
        "incomplete operation matrix",
    )
    return cases


def expected(cases):
    return [
        dict(
            plugin=row["plugin"],
            path=row["path"],
            decoder=row["decoder"],
            variant=row["variant"],
            kind=kind,
            result=row["intent"] if kind == "json" else "body_rejected",
            model=row["model"] if kind == "json" else "",
            task=TASK if kind == "json" and row["intent"] == "query" else "",
        )
        for row in cases
        for kind in KINDS
    ]


def check(cases, observations):
    require(isinstance(observations, list), "missing decoder evidence")
    actual = Counter(map(encode, observations))
    want = Counter(map(encode, expected(cases)))
    if actual != want:
        gap = sorted(
            (r["plugin"], r["decoder"], r["variant"], r["kind"])
            for r in expected(cases)
            if encode(r) not in actual
        )
        raise ValueError(f"decoder matrix mismatch, first missing keys: {gap[:8]}")


def table(cases, facts):
    check(cases, facts)
    result = StringIO()
    writer = csv.writer(result, delimiter="\t", lineterminator="\n")
    writer.writerow(
        ["来源", "方法", "公开路径", "解码器", "操作", "请求体", "模型", "插件结果", "已排除样本"]
    )
    for row in cases:
        writer.writerow(
            [
                row["plugin"],
                "POST",
                row["path"],
                row["decoder"],
                row["variant"],
                "json",
                row["model"],
                row["intent"],
                "multipart|form|none",
            ]
        )
    return result.getvalue()


def capture(checkout, cases):
    require(revision(checkout, "new_api") == NEW, "use the pinned New API checkout")
    toolchain = run("go", "env", "GOVERSION")
    require(toolchain == "go1.26.12", "expected reference toolchain go1.26.12")
    with tempfile.TemporaryDirectory(prefix="native-form-", dir="/tmp") as temp:
        root = Path(temp).resolve()
        (root / "sock").mkdir()
        target = checkout / "middleware" / "local_input_contracts_test.go"
        exe = root / "reference.test"
        require(not target.exists(), "would override a reference test")
        write_json(root / "overlay.json", {"Replace": {str(target): str(FIXTURE)}})
        write_json(root / "cases.json", cases)
        subprocess.run(
            ["go", "test", "-c", "-overlay", root / "overlay.json", "-o", exe, "./middleware"],
            cwd=checkout,
            env=ENV,
            check=True,
            timeout=360,
        )
        require(revision(checkout, "new_api") == NEW, "reference changed during compilation")
        cmd = [
            *isolation(root, root, root),
            exe,
            "-test.run=^TestNativeInputContracts$",
            "-test.count=1",
            "-test.timeout=90s",
        ]
        result = subprocess.run(
            cmd,
            cwd=root,
            env=clean_env(root),
            stdin=subprocess.DEVNULL,
            stdout=subprocess.PIPE,
            stderr=subprocess.STDOUT,
            timeout=110,
        )
        if result.returncode or not (root / "facts.json").is_file():
            for line in result.stdout.decode(errors="replace").splitlines():
                if re.search(r"(?:local_input_contracts_test\.go|decoders_test\.go\.txt):\d+:", line):
                    print(line[:275], file=sys.stderr)
            raise ValueError("native input probe did not finish")
        facts = json.loads((root / "facts.json").read_bytes())
        check(cases, facts)
        return facts, digest(exe)


def unique(pairs):
    obj = dict(pairs)
    require(len(obj) == len(pairs), "duplicate JSON key")
    return obj


def verify(folder, cases):
    def load(name):
        return json.loads((folder / name).read_bytes(), object_pairs_hook=unique)

    meta = load("manifest.json")
    require(re.fullmatch(r"[0-9a-f]{64}", meta["executable"]), "executable provenance")
    require(encode(load("cases.json")) == encode(cases), "fixture mismatch")
    facts = load("facts.json")
    require((folder / "formats.tsv").read_bytes() == table(cases, facts).encode(), "table changed")
    require(encode(meta) == encode(manifest(folder, meta["executable"])), "evidence changed")
    print("62 native POST paths, 67 variants, 268 host/decoder observations")


def manifest(folder, binary):
    return dict(
        revision=NEW,
        toolchain="go1.26.12",
        executable=binary,
        scope="native plugin input, decoder and host intent only",
        fixture=digest(FIXTURE),
        registry=REGISTRY,
        runner=digest(Path(__file__)),
        evidence={k: digest(folder / k) for k in ("facts.json", "cases.json", "formats.tsv")},
    )


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--new-api", type=Path)
    parser.add_argument("--out", type=Path, required=True)
    parser.add_argument("--verify", action="store_true")
    args = parser.parse_args()
    os.umask(0o077)
    cases = matrix(definitions())
    folder = args.out.resolve()
    if not args.verify:
        if not args.new_api or folder.exists():
            parser.error("new run requires --new-api and a new output directory")
        facts, binary = capture(args.new_api.resolve(), cases)
        folder.mkdir(parents=True, mode=0o700)
        write_json(folder / "cases.json", cases)
        write_json(folder / "facts.json", facts)
        (folder / "formats.tsv").write_bytes(table(cases, facts).encode())
        write_json(folder / "manifest.json", manifest(folder, binary))
    verify(folder, cases)


if __name__ == "__main__":
    main()
