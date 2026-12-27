"""Exercise Chat or retrieval at both gateways and the archived LAIAI with the same explicit loopback endpoints."""

import argparse
import csv
from io import StringIO
import json
import os
from pathlib import Path
import re
import subprocess
import sys
import tempfile

import retrieval

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE.parent / "replay"))
from build import ARMS, BASE, NEW, ENV, ROOT, digest, fingerprint, revision, run, write_json
from cluster import clean_env, isolation

KINDS = ("json", "stream", "unauthorized", "unrouted", "refused")
INVENTORY = "0c13160d9f85db0e6d3c6b69221a3990a22819948004eeaa57eb74e61bb81b13"
PATH = "/v1/chat/completions"
TOOLCHAIN = "go1.26.12"
SCOPE = "G2 synthetic Chat, explicit endpoint and synthetic model, no vendor claims"
DIRECT = "direct"
PROVIDERS = {
    1: "openai",
    3: "azure",
    4: "ollama",
    6: "openai",
    7: "openai",
    8: "openai",
    9: "openai",
    10: "openai",
    12: "openai",
    13: "openai",
    14: "anthropic",
    17: "dashscope",
    19: "ai360",
    20: "openrouter",
    22: "openai",
    23: "hunyuan",
    24: "gemini",
    25: "moonshot",
    26: "zhipu",
    27: "perplexity",
    31: "lingyiwanwu",
    35: "advanced_custom",
    39: "openai",
    40: "siliconflow",
    42: "mistral",
    43: "deepseek",
    45: "volcengine",
    46: "baidu",
    47: "xinference",
    48: "xai",
    53: "submodel",
    58: "advanced_custom",
    59: "oneapi",
    60: "oneapi",
    62: "vllm",
    63: "openai",
}
OVERRIDES = {35: "/v1/text/chatcompletion_v2", 58: "/g2/custom/chat"}
TARGETS = {
    3: "",
    17: "/compatible-mode/v1",
    24: "/v1beta",
    26: "/api/paas/v4",
    27: "",
    39: "/client/v4/accounts/g2local/ai/v1",
    45: "/api/v3",
    46: "/v2",
}
FIELDS = set("id kind status mime text role finish done valid error model calls".split())
WIRE_FIELDS = set("path model stream matches auth post".split())
KEY_HEADERS = {3: "api-key", 14: "x-api-key", 24: "x-goog-api-key"}


def require(ok, why):
    if not ok:
        raise ValueError(why)


def parse(data):
    def unique(pairs):
        obj = dict(pairs)
        require(len(obj) == len(pairs), "duplicate JSON field")
        return obj

    return json.loads(data, object_pairs_hook=unique)


def profiles():
    return [
        dict(
            id=k,
            provider=provider,
            model=f"g2-chat-{k:02d}",
            target="" if k in OVERRIDES else TARGETS.get(k, "/v1"),
            override=OVERRIDES.get(k, ""),
            reference=PATH if k == 8 else "",
        )
        for k, provider in PROVIDERS.items()
    ]


def answer(p):
    return "海风/" + p["model"]


def endpoint(p, kind, arm=None):
    if p["id"] == 18:
        return "/v3.5/chat"
    if p["id"] == 49:
        return "/v3/chat"
    if p["id"] == 37:
        return "/v1/chat-messages"
    if p["id"] == 33:
        action = "converse-stream" if kind == "stream" else "converse"
        if arm == "new_api":
            action = "invoke-with-response-stream" if kind == "stream" else "invoke"
        return f"/model/{p['model']}/{action}"
    if p["id"] == 41:
        action = "streamGenerateContent?alt=sse" if kind == "stream" else "generateContent"
        return f"/v1/publishers/google/models/{p['model']}:{action}"
    if p.get("dialect") == "ollama":
        return "/api/chat"
    if p["override"]:
        return p["override"]
    if p["id"] == 3:
        return f"/openai/deployments/{p['model']}/chat/completions?api-version=2024-08-01-preview"
    if p["id"] == 14:
        return "/v1/messages"
    if p["id"] == 24:
        action = "streamGenerateContent?alt=sse" if kind == "stream" else "generateContent"
        return f"/v1beta/models/{p['model']}:{action}"
    return p["target"] + "/chat/completions"


