#!/usr/bin/env python3
"""Verify 55 public routes using local HTTP, PG, Caddy and synthetic origins."""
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
TEST = "TestE05VideoTransportMatrix"
PIN = "0143253591179419b6a1a374ee8e350018dd6c66"
SOURCES = {"doubao": 6, "hailuo": 11, "jimeng": 4, "kling": 16, "vidu": 10, "xai": 8}
PLANES = {"gateway": "gin", "caddy": "caddy"}
CASES = ("success", "unauthorized", "unsupported", "upstream_failure")
EFFECTS = ("submits", "polls", "reads", "captured", "released")
FIELDS = ("method", "path", "case", "http", "result", *EFFECTS)
SETUP = {"/api/v3/contents/generations/tasks", "/ent/v2/reference2video", "/v1/video_generation",
         "/v2/video_generation", "/image-to-video/kling-4.0", "/v1/videos/text2video",
         "/v1/videos/image2video", "/api/common/v3/submit_task_v2", "/v1/videos/generations"}
GENERIC = {"/api/v3/contents/generations/tasks/:task_id", "/v2/query/video_generation/:task_id",
           "/ent/v2/tasks/:task_id/creations", "/v1/videos/:request_id"}


def digest(path):
    return hashlib.sha256(path.read_bytes()).hexdigest()


def inventory(folder):
    manifest = json.loads((folder / "manifest.json").read_text(encoding="utf-8"))
    path = folder / "routes.tsv"
    if manifest["reference"] != PIN or manifest["files"]["routes.tsv"] != digest(path):
        raise ValueError("wrong reference or inventory digest")
    with path.open(encoding="utf-8") as src:
        rows = [row for row in csv.DictReader(src, delimiter="\t") if row["来源"] in SOURCES]
    routes = {(r["方法"], r["公开路径"]) for r in rows}
    if Counter(r["来源"] for r in rows) != SOURCES or len(routes) != len(rows):
        raise ValueError("changed or duplicated video inventory")
    return manifest, rows, routes


def expected_row(method, path, case):
    """HTTP semantics and external effects are checked independently of Go."""
    none = (0, 0, 0, 0, 0)
    if case == "setup":
        return 200, "poll_failed", (1, 1, 0, 0, 1)
    if case == "unauthorized":
        return 401, "missing_key", none
    if method == "GET" or path.endswith("/get_result_v2"):
        if case == "unsupported":
            return 404, "remote_id_unsupported" if path in GENERIC else "wrong_provider", none
        if path.endswith("/files/retrieve"):
            if case == "success":
                return 200, "stored_file", none
            return 404, "stored_failure_no_file", none
        return 200, "stored_success" if case == "success" else "stored_failure", none
    if path.endswith("/images/generations"):
        return {"success": (200, "image_url", (1, 0, 0, 1, 0)),
                "unsupported": (400, "image_unsupported", none),
                "upstream_failure": (502, "empty_delivery", (1, 0, 0, 0, 1))}[case]
    if case == "unsupported":
        return 422, "adapter_disabled", none
    if case == "upstream_failure":
        return 400, "submit_rejected", (1, 0, 0, 0, 1)
    reads = 1
    if "/ent/v2/" in path:
        reads = 4
    elif path.endswith(("/contents/generations/tasks", "/kling-4.0", "/v1/video_generation")):
        reads = 2
    return 200, "accepted", (1, 1, reads, 1, 0)


def report(routes, events):
    expected = {(plane, *route, case) for plane in PLANES.values() for route in routes for case in CASES}
    setup = {(plane, method, path, "setup") for plane in PLANES.values()
             for method, path in routes if method == "POST" and path in SETUP}
    names = [TEST] + [f"{TEST}/{name}" for name in PLANES]
    runs, passes, rows = Counter(), Counter(), {}
    for event in events:
        if event.get("Package") != PACKAGE:
            raise ValueError("unexpected package in replay")
        action, name = event["Action"], event.get("Test", "")
        if action in ("skip", "fail"):
            raise ValueError(f"{action} {name}")
        if action == "run":
            runs[name] += 1
        if action == "pass":
            if name and runs[name] != 1:
                raise ValueError(f"pass before run {name}")
            passes[name] += 1
        _, marker, payload = event.get("Output", "").partition(" VIDEO ")
        if not marker or action != "output":
            continue
        row = json.loads(payload)
        if name not in names[1:] or runs[name] != 1 or passes[name] or row.keys() != set(FIELDS):
            raise ValueError("unexpected video observation")
        plane = PLANES[name.split("/")[1]]
        key = plane, row["method"], row["path"], row["case"]
        if (key not in expected and key not in setup) or key in rows:
            raise ValueError(f"unexpected or repeated case {key}")
        observed = (row["http"], row["result"], tuple(row[f] for f in EFFECTS))
        if any(type(row[f]) is not int for f in ("http", *EFFECTS)) or observed != expected_row(*key[1:]):
            raise ValueError(f"wrong HTTP, outcome or dispatch/settlement totals for {key}")
        rows[key] = dict(transport=plane, reference=row["path"], **{k: row[k] for k in FIELDS})
    if runs != Counter(names) or passes != Counter(names + [""]) or rows.keys() != expected | setup:
        raise ValueError(f"incomplete replay: {len(rows.keys() & expected)}/{len(expected)} cases, "
                         f"{len(rows.keys() & setup)}/{len(setup)} fixtures, {len(passes)}/4 passes")
    return [rows[k] for k in sorted(expected)], [rows[k] for k in sorted(setup)]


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
               LAIAI_TEST_VIDEO_PROOF="1", GIN_MODE="release", GOWORK=str(ROOT / "go.work"),
               GOPROXY="off", GOTOOLCHAIN="local")
    return env


