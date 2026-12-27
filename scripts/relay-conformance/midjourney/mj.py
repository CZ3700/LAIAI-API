"""Compare an isolated, fixed mj-proxy submission and lookup subset."""
import argparse
from contextlib import ExitStack
import json
from pathlib import Path
import re
import shutil
import subprocess
import sys
import tempfile
from urllib.parse import urlencode

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE.parent))
sys.path.insert(0, str(HERE.parent / "replay"))
from build import BASE, ENV, NEW, TOOLCHAIN, digest, fingerprint, require, revision, run, write_json  # noqa: E402
from cluster import clean_env, isolation  # noqa: E402
from upgrade.run import spawn_pg  # noqa: E402


CASES = {
    "imagine": ("", 1), "fast": ("/fast", 1), "relax": ("/relax", 1), "turbo": ("/turbo", 1),
    "queued": ("", 22), "existing": ("", 21), "refused": ("", 24), "full": ("", 23),
    "missing_id": ("", 1), "unauthorized": ("", 0), "invalid_json": ("", 0),
    "secret_auth": ("", 1), "fast_full": ("/fast", 23), "full_with_id": ("", 23),
    "fast_missing_id": ("/fast", 1), "full_positive_header": ("", 23), "last_imagine": ("", 1),
}
UNCERTAIN = {"missing_id", "fast_missing_id", "full_with_id", "full_positive_header"}
ARMS = {
    "laiai_base": ("laiai_base", "legacy"), "default": ("candidate", "legacy"),
    "configured": ("candidate", "creative"), "new_api_2": ("new_api", "reference"),
    "new_api_5": ("new_api", "reference"),
}
FIELDS = {"name", "posts", "gets", "exact", "http", "code", "local", "pending",
          "confirmed", "owner", "owner_id", "no_status", "separate", "clean"}


def parse(raw):
    def unique(pairs):
        result = dict(pairs)
        require(len(result) == len(pairs), "duplicate key")
        return result
    return json.loads(raw, object_pairs_hook=unique)


def judge(row):
    require(type(row) is dict and row.keys() == FIELDS, "invalid observation")
    name = row["name"]
    require(type(name) is str and name in CASES, "unknown scenario")
    for key in row.keys() - {"name"}:
        want = int if key in {"posts", "gets", "http", "code"} else bool
        require(type(row[key]) is want, "bad observer type")
    require(100 <= row["http"] <= 599 and 0 <= row["code"] <= 99999
            and min(row["posts"], row["gets"]) >= 0, "bad count or status")
    code = CASES[name][1]
    if not row["clean"] or not row["exact"] or row["gets"] > 1 or row["posts"] != int(code != 0):
        return "diff"
    if row["local"]:
        if not (row["owner_id"] and row["separate"]) or row["owner"] == row["no_status"]:
            return "diff"
        if row["owner"] and row["pending"] and not row["confirmed"] and name in UNCERTAIN:
            if row["http"] in (200, 202) and row["code"] in (1, 22):
                return "pending"
        if (code in (1, 21, 22) and name not in UNCERTAIN and row["confirmed"] and not row["pending"]
                and row["http"] == 200 and row["code"] in (1, code)):
            return "status_missing" if row["no_status"] else "pass"
        return "diff"
    if any(row[k] for k in ("owner", "owner_id", "no_status", "separate", "gets", "pending", "confirmed")):
        return "diff"
    if name == "unauthorized":
        return "pass" if row["http"] in (401, 403) else "diff"
    if name in ("full", "fast_full"):
        return "pass" if row["http"] == 200 and row["code"] == 23 else "diff"
    if name not in ("invalid_json", "refused"):
        return "diff"
    if row["code"] in (1, 21, 22):
        return "diff"
    if row["http"] in (400, 422) or row["http"] == 200 and row["code"] in (3, 4, 24):
        return "pass"
    return "diff"


def classify(rows):
    require(type(rows) is list and len(rows) == len(CASES), "incomplete suite")
    verdicts = [judge(row) for row in rows]
    require([row["name"] for row in rows] == list(CASES), "wrong case or order")
    return dict(zip(CASES, verdicts))


def cases():
    return [{"name": name, "mode": mode, "code": code} for name, (mode, code) in CASES.items()]


def source():
    paths = [HERE / "mj.py", HERE.parent / "upgrade/run.py", HERE.parent / "replay/build.py",
             HERE.parent / "replay/cluster.py", *sorted(HERE.glob("*.go.txt"))]
    return {str(p.relative_to(HERE.parent)): digest(p) for p in paths}