def failures(p, row, direct=False, arm=None):
    kind = row["kind"]
    faults = []
    if kind in ("unauthorized", "unrouted"):
        calls = []
    else:
        auth = KEY_HEADERS.get(p["id"], "bearer")
        if p["id"] == 41:
            auth = "x-goog-api-key"
            if arm == "new_api" and len(row["calls"]) == 1 and row["calls"][0].get("auth") == "query-key":
                auth = "query-key"
        calls = [
            dict(
                path=endpoint(p, kind, arm),
                model=p["model"],
                stream=kind == "stream",
                post=True,
                auth=auth,
                matches=True,
            )
        ]
        if p["id"] == 49:
            # The reference submits once, then reads an immediately completed
            # job and its answer. Direct and LAIAI consume one physical stream.
            if arm == "new_api" and kind == "json":
                for op in ("retrieve", "message/list"):
                    path = "/v3/chat/" + op + "?conversation_id=100&chat_id=200"
                    calls.append(dict(calls[0], post=False, path=path))
            else:
                calls[0]["stream"] = kind == "stream" or arm != "new_api"
        if p["id"] == 18:
            calls[0].update(auth="spark-signature", stream=True, post=False)
            if not direct and len(row["calls"]) == 1 and row["calls"][0].get("auth") == "spark-username":
                calls[0]["auth"] = "spark-username"
    if fingerprint(calls) != fingerprint(row["calls"]):
        faults.append("wire")
    status = row["status"]
    if row["valid"] is not True:
        faults.append("parse")
    socket = direct and p["id"] == 18
    if kind in ("json", "stream"):
        role, finish = "assistant", "stop"
        mime, done = ("text/event-stream", 1) if kind == "stream" else ("application/json", 0)
        if direct and p.get("dialect") == "ollama" and kind == "stream":
            mime = "application/x-ndjson"
        if direct and p["id"] in (14, 33):
            finish = "end_turn"
        if direct and p["id"] == 33 and kind == "stream":
            mime = "application/vnd.amazon.eventstream"
        if direct and p["id"] == 37:
            finish = "message_end" if kind == "stream" else "message"
        if direct and p["id"] == 49:
            mime, finish, done = "text/event-stream", "completed", 1
        if direct and p["id"] in (24, 41):
            role, finish, done = "model", "STOP", 0
        if socket:
            mime, finish, done = "websocket", "2", 1
        if status != (101 if socket else 200) or row["error"] is not False:
            faults.append("success")
        if (
            row["text"] != answer(p)
            or row["role"] != role
            or row["model"] != ("" if socket else p["model"])
            or row["finish"] != [finish]
        ):
            faults.append("delivery")
        if row["mime"] != mime or row["done"] != done:
            faults.append("terminal")
    else:
        allowed = {"unauthorized": {401}, "unrouted": {400, 403, 404, 422, 503}, "refused": {400}}
        if p["id"] == 18:
            allowed["refused"] = {101} if socket else {400, 502}
        if (
            status not in allowed[kind]
            or row["error"] is not True
            or row["text"]
            or row["role"]
            or row["done"]
            or row["finish"]
            or row["model"]
            or row["mime"] != ("websocket" if socket else "application/json")
        ):
            faults.append("rejection")
    return faults


def index(rows, direct=False, *, providers=PROVIDERS):
    expected = {
        (n, k) for n in providers for k in KINDS if not direct or k not in ("unauthorized", "unrouted")
    }
    observed = {}
    for row in rows:
        require(
            isinstance(row, dict)
            and set(row) == FIELDS
            and type(row["id"]) is int
            and type(row["done"]) is int
            and type(row["status"]) is int
            and type(row["valid"]) is bool
            and type(row["error"]) is bool
            and isinstance(row["finish"], list)
            and isinstance(row["calls"], list)
            and all(type(row[x]) is str for x in ("kind", "mime", "model", "role", "text")),
            "invalid driver result",
        )
        for call in row["calls"]:
            require(
                set(call) == WIRE_FIELDS
                and type(call["path"]) is str
                and type(call["model"]) is str
                and call["auth"] in (*KEY_HEADERS.values(), "bearer", "invalid", "query-key",
                                     "spark-signature", "spark-username")
                and all(type(call[x]) is bool for x in ("stream", "matches", "post")),
                "bad call",
            )
        key = row["id"], row["kind"]
        require(key in expected and key not in observed, "duplicate or unknown driver case")
        observed[key] = row
    require(observed.keys() == expected, "missing driver result")
    return observed