def evidence(entries, matrix, setup, events):
    for row in entries:
        path = row["公开路径"]
        row["状态"] = "合成回放通过"
        row["依据"] = "Gin、Caddy 各四类，详见 matrix.tsv"
        if path in GENERIC:
            row["依据"] += "。原入口不强制厂商，反例为拒绝用本地替身的上游号代替平台号"
        row["候选回归用例"] = TEST
        row["实测路径"] = path
        row["实测输入"] = "json" if row["方法"] == "POST" else "none"
        row["样本数"] = len(PLANES) * len(CASES)
    files = {"routes.tsv": tsv(entries), "matrix.tsv": tsv(matrix), "setup.tsv": tsv(setup),
             "events.jsonl": events}

    def totals(rows):
        return {f: sum(row[f] for row in rows) for f in EFFECTS}

    summary = dict(passed=True, references=len(entries), paths=len(entries), cases=len(matrix),
                   sources=Counter(r["来源"] for r in entries), transports=Counter(r["transport"] for r in matrix),
                   outcomes=Counter(r["case"] for r in matrix), effects=totals(matrix),
                   fixture_effects=totals(setup), total_effects=totals(matrix+setup),
                   files={name: hashlib.sha256(data).hexdigest() for name, data in files.items()})
    return files, summary


def verify(folder, out):
    manifest, entries, routes = inventory(folder)
    events = (out / "events.jsonl").read_bytes()
    matrix, setup = report(routes, [json.loads(line) for line in events.splitlines()])
    files, measured = evidence(entries, matrix, setup, events)
    recorded = json.loads((out / "summary.json").read_text(encoding="utf-8"))
    measured.update(scope="synthetic-loopback", reference=manifest["reference"],
                    inventory_candidate=manifest["candidate"], inventory_sha256=manifest["files"]["routes.tsv"])
    if any(recorded.get(k) != v for k, v in measured.items()):
        raise ValueError("recomputed summary differs from saved results")
    for name, data in files.items():
        if (out / name).read_bytes() != data:
            raise ValueError(f"{name} differs from events and inventory")
    print(f"{TEST} VERIFIED: {len(matrix)} cases, {len(setup)} fixtures")


def run(folder, out):
    env = local_env()
    manifest, entries, routes = inventory(folder)

    def check(*args):
        return subprocess.check_output(args, cwd=ROOT, env=env, text=True).strip()

    cmd = ["go", "test", "-p", "1", "-tags=sonic", "-race", "-count=1", "-timeout=4m",
           "-json", "-run", f"^{TEST}$", "./core/internal/server"]
    summary = dict(scope="synthetic-loopback", reference=manifest["reference"],
                   inventory_candidate=manifest["candidate"], inventory_sha256=manifest["files"]["routes.tsv"],
                   candidate=check("git", "rev-parse", "HEAD"), dirty=bool(check("git", "status", "--porcelain")),
                   go=check("go", "version"), caddy=check("caddy", "version"), command=cmd)
    out.mkdir(parents=True)
    proc = subprocess.run(cmd, cwd=ROOT, env=env, stdout=subprocess.PIPE)
    events = [json.loads(line) for line in proc.stdout.splitlines()]
    if proc.returncode:
        for event in events:
            if event["Action"] in ("output", "build-output") and " VIDEO " not in event["Output"]:
                print(event["Output"], end="", file=sys.stderr)
        raise ValueError("targeted go test failed")
    # Keep only the matrix observations and test status necessary for recomputation.
    selected = [e for e in events if e["Action"] in ("run", "pass", "fail", "skip")
                or " VIDEO " in e.get("Output", "")]
    matrix, setup = report(routes, selected)
    if check("git", "rev-parse", "HEAD") != summary["candidate"]:
        raise ValueError("candidate changed during replay")
    data = "".join(json.dumps(event) + "\n" for event in selected).encode("utf-8")
    files, measured = evidence(entries, matrix, setup, data)
    summary.update(measured)
    for name, raw in files.items():
        (out / name).write_bytes(raw)
    (out / "summary.json").write_text(json.dumps(summary, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")
    print(f"{TEST} PASS: {len(entries)} references, {len(matrix)} cases, {len(setup)} fixtures")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("inventory", type=Path)
    parser.add_argument("out", type=Path)
    parser.add_argument("--verify", action="store_true", help="recompute saved results without running Go")
    args = parser.parse_args()
    try:
        (verify if args.verify else run)(args.inventory, args.out)
    except (KeyError, OSError, ValueError, subprocess.CalledProcessError) as err:
        sys.exit(str(err))