def capture(arm, checkout, commit, pg_bin):
    repo, fixture = ARMS[arm]
    require(revision(checkout, repo) == commit, "wrong revision")
    folder = "router" if repo == "new_api" else "core/internal/server"
    with tempfile.TemporaryDirectory(prefix="relay-mj-", dir="/tmp") as tmp, ExitStack() as stack:
        root = Path(tmp).resolve()
        cwd = root / folder
        cwd.mkdir(parents=True)
        shared = root / "common.go"
        package = b"router" if repo == "new_api" else b"server"
        shared.write_bytes((HERE / "common_test.go.txt").read_bytes().replace(
            b"package main\n", b"package " + package + b"\n", 1))
        files = {
            checkout / folder / "g2_mj_test.go": HERE / (fixture + "_test.go.txt"),
            checkout / folder / "g2_mj_common_test.go": shared,
        }
        require(not any(p.exists() for p in files), "overlay collision")
        write_json(root / "overlay.json", {"Replace": {str(k): str(v) for k, v in files.items()}})
        write_json(cwd / "cases.json", cases())
        exe = root / "mj.test"
        subprocess.run(["go", "test", "-c", "-tags=sonic", "-overlay", root / "overlay.json",
                        "-o", exe, "./" + folder], cwd=checkout, env=ENV, check=True, timeout=480)
        env = dict(clean_env(root), GIN_MODE="release", MJ_ARM=arm)
        if fixture == "creative":
            shutil.copytree(checkout / "migrations", root / "migrations")
            spawn_pg(root, pg_bin, stack)
            env["LAIAI_PG_TEST_DSN"] = "postgres://cutover@/postgres?" + urlencode(
                dict(host=str(root / "sock"), port=55432, sslmode="disable"))
        else:
            (root / "sock").mkdir()
        cmd = [*isolation(root, root, root), exe, "-test.run=^TestG2MJ(Comparison|Observer)$",
               "-test.count=1", "-test.timeout=90s"]
        result = subprocess.run(cmd, cwd=cwd, env=env, stdin=subprocess.DEVNULL,
                                stdout=subprocess.PIPE, stderr=subprocess.STDOUT, timeout=110)
        output = cwd / "observed.json"
        if result.returncode or not output.is_file():
            locations = re.findall(rb"[\w-]+\.go(?:\.txt)?:\d+", result.stdout)
            raise ValueError(f"{arm} probe failed {locations[-6:]}")
        require(revision(checkout, repo) == commit, "revision changed")
        rows = parse(output.read_bytes())
        classify(rows)
        return rows


def summary(bundle):
    require(bundle.keys() == {"plan", "observed"} and bundle["observed"].keys() == ARMS.keys(), "wrong arms")
    plan = bundle["plan"]
    require(re.fullmatch("[0-9a-f]{40}", plan["candidate"]) and
            fingerprint(plan) == fingerprint(make_plan(plan["candidate"])), "plan mismatch")
    matrix = {arm: classify(bundle["observed"][arm]) for arm in ARMS}
    lines = ["case\t" + "\t".join(ARMS)]
    for case in CASES:
        lines.append(case + "\t" + "\t".join(matrix[arm][case] for arm in ARMS))
    counts = {arm: {v: list(matrix[arm].values()).count(v) for v in ("pass", "pending", "status_missing", "diff")}
              for arm in ARMS}
    return {"counts": counts, "sha256": fingerprint(bundle)}, "\n".join(lines) + "\n"


def make_plan(candidate):
    return {"version": 2, "candidate": candidate, "new_api": NEW, "laiai_base": BASE,
            "toolchain": TOOLCHAIN, "cases": cases(), "arms": ARMS, "sources": source()}


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("directory", type=Path)
    parser.add_argument("--candidate", type=Path)
    parser.add_argument("--new-api", type=Path)
    parser.add_argument("--base", type=Path)
    parser.add_argument("--pg-bin", type=Path)
    args = parser.parse_args()
    root = args.directory.resolve()
    if any((args.candidate, args.new_api, args.base, args.pg_bin)):
        require(all((args.candidate, args.new_api, args.base, args.pg_bin)), "missing checkout or PostgreSQL")
        require(run("go", "env", "GOVERSION") == TOOLCHAIN, "wrong Go compiler")
        root.mkdir(parents=True, exist_ok=False)
        repos = {"candidate": args.candidate.resolve(), "new_api": args.new_api.resolve(),
                 "laiai_base": args.base.resolve()}
        plan = make_plan(revision(repos["candidate"], "candidate"))
        write_json(root / "plan.json", plan)
        for arm, (repo, _) in ARMS.items():
            rows = capture(arm, repos[repo], plan[repo], args.pg_bin.resolve())
            write_json(root / (arm + ".json"), rows)
        result, table = summary({"plan": plan, "observed": {
            arm: parse((root / (arm + ".json")).read_bytes()) for arm in ARMS}})
        write_json(root / "summary.json", result)
        (root / "matrix.tsv").write_text(table, encoding="utf-8")
    expected = {"plan.json", "summary.json", "matrix.tsv"} | {arm + ".json" for arm in ARMS}
    require({p.name for p in root.iterdir()} == expected, "unknown or missing files")
    plan = parse((root / "plan.json").read_bytes())
    obs = {arm: parse((root / (arm + ".json")).read_bytes()) for arm in ARMS}
    result, table = summary({"plan": plan, "observed": obs})
    require((root / "matrix.tsv").read_bytes() == table.encode() and
            fingerprint(parse((root / "summary.json").read_bytes())) == fingerprint(result),
            "observations differ from report")
    print(json.dumps(result, sort_keys=True))


if __name__ == "__main__":
    main()