class Apps:
    SCOPE = "G2 synthetic app Chat, one new conversation, no attached files or tools"

    @staticmethod
    def profiles():
        return [dict(id=identifier, provider=model + "_chat", dialect="app", target=root, reference=root,
                     model=model, override="") for identifier, model, root in (
                     (37, "dify", "https://api.dify.ai"), (49, "coze", "https://api.coze.com"))]

    @staticmethod
    def index(rows, direct=False):
        return index(rows, direct, providers=(37, 49))


class ScopedApps(Apps):
    SCOPE = "G2 synthetic app Chat with the same explicit application user, single-turn text"

    @staticmethod
    def profiles():
        return [dict(p, dialect="scoped_app") for p in Apps.profiles()]


class Cloud:
    """Explicit cloud identities. Only the local test transport can reach the origin."""

    SCOPE = "G2 synthetic Bedrock Nova and Vertex Express via static keys, no live cloud"

    @staticmethod
    def profiles():
        return [
            dict(id=driver, provider=name, dialect="cloud", target=root, reference=root, model=model, override="")
            for driver, name, root, model in (
                (33, "bedrock_bearer", "https://bedrock-runtime.us-east-1.amazonaws.com", "us.amazon.nova-lite-v1:0"),
                (41, "vertex_express", "https://aiplatform.googleapis.com", "gemini-2.5-flash"),
            )
        ]

    @staticmethod
    def index(rows, direct=False):
        return index(rows, direct, providers=(33, 41))


class Spark:
    SCOPE = "G2 SparkDesk v3.5, synthetic TLS WebSocket, reference transport overlay, no live account"
    SOURCE = "6e370aa46c89d389e5d67335181b3a9b7306c193a936bb1df1ee53682c3f5567"

    @staticmethod
    def profiles():
        origin = "https://spark-api.xf-yun.com"
        return [dict(id=18, provider="spark_ws", dialect="spark_ws", target=origin,
                     reference=origin, model="SparkDesk-v3.5", override="")]

    @staticmethod
    def index(rows, direct=False):
        return index(rows, direct, providers=(18,))

    @staticmethod
    def inject_loopback(src):
        # This release constructs a private Dialer with a hard-coded public
        # destination. Inject only its network and trusted test TLS settings.
        marker = "d := websocket.Dialer{\n\t\tHandshakeTimeout: 5 * time.Second,\n\t}"
        require(src.count(marker) == 1 and "G2FixtureDialer" not in src, "unexpected Spark transport")
        local = "d := G2FixtureDialer\n\td.HandshakeTimeout = 5 * time.Second"
        return src.replace(marker, local) + "\nvar G2FixtureDialer websocket.Dialer\n"


class Ollama:
    """An additional dialect of driver 4, separate from the 36-driver Chat matrix."""

    SCOPE = "G2 synthetic Ollama /api/chat, JSON and NDJSON, same driver 4 as Chat"

    @staticmethod
    def profiles():
        return [dict(p, dialect="ollama") for p in profiles() if p["id"] == 4]

    @staticmethod
    def index(rows, direct=False):
        return index(rows, direct, providers=(4,))


def exports(folder, suite):
    inv = folder / "drivers.tsv"
    require(digest(inv) == INVENTORY, "use the pinned E05 driver inventory")
    with inv.open() as f:
        labels = {int(r["类型"]): r["参考驱动"] for r in csv.DictReader(f, delimiter="\t")}
    require(
        len(labels) == 60 and {p["id"] for p in suite.profiles()} < labels.keys(), "registration mismatch"
    )
    arms = (DIRECT, *ARMS)
    results = {
        arm: suite.index(parse((folder / (arm + ".json")).read_bytes()), arm == DIRECT) for arm in arms
    }
    if suite is retrieval:
        return retrieval.exports(labels, results)
    by_id = {p["id"]: p for p in suite.profiles()}
    correct = dict.fromkeys(arms, 0)
    passed = dict.fromkeys(arms, 0)
    table = StringIO()
    writer = csv.writer(table, delimiter="\t", lineterminator="\n")
    writer.writerow(["类型", "参考标签", "候选配置", "外发路径", "场景", *arms])
    for n, label in labels.items():
        if n not in by_id:
            writer.writerow([n, label, "", "", "", *(["本组未测"] * len(arms))])
            continue
        p = by_id[n]
        complete = dict.fromkeys(arms, True)
        for kind in KINDS:
            verdicts = []
            for arm in arms:
                if arm == DIRECT and kind in ("unauthorized", "unrouted"):
                    verdicts.append("仅网关")
                    continue
                row = results[arm][n, kind]
                errors = failures(p, row, direct=arm == DIRECT, arm=arm)
                verdicts.append(str(row["status"]) + " " + (",".join(errors) or "通过"))
                if errors:
                    complete[arm] = False
                else:
                    correct[arm] += 1
            writer.writerow([n, label, p["provider"], endpoint(p, kind), kind, *verdicts])
        for arm in arms:
            passed[arm] += int(complete[arm])
    require(passed[DIRECT] == len(by_id), "direct fixture control failed")
    return table.getvalue().encode(), dict(
        passed=passed,
        correct=correct,
        labels=len(labels),
        selected=len(by_id),
        samples={k: len(v) for k, v in results.items()},
    )


