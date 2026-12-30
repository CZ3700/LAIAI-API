#!/usr/bin/env python3
"""Replay synthetic MJ/Suno requests and join observed cases to the E05 inventory."""
import argparse
from collections import Counter
import csv
import hashlib
import json
import os
from pathlib import Path
import subprocess
import sys
from urllib.parse import parse_qs, urlsplit

ROOT = Path(__file__).resolve().parents[3]
TEST = "TestE05CreativeTransportMatrix"
PIN = "0143253591179419b6a1a374ee8e350018dd6c66"
PLANES = {"gateway": "gin", "caddy": "caddy"}
CASES = ("success", "unauthorized", "unsupported", "upstream_failure")
FIELDS = ("method", "path", "case", "http", "result", "submits", "polls", "reads", "captured", "released")


def expand(path):
    if path.startswith("/:mode/mj/"):
        return [path.replace(":mode", mode) for mode in ("fast", "relax", "turbo")]
    if path == "/suno/submit/:action":
        return [path.replace(":action", action) for action in ("MUSIC", "LYRICS")]
    return [path]


def inventory(folder):
    manifest = json.loads((folder / "manifest.json").read_text(encoding="utf-8"))
    path = folder / "routes.tsv"
    digest = hashlib.sha256(path.read_bytes()).hexdigest()
    if manifest["reference"] != PIN or manifest["files"]["routes.tsv"] != digest:
        raise ValueError("reference or routes.tsv digest changed")
    with path.open(encoding="utf-8") as src:
        rows = [row for row in csv.DictReader(src, delimiter="\t")
                if row["来源"] == "sunoapi" or row["来源"] == "host"
                and row["公开路径"].startswith(("/mj/", "/:mode/mj/"))]
    routes = {}
    for row in rows:
        method, ref = row["方法"], row["公开路径"]
        for concrete in expand(ref):
            if (method, concrete) in routes:
                raise ValueError(f"duplicate route {method} {concrete}")
            routes[method, concrete] = (method, ref)
    if len(rows) != 35 or len(routes) != 68:
        raise ValueError("MJ/Suno inventory changed, review paths and actions")
    return manifest, rows, routes


def check_response(row):
    path, case = row["path"], row["case"]
    suno = path.startswith("/suno/")
    if case == "setup":
        expected = 200, "poll_failed"
    elif case == "unauthorized":
        expected = 401, "missing_key"
    elif "/submit/" in path or path.endswith("/insight-face/swap"):
        if case == "success":
            expected = 200, "success" if suno else "code_1"
        elif suno:
            expected = 400, "model_unavailable" if case == "unsupported" else "invalid_request"
        else:
            expected = 200, "code_4"
    elif "/image/" in path or path.endswith("/image-seed"):
        expected = {"success": (200, "text_marker" if "/image/" in path else "code_1"),
                    "unsupported": (404, "no_image"), "upstream_failure": (502, "upstream_503")}[case]
    elif case == "unsupported":
        expected = (200, "wrong_provider_filtered") if row["method"] == "POST" else (404, "wrong_provider")
    else:
        expected = 200, "stored_SUCCESS" if case == "success" else "stored_FAILURE"
    if (row["http"], row["result"]) != expected:
        raise ValueError(f"inconsistent HTTP or protocol result for {path} {case}")


def check_effects(row):
    path, case = row["path"], row["case"]
    submit = "/submit/" in path or path.endswith("/insight-face/swap")
    external_read = "/image/" in path or path.endswith("/image-seed")
    accepted, rejected = case == "success", case == "upstream_failure"
    dispatch = accepted or rejected
    if case == "setup":
        expected = (1, 1, 0, 0, 1)
    else:
        expected = (int(submit and dispatch), int(submit and accepted and not path.endswith("/upload-discord-images")),
                    int(external_read and dispatch), int(submit and accepted), int(submit and rejected))
    if any(type(row[k]) is not int for k in FIELDS[5:]) or tuple(row[k] for k in FIELDS[5:]) != expected:
        raise ValueError(f"inconsistent dispatch/settlement for {path} {case}")


