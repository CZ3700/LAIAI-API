"""Prove host endpoints at the two actual HTTP boundaries on a synthetic local rig."""
import argparse
from collections import Counter
import csv
import hashlib
import io
import json
import os
from pathlib import Path
import subprocess
import sys
from urllib.parse import parse_qs, urlsplit

ROOT = Path(__file__).resolve().parents[3]
PACKAGE = "github.com/laiai/laiai-next/core/internal/server"
PIN = "0143253591179419b6a1a374ee8e350018dd6c66"
PLANES = {"gateway": "gin", "caddy": "caddy"}
CASES = ("success", "unauthorized", "unsupported", "upstream_failure")
FIELDS = ("transport", "method", "reference", "action", "case",
          "http", "result", "calls", "captured", "released")
DOC = "TestE05Host"
OPERATIONS = {
    **{("POST", "/v1/" + p, "json"): DOC + "JSON"
       for p in ("completions", "edits", "moderations", "alpha/search", "tools/search",
                 "tools/fetch", "embeddings", "engines/:model/embeddings", "rerank", "chat/completions")},
    **{("POST", "/v1/" + p, "media"): DOC + "Media"
       for p in ("images/generations", "images/edits", "audio/speech", "audio/transcriptions",
                 "audio/translations")},
    **{("GET", p, "catalog"): DOC + "Catalog" for p in
       ("/v1/models", "/v1/models/:model", "/v1beta/models", "/v1beta/openai/models")},
    **{("POST", f"/{v}/models/*path", op): DOC + "Native" for v in ("v1", "v1beta")
       for op in ("generateContent", "streamGenerateContent", "countTokens")},
    ("POST", "/v1/messages", "messages"): DOC + "Native",
    ("POST", "/v1/responses", "responses"): DOC + "Native",
    ("POST", "/v1/responses/compact", "compact"): DOC + "Native",
    ("GET", "/v1/responses/:response_id", "retrieve"): DOC + "Native",
    ("GET", "/v1/responses", "responses.ws"): DOC + "Socket",
    ("GET", "/v1/realtime", "realtime"): DOC + "Socket",
    ("POST", "/v1/videos", "create"): DOC + "Video",
    ("GET", "/v1/videos/:task_id", "lookup"): DOC + "Video",
    **{(m, "/v1/videos/:task_id/content", "content"): DOC + "Video" for m in ("GET", "HEAD")},
}
TESTS = sorted(set(OPERATIONS.values()))


def inventory(folder):
    manifest = json.loads((folder / "manifest.json").read_bytes())
    raw = (folder / "routes.tsv").read_bytes()
    if manifest["reference"] != PIN or manifest["files"]["routes.tsv"] != hashlib.sha256(raw).hexdigest():
        raise ValueError("inventory changed or wrong reference")
    entries = [r for r in csv.DictReader(io.StringIO(raw.decode("utf-8")), delimiter="\t")
               if r["来源"] == "host" and r["状态"] != "不参与" and "/mj/" not in r["公开路径"]]
    expected = {(m, p) for m, p, _ in OPERATIONS}
    if len(entries) != len(expected) or {(r["方法"], r["公开路径"]) for r in entries} != expected:
        raise ValueError("host inventory mismatch")
    return manifest, entries


def expected_row(path, op, case):
    # HTTP, decoded outcome, wire transmissions (including the create poll), captures, releases.
    if op in {"responses.ws", "realtime"}:
        if case == "success":
            return 101, "event", 1, 1, 0
        if case == "unauthorized":
            return 401, "handshake_error", 0, 0, 0
        rejected = case == "unsupported"
        if op == "responses.ws":
            return (101, "error_400", 0, 0, 0) if rejected else (101, "error_502", 1, 0, 1)
        return (503, "handshake_error", 0, 0, 0) if rejected else (502, "handshake_error", 1, 0, 0)
    if case == "unauthorized":
        return 401, "no_dispatch", 0, 0, 0
    if op == "catalog":
        if case == "unsupported":
            return 404 if path.endswith(":model") else 200, "hidden", 0, 0, 0
        if case == "upstream_failure":
            return 503, "catalog_unavailable", 0, 0, 0
        return 200, "visible_model", 0, 0, 0
    if case == "unsupported":
        if op in {"retrieve", "lookup", "content"}:
            return 404, "no_dispatch", 0, 0, 0
        if op in {"compact", "countTokens", "create"}:
            return 400, "no_dispatch", 0, 0, 0
        reserved = path == "/v1/chat/completions" or op in {
            "messages", "responses", "generateContent", "streamGenerateContent"}
        return 503, "no_dispatch", 0, 0, int(reserved)
    success = case == "success"
    if op == "create":
        return (202, "accepted_polled", 2, 1, 0) if success else (400, "rejected", 1, 0, 1)
    if op == "lookup":
        return 200, "task" if success else "failed_task", 0, 0, 0
    if op == "content":
        return (200, "media", 1, 0, 0) if success else (502, "media_error", 1, 0, 0)
    chargeable = int(op not in {"retrieve", "countTokens"})
    return (200, "decoded", 1, chargeable, 0) if success else (502, "invalid_upstream", 1, 0, chargeable)