def manifest(root, commit, binaries, suite):
    fixtures = {
        k: digest(HERE / k)
        for k in (
            "common_test.go.txt",
            "cloud_test.go.txt",
            "app_test.go.txt",
            "coze_test.go.txt",
            "native_test.go.txt",
            "retrieval_test.go.txt",
            "spark_test.go.txt",
            "spark_laiai_test.go.txt",
            "spark_newapi_test.go.txt",
            "retrieval.py",
            "laiai_test.go.txt",
            "newapi_test.go.txt",
            "run.py",
        )
    }
    files = [
        *(k + ".json" for k in (DIRECT, *ARMS)),
        "drivers.tsv",
        "cases.json",
        "matrix.tsv",
        "summary.json",
    ]
    return dict(
        scope=suite.SCOPE,
        revisions=dict(candidate=commit, laiai_base=BASE, new_api=NEW),
        go=TOOLCHAIN,
        fixtures=fixtures,
        binaries=binaries,
        files={k: digest(root / k) for k in files},
    )


def verify(folder, commit, suite):
    data = parse((folder / "manifest.json").read_bytes())
    require(re.fullmatch("[0-9a-f]{40}", commit) and commit not in (NEW, BASE), "invalid commit")
    bins = data["binaries"]
    require(
        set(bins) == set(ARMS)
        and len(set(bins.values())) == len(ARMS)
        and all(re.fullmatch("[0-9a-f]{64}", x) for x in bins.values()),
        "invalid builds",
    )
    require(fingerprint(data) == fingerprint(manifest(folder, commit, bins, suite)), "evidence differs")
    require(
        fingerprint(parse((folder / "cases.json").read_bytes())) == fingerprint(suite.profiles()),
        "input mismatch",
    )
    table, summary = exports(folder, suite)
    require(
        (folder / "matrix.tsv").read_bytes() == table
        and fingerprint(parse((folder / "summary.json").read_bytes())) == fingerprint(summary),
        "summary differs",
    )
    print(json.dumps(summary, sort_keys=True))
    return summary["passed"]["candidate"] == summary["selected"]


