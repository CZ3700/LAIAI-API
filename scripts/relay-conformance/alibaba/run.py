#!/usr/bin/env python3
"""Exercise the asynchronous Alibaba entries against loopback Gin, Caddy and PostgreSQL."""
import argparse
from collections import Counter
import csv
import hashlib
import json
import os
from pathlib import Path
import subprocess
import sys

ROOT = Path(__file__).resolve().parents[3]
TEST = "TestE05AlibabaTransportMatrix"
PIN = "0143253591179419b6a1a374ee8e350018dd6c66"
PLANES = {"gateway": "gin", "caddy": "caddy"}
CASES = ("success", "unauthorized", "unsupported", "upstream_failure")
EFFECTS = ("submits", "polls", "reads", "captured", "released")
FIELDS = ("method", "path", "case", "http", "result", *EFFECTS)


def digest(path):
    return hashlib.sha256(path.read_bytes()).hexdigest()


def inventory(folder):
    manifest = json.loads((folder / "manifest.json").read_text(encoding="utf-8"))
    table = folder / "routes.tsv"
    if manifest["reference"] != PIN or manifest["files"]["routes.tsv"] != digest(table):
        raise ValueError("reference or routes.tsv digest changed")
    with table.open(encoding="utf-8", newline="") as src:
        rows = [r for r in csv.DictReader(src, delimiter="\t") if r["来源"] == "alibaba"]
    routes = {(r["方法"], r["公开路径"]): r["操作或处理器"] for r in rows}
    expected = {}
    for prefix in ("", "/ali", "/alibaba"):
        base = prefix + "/api/v1/"
        expected["GET", base + "tasks/:task_id"] = "taskStatus"
        for path in ("image-generation/generation", "text2image/image-synthesis",
                     "image2image/image-synthesis", "multimodal-generation/generation"):
            expected["POST", base + "services/aigc/" + path] = "createImageTask"
        for path in ("video-generation/video-synthesis", "image2video/video-synthesis"):
            expected["POST", base + "services/aigc/" + path] = "createVideoTask"
    if len(rows) != len(expected) or routes != expected:
        raise ValueError("Alibaba inventory changed, review paths and operations")
    return manifest, rows, routes


def check(row, operation):
    # HTTP, decoded result, submits, worker polls, artifact reads, captures, releases.
    if row["case"] == "unauthorized":
        expected = 401, "missing_key", 0, 0, 0, 0, 0
    elif operation == "taskStatus":
        status, result = {"success": (200, "stored_SUCCEEDED"), "unsupported": (404, "remote_id_hidden"),
                          "upstream_failure": (200, "stored_FAILED")}[row["case"]]
        expected = status, result, 0, 0, 0, 0, 0
    else:
        reads = 2 if operation == "createImageTask" else 1
        expected = {"success": (200, "PENDING_to_SUCCEEDED", 1, 1, reads, 1, 0),
                    "unsupported": (422, "adapter_disabled", 0, 0, 0, 0, 0),
                    "upstream_failure": (400, "submit_rejected", 1, 0, 0, 0, 1),
                    "setup": (200, "poll_failed", 1, 1, 0, 0, 1)}[row["case"]]
    if tuple(row[k] for k in FIELDS[3:]) != expected or any(type(row[k]) is not int for k in ("http", *EFFECTS)):
        raise ValueError(f"inconsistent HTTP, protocol or effects: {row['path']} {row['case']}")


def report(routes, events):
    expected = {(plane, *route, case) for plane in PLANES.values() for route in routes for case in CASES}
    setup = {(plane, method, path, "setup") for plane in PLANES.values() for method, path in routes if method == "POST"}
    tests = {TEST + "/" + name: plane for name, plane in PLANES.items()}
    runs, passes, rows = Counter(), Counter(), {}
    for event in events:
        name, action = event.get("Test", ""), event["Action"]
        if action in ("fail", "skip"):
            raise ValueError(f"{action} {name}")
        if action == "run":
            runs[name] += 1
        if action == "pass":
            passes[name] += 1
        _, marker, data = event.get("Output", "").partition(" ALIBABA ")
        if action != "output" or not marker:
            continue
        row = json.loads(data)
        if name not in tests or row.keys() != set(FIELDS):
            raise ValueError("unexpected proof event")
        key = tests[name], row["method"], row["path"], row["case"]
        if (key not in expected and key not in setup) or key in rows:
            raise ValueError(f"unexpected or repeated sample {key}")
        check(row, routes[key[1:3]])
        rows[key] = dict(transport=tests[name], reference=row["path"], **row)
    if runs != Counter([TEST, *tests]) or passes != Counter(["", TEST, *tests]) or rows.keys() != expected | setup:
        raise ValueError(f"incomplete run: {len(rows.keys() & expected)}/{len(expected)} samples, "
                         f"{len(rows.keys() & setup)}/{len(setup)} fixtures, {len(passes)}/4 passes")
    return [rows[k] for k in sorted(expected)], [rows[k] for k in sorted(setup)]