def report(events):
    expected = {(plane, *op, c) for op in OPERATIONS for plane in PLANES.values() for c in CASES}
    runs, passes, rows = Counter(), Counter(), {}
    for e in events:
        action, name = e["Action"], e.get("Test", "")
        top = name.split("/")[0]
        if e.get("Package") != PACKAGE or passes[""] or action not in {"run", "pass", "output"}:
            raise ValueError("wrong package, failed, skipped or unexpected event")
        if not name:
            if action != "pass" or runs != passes:
                raise ValueError("incomplete package")
            passes[""] = 1
            continue
        if top not in TESTS or passes[top] or passes[name]:
            raise ValueError("unknown or already completed test")
        if "/" in name and not runs[top]:
            raise ValueError("subtest before test")
        if action == "run":
            runs[name] += 1
            continue
        if runs[name] != 1:
            raise ValueError("missing or repeated run")
        if action == "pass":
            passes[name] = 1
            continue
        _, marker, payload = e["Output"].partition(" HOST_CASE ")
        if not marker:
            raise ValueError("unexpected observation")
        row = json.loads(payload)
        if row.keys() != set(FIELDS) or any(type(row[f]) is not int for f in ("http", *FIELDS[7:])):
            raise ValueError("invalid observation fields")
        key = tuple(row[f] for f in FIELDS[:5])
        plane, method, path, op, case = key
        planes = [PLANES[s.split("#")[0]] for s in name.split("/") if s.split("#")[0] in PLANES]
        if (key not in expected or key in rows or planes != [plane]
                or OPERATIONS[method, path, op] != top):
            raise ValueError(f"unexpected or repeated observation {key}")
        if tuple(row[f] for f in FIELDS[5:]) != expected_row(path, op, case):
            raise ValueError(f"incorrect protocol outcome, transmission, or charge {key}")
        rows[key] = {f: row[f] for f in FIELDS}
    if not passes[""] or rows.keys() != expected or any(passes[t] != 1 for t in TESTS):
        raise ValueError(f"incomplete replay: {len(rows)}/{len(expected)} observations")
    return [rows[k] for k in sorted(rows)]


def tsv(rows):
    with io.StringIO(newline="") as dst:
        writer = csv.DictWriter(dst, fieldnames=rows[0].keys(), delimiter="\t", lineterminator="\n")
        writer.writeheader()
        writer.writerows(rows)
        return dst.getvalue().encode("utf-8")


def local_env():
    dsn = urlsplit(os.environ.get("LAIAI_PG_TEST_DSN", ""))
    params = parse_qs(dsn.query, keep_blank_values=True)
    hosts = params.get("host", [dsn.hostname or ""])
    if (dsn.scheme not in {"postgres", "postgresql"} or len(hosts) != 1 or "," in hosts[0] or
            params.keys() & {"search_path", "service", "hostaddr", "options"} or
            not (hosts[0].startswith("/") or hosts[0] in {"localhost", "::1", "127.0.0.1"})):
        raise ValueError("LAIAI_PG_TEST_DSN must point to a disposable local PostgreSQL without search_path")
    env = {k: v for k, v in os.environ.items() if not k.startswith(("LAIAI_", "PG"))
           and k not in ("DATABASE_URL", "REDIS_URL", "GOFLAGS")}
    env.update(LAIAI_PG_TEST_DSN=os.environ["LAIAI_PG_TEST_DSN"], LAIAI_TEST_CADDY="1",
               LAIAI_TEST_HOST_MATRIX="1", GIN_MODE="release", GOWORK=str(ROOT / "go.work"),
               GOPROXY="off", GOTOOLCHAIN="local")
    return env


