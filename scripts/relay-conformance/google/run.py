#!/usr/bin/env python3
"""Join measured Google and Vertex AI operations to the offline E05 inventory."""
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
PIN = "0143253591179419b6a1a374ee8e350018dd6c66"
PACKAGE = "github.com/laiai/laiai-next/core/internal/server"
TEST = "TestE05GoogleTransportMatrix"
PLANES = {"gateway": "gin", "caddy": "caddy"}
CASES = ("success", "unauthorized", "unsupported", "upstream_failure")
EFFECTS = ("submits", "polls", "reads", "captured", "released")
FIELDS = {"method", "path", "case", "http", "result", *EFFECTS}
MARKER = " GOOGLE_MATRIX "


def references():
    """Require the exact version, alias, method and action of each reference."""
    for alias in ("", "/google"):
        base = alias + "/v1beta/models/:model"
        yield "google", "POST", base, "predictLongRunning"
        yield "google", "GET", base + "/operations/:task_id", "operation"
    for alias in ("", "/vertex-ai"):
        for version in ("v1", "v1beta1"):
            base = f"{alias}/{version}/projects/:project/locations/:location/publishers/google/models/:model"
            yield "vertex-ai", "POST", base, "modelMethod"


def expand(row):
    path = row["公开路径"].replace(":model", "seedance-test")
    if row["方法"] == "GET":
        return [path]
    path = path.replace(":project", "-").replace(":location", "global")
    paths = [path + ":predictLongRunning"]
    if row["来源"] == "vertex-ai":
        paths.append(path + ":fetchPredictOperation")
    return paths


def inventory(folder):
    manifest = json.loads((folder / "manifest.json").read_text(encoding="utf-8"))
    path = folder / "routes.tsv"
    if manifest["reference"] != PIN or manifest["files"]["routes.tsv"] != hashlib.sha256(path.read_bytes()).hexdigest():
        raise ValueError("reference or routes.tsv digest changed")
    with path.open(encoding="utf-8", newline="") as src:
        entries = [row for row in csv.DictReader(src, delimiter="\t") if row["来源"] in ("google", "vertex-ai")]
    actual = Counter((r["来源"], r["方法"], r["公开路径"], r["操作或处理器"]) for r in entries)
    if actual != Counter(references()):
        raise ValueError("Google/Vertex inventory changed, review methods, paths and actions")
    routes = {(r["方法"], p): (r["来源"], r["公开路径"]) for r in entries for p in expand(r)}
    if len(routes) != 12:
        raise ValueError("Google/Vertex alias or action collision")
    return manifest, entries, routes


def check_observation(row, family):
    vertex = family == "vertex-ai"
    zero = (0, 0, 0, 0, 0)
    contract = {"unauthorized": (401, "missing_key", *zero)}
    if row["path"].endswith(":predictLongRunning"):
        contract.update(success=(200, "accepted", 1, 2 if vertex else 1, 0 if vertex else 1, 1, 0),
                        unsupported=(400, "model_unavailable", *zero),
                        upstream_failure=(400, "submit_rejected", 1, 0, 0, 0, 1),
                        setup=(200, "poll_failed", 1, 1, 0, 0, 1))
    else:
        contract.update(success=(200, "stored_success", *zero),
                        unsupported=(404, "wrong_resource", *zero),
                        upstream_failure=(200, "stored_failure", *zero))
    observed = tuple(row[k] for k in ("http", "result", *EFFECTS))
    if any(type(row[k]) is not int for k in ("http", *EFFECTS)) or observed != contract[row["case"]]:
        raise ValueError(f"inconsistent response or effects on {row['path']} {row['case']}")