def tsv(path, rows):
    with path.open("x", encoding="utf-8", newline="") as dst:
        writer = csv.DictWriter(dst, fieldnames=rows[0].keys(), delimiter="\t", lineterminator="\n")
        writer.writeheader()
        writer.writerows(rows)


def totals(rows):
    return {k: sum(r[k] for r in rows) for k in EFFECTS}


def run(folder, out):
    if not os.getenv("LAIAI_PG_TEST_DSN"):
        raise ValueError("LAIAI_PG_TEST_DSN must point to a disposable local test database")
    manifest, entries, routes = inventory(folder)
    out.mkdir(parents=True)
    env = {k: v for k, v in os.environ.items() if not k.startswith(("LAIAI_", "PG"))
           and k not in ("DATABASE_URL", "REDIS_URL")}
    env.update(LAIAI_PG_TEST_DSN=os.environ["LAIAI_PG_TEST_DSN"], LAIAI_TEST_CADDY="1",
               LAIAI_TEST_ALIBABA_MATRIX="1", GIN_MODE="release", GOWORK=str(ROOT / "go.work"),
               GOPROXY="off", GOTOOLCHAIN="local")

    def version(*args):
        return subprocess.check_output(args, cwd=ROOT, env=env, text=True).strip()

    candidate, dirty = version("git", "rev-parse", "HEAD"), bool(version("git", "status", "--porcelain"))
    cmd = ["go", "test", "-p", "1", "-tags=sonic", "-race", "-count=1", "-timeout=4m",
           "-json", "-run", f"^{TEST}$", "./core/internal/server"]
    proc = subprocess.run(cmd, cwd=ROOT, env=env, stdout=subprocess.PIPE)
    events = [json.loads(line) for line in proc.stdout.splitlines()]
    if proc.returncode:
        for event in events:
            if event["Action"] in ("output", "build-output") and " ALIBABA " not in event["Output"]:
                print(event["Output"], end="", file=sys.stderr)
        raise ValueError("Alibaba transport test failed")
    matrix, setup = report(routes, events)
    if candidate != version("git", "rev-parse", "HEAD") or dirty != bool(version("git", "status", "--porcelain")):
        raise ValueError("checkout changed during replay")
    for entry in entries:
        entry["状态"] = "合成回放通过"
        entry["依据"] = "Gin、Caddy 各四类。创建仅验证异步。查询仅验证本地读取。详见 matrix.tsv"
        entry["候选回归用例"] = TEST
        entry["实测路径"] = entry["公开路径"]
        entry["实测输入"] = "json" if entry["方法"] == "POST" else "none"
        entry["样本数"] = len(PLANES) * len(CASES)
    files = {"routes.tsv": entries, "matrix.tsv": matrix, "setup.tsv": setup}
    for name, rows in files.items():
        tsv(out / name, rows)
    summary = dict(scope="synthetic-loopback", reference=manifest["reference"],
                   inventory_candidate=manifest["candidate"], inventory_sha256=manifest["files"]["routes.tsv"],
                   candidate=candidate, dirty=dirty, go=version("go", "version"), caddy=version("caddy", "version"),
                   command=cmd, passed=True, references=len(entries), paths=len(routes), cases=len(matrix),
                   transports=Counter(r["transport"] for r in matrix), outcomes=Counter(r["case"] for r in matrix),
                   effects=totals(matrix), fixture_effects=totals(setup), total_effects=totals(matrix + setup),
                   files={f: digest(out / f) for f in files})
    (out / "summary.json").write_text(json.dumps(summary, indent=2) + "\n", encoding="utf-8")
    print(f"{TEST} PASS: {len(entries)} references, {len(routes)} paths, {len(matrix)} cases, {len(setup)} fixtures")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("inventory", type=Path)
    parser.add_argument("out", type=Path)
    args = parser.parse_args()
    try:
        run(args.inventory, args.out)
    except (KeyError, OSError, ValueError, subprocess.CalledProcessError) as err:
        sys.exit(str(err))