def evidence(entries, matrix, events):
    for row in entries:
        operations = sorted((op, test) for (m, p, op), test in OPERATIONS.items()
                            if (m, p) == (row["方法"], row["公开路径"]))
        row["候选回归用例"] = operations[0][1]
        row["状态"] = "合成回放通过"
        row["依据"] = "Gin、Caddy 各四类，详见 matrix.tsv"
        row["操作"] = ",".join(op for op, _ in operations)
        row["样本数"] = 8 * len(operations)
        if row["操作"] == "catalog":
            row["依据"] += "。目录读取本地配置，失败为注入存储不可用"
        elif row["操作"] == "lookup":
            row["依据"] += "。查询已落库失败终态，替身远端号不能充当平台号"
    files = {"routes.tsv": tsv(entries), "matrix.tsv": tsv(matrix), "events.jsonl": events}
    measured = dict(references=len(entries), operations=len(OPERATIONS), cases=len(matrix),
                    planes=dict(Counter(r["transport"] for r in matrix)),
                    results=dict(Counter(r["result"] for r in matrix)),
                    counts={k: sum(r[k] for r in matrix) for k in FIELDS[7:]},
                    files={k: hashlib.sha256(v).hexdigest() for k, v in files.items()})
    return files, measured


def collect(env, command):
    proc = subprocess.run(command, cwd=ROOT, env=env, stdout=subprocess.PIPE)
    events = [json.loads(line) for line in proc.stdout.splitlines()]
    if proc.returncode:
        for e in events:
            if e["Action"] == "fail":
                print("failed", e.get("Test") or e.get("Package"), file=sys.stderr)
        raise ValueError("targeted Go test failed")
    rows = [e for e in events if e["Action"] in ("run", "pass", "fail", "skip")
            or " HOST_CASE " in e.get("Output", "")]
    return "".join(json.dumps(e, sort_keys=True) + "\n" for e in rows).encode("utf-8")


def run(folder, out, verify):
    manifest, entries = inventory(folder)
    cmd = ["go", "test", "-p", "1", "-tags=sonic", "-race", "-count=1", "-timeout=6m",
           "-json", "-run", "^(" + "|".join(TESTS) + ")$", "./core/internal/server"]
    summary = dict(scope="synthetic-loopback", reference=manifest["reference"],
                   inventory_candidate=manifest["candidate"], inventory_sha256=manifest["files"]["routes.tsv"],
                   command=cmd)
    if verify:
        events = (out / "events.jsonl").read_bytes()
    else:
        env = local_env()

        def check(*argv):
            return subprocess.check_output(argv, cwd=ROOT, env=env, text=True).strip()

        summary.update(candidate=check("git", "rev-parse", "HEAD"),
                       dirty=bool(check("git", "status", "--porcelain")),
                       go=check("go", "version"), caddy=check("caddy", "version"))
        out.mkdir(mode=0o700, parents=True)
        events = collect(env, cmd)
        if (check("git", "rev-parse", "HEAD") != summary["candidate"]
                or bool(check("git", "status", "--porcelain")) != summary["dirty"]):
            raise ValueError("candidate changed during replay")
    matrix = report(json.loads(line) for line in events.splitlines())
    files, measured = evidence(entries, matrix, events)
    summary.update(measured)
    if verify:
        saved = json.loads((out / "summary.json").read_bytes())
        if any(saved.get(k) != v for k, v in summary.items()):
            raise ValueError("summary does not match replay")
        for name, raw in files.items():
            if (out / name).read_bytes() != raw:
                raise ValueError(f"{name} differs from measured output")
    else:
        for name, raw in files.items():
            (out / name).write_bytes(raw)
        (out / "summary.json").write_text(json.dumps(summary, indent=2) + "\n", encoding="utf-8")
    print(f"{'Verified' if verify else 'Passed'}: {len(entries)} references, "
          f"{len(OPERATIONS)} operations, {len(matrix)} observations")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("inventory", type=Path)
    parser.add_argument("out", type=Path)
    parser.add_argument("--verify", action="store_true")
    args = parser.parse_args()
    run(args.inventory, args.out, args.verify)