def report(routes, events):
    expected = {(plane, *route, case) for plane in PLANES.values() for route in routes for case in CASES}
    setup = {(plane, method, path, "setup") for plane in PLANES.values() for method, path in routes
             if path.endswith(":predictLongRunning")}
    names = [TEST]
    planes = {}
    for family in ("google", "vertex-ai"):
        parent = f"{TEST}/{family}"
        names.append(parent)
        for name, plane in PLANES.items():
            planes[f"{parent}/{name}"] = (family, plane)
    names.extend(planes)
    runs, passes, rows = Counter(), Counter(), {}
    for event in events:
        action, name = event["Action"], event.get("Test", "")
        if action in ("skip", "fail"):
            raise ValueError(f"{action} {name}")
        if event.get("Package") != PACKAGE:
            raise ValueError("unexpected Go package")
        if action == "run":
            runs[name] += 1
        if action == "pass":
            passes[name] += 1
        _, marker, payload = event.get("Output", "").partition(MARKER)
        if not marker or action != "output":
            continue
        row = json.loads(payload)
        if name not in planes or not isinstance(row, dict) or row.keys() != FIELDS:
            raise ValueError("unexpected Google proof event")
        family, plane = planes[name]
        key = plane, row["method"], row["path"], row["case"]
        if (key not in expected and key not in setup) or key in rows:
            raise ValueError(f"unexpected or repeated case {key}")
        owner, ref = routes[key[1:3]]
        if owner != family:
            raise ValueError(f"fixture mismatch for {key}")
        check_observation(row, family)
        rows[key] = dict(transport=plane, reference=ref, **row)
    if runs != Counter(names) or passes != Counter(names + [""]) or rows.keys() != expected | setup:
        raise ValueError(f"incomplete replay: {len(rows.keys() & expected)}/{len(expected)} cases, "
                         f"{len(rows.keys() & setup)}/{len(setup)} fixtures, {len(passes)}/{len(names)+1} passes")
    return [rows[k] for k in sorted(expected)], [rows[k] for k in sorted(setup)]


def local_env(raw):
    dsn = urlsplit(raw)
    query = parse_qs(dsn.query, keep_blank_values=True)
    host = query.get("host", [dsn.hostname or ""])[0]
    if (dsn.scheme not in ("postgres", "postgresql") or len(query.get("host", [])) > 1
            or "service" in query or "hostaddr" in query or "," in host
            or not (host.startswith("/") or host in ("127.0.0.1", "::1", "localhost"))):
        raise ValueError("LAIAI_PG_TEST_DSN must point to a disposable local test database")
    env = {k: v for k, v in os.environ.items() if not k.startswith(("LAIAI_", "PG"))
           and k not in ("DATABASE_URL", "REDIS_URL")}
    env.update(LAIAI_PG_TEST_DSN=raw, LAIAI_TEST_CADDY="1", LAIAI_TEST_GOOGLE_PROOF="1",
               GIN_MODE="release", GOWORK=str(ROOT / "go.work"), GOPROXY="off", GOTOOLCHAIN="local")
    return env


def tsv(rows):
    buf = io.StringIO()
    writer = csv.DictWriter(buf, fieldnames=rows[0].keys(), delimiter="\t", lineterminator="\n")
    writer.writeheader()
    writer.writerows(rows)
    return buf.getvalue().encode()


def evidence(events):
    """Retain only validated observations and test outcomes, never full Go logs."""
    lines = []
    for event in events:
        row = {k: event[k] for k in ("Action", "Package", "Test") if k in event}
        if row["Action"] == "output" and MARKER in event["Output"]:
            payload = json.loads(event["Output"].partition(MARKER)[2])
            row["Output"] = MARKER + json.dumps(payload)
        elif row["Action"] not in ("pass", "run"):
            continue
        lines.append(json.dumps(row) + "\n")
    return "".join(lines).encode()