def capture(arm, checkout, commit, suite):
    require(revision(checkout, arm) == commit, "wrong source")
    new = arm == "new_api"
    folder = "router" if new else "core/internal/server"
    base = "newapi" if new else "laiai"
    if suite is Spark:
        base = "spark_" + base
    package = b"router" if new else b"server"
    with tempfile.TemporaryDirectory(prefix="relay-drivers-", dir="/tmp") as tmp:
        root = Path(tmp).resolve()
        (root / "sock").mkdir()
        files = {
            checkout / folder / "g2_channels_test.go": HERE / (base + "_test.go.txt"),
        }
        shared_parts = ("common", "native", "retrieval", "cloud", "app", "coze")
        if suite is Spark:
            shared_parts += ("spark",)
        for part in shared_parts:
            shared = (HERE / (part + "_test.go.txt")).read_bytes()
            fixture = root / (part + ".go")
            fixture.write_bytes(shared.replace(b"package main\n", b"package " + package + b"\n", 1))
            files[checkout / folder / ("g2_" + part + "_test.go")] = fixture
        require(not any(path.exists() for path in files), "overlay conflict")
        if new and suite is Spark:
            src = checkout / "relay/channel/xunfei/relay-xunfei.go"
            require(digest(src) == Spark.SOURCE, "unexpected Spark reference digest")
            dest = root / "reference_transport.go"
            dest.write_text(Spark.inject_loopback(src.read_text(encoding="utf-8")), encoding="utf-8")
            files[src] = dest
        write_json(root / "overlay.json", {"Replace": {str(k): str(v) for k, v in files.items()}})
        write_json(root / "cases.json", suite.profiles())
        exe = root / "probe.test"
        subprocess.run(
            ["go", "test", "-c", "-tags=sonic", "-overlay", root / "overlay.json", "-o", exe, "./" + folder],
            cwd=checkout,
            env=ENV,
            check=True,
            timeout=480,
        )
        require(revision(checkout, arm) == commit, "revision changed during build")
        cmd = [
            *isolation(root, root, root),
            exe,
            "-test.run=^TestG2(Channels|Observer|NativeObserver|RetrievalObserver|CloudObserver|AppObserver|CozeObserver|SparkObserver)$",
            "-test.count=1",
            "-test.timeout=180s",
        ]
        env = {**clean_env(root), "GIN_MODE": "release", "SQL_MAX_LIFETIME": "1800"}
        result = subprocess.run(
            cmd,
            env=env,
            cwd=root,
            stdin=subprocess.DEVNULL,
            stdout=subprocess.PIPE,
            stderr=subprocess.STDOUT,
            timeout=200,
        )
        if result.returncode or not (root / "observed.json").is_file():
            locations = re.findall(rb"[\w-]+(?:_test)?\.go(?:\.txt)?:\d+", result.stdout)
            failures = re.findall(
                rb"driver \d+ (?:pricing|creation) failed: \d+|transport failed for \d+/\w+", result.stdout
            )
            raise ValueError(f"{arm} failed {locations[-6:]} {failures[-3:]}")
        observed = parse((root / "observed.json").read_bytes())
        suite.index(observed)
        direct = None
        if not new:
            direct = parse((root / "direct.json").read_bytes())
            suite.index(direct, True)
        return observed, direct, digest(exe)


def simulate(sources, commit, folder, inventory, suite):
    revisions = dict(candidate=commit, new_api=NEW, laiai_base=BASE)
    require(run("go", "env", "GOVERSION") == TOOLCHAIN, "use " + TOOLCHAIN)
    require(digest(inventory / "drivers.tsv") == INVENTORY, "pinned registration required")
    observed, binaries = {}, {}
    for arm in ARMS:
        print("probing", arm, flush=True)
        rows, control, executable = capture(arm, sources[arm], revisions[arm], suite)
        if control is not None:
            require(observed.setdefault(DIRECT, control) == control, "direct controls differ")
        observed[arm] = rows
        binaries[arm] = executable
    require(revision(ROOT, "candidate") == commit, "changed source")
    folder.mkdir(parents=True, mode=0o700)
    for name, rows in observed.items():
        write_json(folder / (name + ".json"), rows)
    (folder / "drivers.tsv").write_bytes((inventory / "drivers.tsv").read_bytes())
    write_json(folder / "cases.json", suite.profiles())
    table, summary = exports(folder, suite)
    (folder / "matrix.tsv").write_bytes(table)
    write_json(folder / "summary.json", summary)
    write_json(folder / "manifest.json", manifest(folder, commit, binaries, suite))


def main():
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument("--out", type=Path, required=True)
    p.add_argument("--base", type=Path)
    p.add_argument("--new-api", type=Path)
    p.add_argument("--inventory", type=Path)
    p.add_argument("--commit")
    p.add_argument("--verify", action="store_true")
    suites = {"chat": sys.modules[__name__], "retrieval": retrieval, "ollama": Ollama, "cloud": Cloud,
              "apps": Apps, "scoped": ScopedApps, "spark": Spark}
    p.add_argument("--matrix", choices=suites, default="chat")
    args = p.parse_args()
    suite = suites[args.matrix]
    folder = args.out.resolve()
    os.umask(0o077)
    commit = args.commit or run("git", "rev-parse", "HEAD")
    sources = (args.base, args.new_api, args.inventory)
    if args.verify:
        if any(sources):
            p.error("--verify takes only --out, --matrix and optional --commit")
    else:
        if not all(sources) or args.commit or folder.exists():
            p.error("use --base, --new-api, --inventory and a fresh output path")
        require(
            not run(
                "git", "status", "--porcelain", "--untracked-files=all", "--", HERE, HERE.parent / "replay"
            ),
            "use a clean checkout",
        )
        paths = dict(candidate=ROOT, new_api=args.new_api.resolve(), laiai_base=args.base.resolve())
        simulate(paths, commit, folder, args.inventory.resolve(), suite)
    if not verify(folder, commit, suite):
        sys.exit("registered candidate regressions")


if __name__ == "__main__":
    main()