def report(routes, events):
    expected = {(plane, *route, case) for plane in PLANES.values() for route in routes for case in CASES}
    setup = {(plane, method, path, "setup") for plane in PLANES.values() for method, path in routes
             if path.endswith(("/mj/submit/imagine", "/suno/submit/MUSIC"))}
    names = [TEST] + [f"{TEST}/{name}" for name in PLANES]
    runs, passes, rows = Counter(), Counter(), {}
    for event in events:
        action, name = event["Action"], event.get("Test", "")
        if action in ("skip", "fail"):
            raise ValueError(f"{action} {name}")
        if action == "run":
            runs[name] += 1
        if action == "pass":
            passes[name] += 1
        _, marker, payload = event.get("Output", "").partition(" CREATIVE ")
        if not marker or action != "output":
            continue
        row = json.loads(payload)
        if name not in names[1:] or row.keys() != set(FIELDS):
            raise ValueError("unexpected matrix event")
        plane = PLANES[name.split("/")[1]]
        key = plane, row["method"], row["path"], row["case"]
        if (key not in expected and key not in setup) or key in rows:
            raise ValueError(f"unexpected or repeated case {key}")
        check_response(row)
        check_effects(row)
        rows[key] = dict(transport=plane, reference=routes[key[1:3]][1], **row)
    if runs != Counter(names) or passes != Counter(names + [""]) or rows.keys() != expected | setup:
        raise ValueError(f"incomplete replay: {len(rows.keys() & expected)}/{len(expected)} cases, "
                         f"{len(rows.keys() & setup)}/{len(setup)} fixtures, {len(passes)}/4 passes")
    return [rows[k] for k in sorted(expected)], [rows[k] for k in sorted(setup)]


def tsv(path, rows):
    with path.open("x", encoding="utf-8", newline="") as dst:
        writer = csv.DictWriter(dst, fieldnames=rows[0].keys(), delimiter="\t", lineterminator="\n")
        writer.writeheader()
        writer.writerows(rows)


def run(folder, out):
    dsn = urlsplit(os.environ.get("LAIAI_PG_TEST_DSN", ""))
    host = parse_qs(dsn.query).get("host", [dsn.hostname or ""])[0]
    if not (host.startswith("/") or host in ("127.0.0.1", "::1", "localhost")):
        raise ValueError("LAIAI_PG_TEST_DSN must point to a disposable local test database")
    manifest, entries, routes = inventory(folder)
    out.mkdir(parents=True)
    env = {k: v for k, v in os.environ.items() if not k.startswith("LAIAI_")
           and k not in ("DATABASE_URL", "REDIS_URL")}
    env.update(LAIAI_PG_TEST_DSN=os.environ["LAIAI_PG_TEST_DSN"], LAIAI_TEST_CADDY="1",
               LAIAI_TEST_CREATIVE_MATRIX="1", GIN_MODE="release", GOWORK=str(ROOT / "go.work"),
               GOPROXY="off", GOTOOLCHAIN="local")
    cmd = ["go", "test", "-p", "1", "-tags=sonic", "-race", "-count=1", "-timeout=4m",
           "-json", "-run", f"^{TEST}$", "./core/internal/server"]
    proc = subprocess.run(cmd, cwd=ROOT, env=env, stdout=subprocess.PIPE)
    events = [json.loads(line) for line in proc.stdout.splitlines()]
    if proc.returncode:
        for event in events:
            if event["Action"] in ("output", "build-output") and " CREATIVE " not in event["Output"]:
                print(event["Output"], end="", file=sys.stderr)
        raise ValueError("targeted go test failed")
    matrix, setup = report(routes, events)
    for row in entries:
        row["状态"] = "合成回放通过"
        row["依据"] = "Gin、Caddy 各四类，详见 matrix.tsv"
        row["候选回归用例"] = TEST
        row["实测路径"] = ",".join(expand(row["公开路径"]))
        row["实测输入"] = "json" if row["方法"] == "POST" else "none"
        row["样本数"] = len(expand(row["公开路径"])) * len(PLANES) * len(CASES)
    tsv(out / "routes.tsv", entries)
    tsv(out / "matrix.tsv", matrix)
    tsv(out / "setup.tsv", setup)

    def totals(rows):
        return {field: sum(r[field] for r in rows) for field in FIELDS[5:]}

    def check(*args):
        return subprocess.check_output(args, cwd=ROOT, env=env, text=True).strip()

    summary = dict(scope="synthetic-loopback", reference=manifest["reference"],
                   inventory_candidate=manifest["candidate"], inventory_sha256=manifest["files"]["routes.tsv"],
                   candidate=check("git", "rev-parse", "HEAD"), dirty=bool(check("git", "status", "--porcelain")),
                   go=check("go", "version"), caddy=check("caddy", "version"), command=cmd, passed=True,
                   references=len(entries), paths=len(routes), cases=len(matrix),
                   transports=Counter(r["transport"] for r in matrix), outcomes=Counter(r["case"] for r in matrix),
                   effects=totals(matrix), fixture_effects=totals(setup), total_effects=totals(matrix+setup),
                   files={f: hashlib.sha256((out / f).read_bytes()).hexdigest()
                          for f in ("routes.tsv", "matrix.tsv", "setup.tsv")})
    (out / "summary.json").write_text(json.dumps(summary, indent=2) + "\n", encoding="utf-8")
    print(f"{TEST} PASS: {len(entries)} references, {len(routes)} paths, {len(matrix)} cases")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("inventory", type=Path)
    parser.add_argument("out", type=Path)
    args = parser.parse_args()
    try:
        run(args.inventory, args.out)
    except (OSError, ValueError, subprocess.CalledProcessError) as err:
        sys.exit(str(err))