def render(info, entries, routes, events):
    matrix, setup = report(routes, events)
    measured = []
    for ref in entries:
        paths = expand(ref)
        row = dict(ref)
        row["状态"] = "合成回放通过"
        row["依据"] = "Gin、Caddy 各四类，详见 matrix.tsv"
        row["候选回归用例"] = TEST
        row["实测路径"] = ",".join(paths)
        row["实测输入"] = "json" if row["方法"] == "POST" else "none"
        row["样本数"] = len(paths) * len(PLANES) * len(CASES)
        measured.append(row)
    files = {"routes.tsv": tsv(measured), "matrix.tsv": tsv(matrix), "setup.tsv": tsv(setup),
             "events.jsonl": evidence(events)}

    def totals(rows):
        return {field: sum(row[field] for row in rows) for field in EFFECTS}

    summary = dict(scope="synthetic-loopback", reference=info["reference"],
                   inventory_candidate=info["candidate"], inventory_sha256=info["files"]["routes.tsv"],
                   passed=True, references=len(entries), paths=len(routes), cases=len(matrix),
                   transports=Counter(r["transport"] for r in matrix), outcomes=Counter(r["case"] for r in matrix),
                   effects=totals(matrix), fixture_effects=totals(setup), total_effects=totals(matrix + setup),
                   files={name: hashlib.sha256(data).hexdigest() for name, data in files.items()})
    return summary, files


def write_results(out, info, entries, routes, events, metadata):
    summary, files = render(info, entries, routes, events)
    for name, data in files.items():
        with (out / name).open("xb") as dst:
            dst.write(data)
    with (out / "summary.json").open("x", encoding="utf-8") as dst:
        dst.write(json.dumps({**metadata, **summary}, indent=2) + "\n")


def verify(out, info, entries, routes):
    events = [json.loads(line) for line in (out / "events.jsonl").read_bytes().splitlines()]
    summary, files = render(info, entries, routes, events)
    saved = json.loads((out / "summary.json").read_bytes())
    for key, value in summary.items():
        if saved.get(key) != value:
            raise ValueError(f"summary mismatch: {key}")
    for name, data in files.items():
        if (out / name).read_bytes() != data:
            raise ValueError(f"observations disagree with {name}")
    return summary


def run(folder, out, offline=False):
    info, entries, routes = inventory(folder)
    if offline:
        return verify(out, info, entries, routes)
    env = local_env(os.environ.get("LAIAI_PG_TEST_DSN", ""))
    out.mkdir(parents=True)

    def check(*args):
        return subprocess.check_output(args, cwd=ROOT, env=env, text=True).strip()

    cmd = ["go", "test", "-p", "1", "-tags=sonic", "-race", "-count=1", "-timeout=4m",
           "-json", "-run", f"^{TEST}$", "./core/internal/server"]
    metadata = dict(candidate=check("git", "rev-parse", "HEAD"), dirty=bool(check("git", "status", "--porcelain")),
                    go=check("go", "version"), caddy=check("caddy", "version"), command=cmd)
    proc = subprocess.run(cmd, cwd=ROOT, env=env, stdout=subprocess.PIPE)
    events = [json.loads(line) for line in proc.stdout.splitlines()]
    if proc.returncode:
        for event in events:
            output = event.get("Output", "")
            if output and MARKER not in output:
                print(output, end="", file=sys.stderr)
        raise ValueError("targeted Go test failed")
    if check("git", "rev-parse", "HEAD") != metadata["candidate"]:
        raise ValueError("candidate changed during replay")
    metadata["dirty"] |= bool(check("git", "status", "--porcelain"))
    write_results(out, info, entries, routes, events, metadata)
    return verify(out, info, entries, routes)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("inventory", type=Path)
    parser.add_argument("out", type=Path)
    parser.add_argument("--verify", action="store_true", help="recompute existing results without starting services")
    args = parser.parse_args()
    try:
        result = run(args.inventory, args.out, args.verify)
        print(f"{TEST} PASS: {result['references']} references, {result['paths']} paths, {result['cases']} cases")
    except (OSError, KeyError, ValueError, subprocess.CalledProcessError) as err:
        sys.exit(str(err))
