"""Local provider-relay comparison. Number 61 is tested only for text Chat JSON."""
import argparse
from collections import Counter
import json
from pathlib import Path
import re
import shutil
import subprocess
import sys
import tempfile

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE.parent / "replay"))
from build import ENV, NEW, TOOLCHAIN, digest, fingerprint, require, revision, run, write_json  # noqa: E402
from cluster import clean_env, isolation  # noqa: E402

ARMS = ("candidate", "new_api")
MODES = ("sequence", "isolated")
FLAGS = ("route", "payload", "delivered", "rejected", "clean")


def scenarios():
    rows = []
    choice = {"index": 0, "finish_reason": "stop", "message": {"role": "assistant", "content": "never-deliver"}}

    def add(name, options, text="", tokens=2, **extra):
        reply = {"id": "chatcmpl-local", "object": "chat.completion", "model": "gpt-4o-mini", "created": 1700000000,
                 "choices": options, "usage": {"prompt_tokens": 3, "completion_tokens": tokens, "total_tokens": 3 + tokens}}
        reply.update(extra)
        rows.append(dict(name=name, body=json.dumps(reply, ensure_ascii=False, separators=(",", ":")),
                         expected=text, out=tokens))

    for name, label, tokens in (("json", "Y", 2), ("zero", "Z", 0), ("unicode", "薄雾 🌊", 2)):
        add(name, [dict(choice, message={"role": "assistant", "content": label})], label, tokens)
    add("empty", [])
    add("multiple", [choice, dict(choice, index=1)])
    add("nonzero", [dict(choice, index=1)])
    add("unfinished", [dict(choice, finish_reason=None)])
    add("error", [choice], error={"type": "upstream_error", "message": "fixture-choice-internal"})
    add("conflict", [choice], usage={"prompt_tokens": 3, "completion_tokens": 2, "total_tokens": 100})
    add("bad_count", [choice], usage={"prompt_tokens": 3, "completion_tokens": -1})
    add("mixed", [dict(choice, tool_calls=[{"type": "function"}])])
    add("wrong_role", [dict(choice, message={"role": "user", "content": "never-deliver"})])
    add("last", [dict(choice, message={"role": "assistant", "content": "Done"})], "Done")
    return rows


def classify(rows):
    require(type(rows) is list and len(rows) == len(scenarios()), "missing scenarios")
    outcomes = {}
    for row, case in zip(rows, scenarios()):
        require(set(row) == {"case", "status", "sends", *FLAGS} and row["case"] == case["name"], "wrong cases")
        require(type(row["sends"]) is int and row["sends"] >= 0 and
                type(row["status"]) is int and 100 <= row["status"] <= 599, "invalid counter")
        require(all(type(row[k]) is bool for k in FLAGS), "missing check flag")
        require(not row["delivered"] or (row["status"] == 200 and case["expected"]), "inconsistent delivery")
        require(not row["rejected"] or row["status"] >= 400, "inconsistent rejection")
        checks = ["route", "payload", "clean", "delivered" if case["expected"] else "rejected"]
        errors = [k for k in checks if not row[k]]
        if row["sends"] != 1:
            errors.append("dispatch_count")
        outcomes[row["case"]] = ",".join(errors) or "pass"
    return outcomes


def plan(commit):
    require(re.fullmatch("[0-9a-f]{40}", commit), "invalid commit")
    files = [HERE / "choice.py", HERE.parent / "replay/build.py", HERE.parent / "replay/cluster.py",
             *sorted(HERE.glob("*.go.txt"))]
    return {"version": 2, "candidate": commit, "new_api": NEW, "cases": scenarios(), "modes": list(MODES),
            "toolchain": TOOLCHAIN,
            "inputs": {str(p.relative_to(HERE.parent)): digest(p) for p in files}}


def capture(arm, repo, commit):
    require(revision(repo, arm) == commit, "commit differs")
    folder = Path("core/internal/server" if arm == "candidate" else "router")
    with tempfile.TemporaryDirectory(prefix="g2-declarative-", dir="/tmp") as tmp:
        root = Path(tmp).resolve()
        (root / "sock").mkdir()
        src = (HERE / "shared_test.go.txt").read_text()
        shared = root / "common.go"
        shared.write_text(src.replace("package main\n", "package " + folder.name + "\n", 1))
        files = {repo / folder / "g2_declarative_test.go": HERE / (arm + "_test.go.txt"),
                 repo / folder / "g2_declarative_common_test.go": shared}
        require(not any(p.exists() for p in files), "overlay collision")
        write_json(root / "overlay.json", {"Replace": {str(k): str(v) for k, v in files.items()}})
        exe = root / "choice.test"
        subprocess.run(["go", "test", "-c", "-tags=sonic", "-overlay", root / "overlay.json", "-o", exe,
                        "./" + str(folder)], cwd=repo, env=ENV, check=True, timeout=480)
        cmd = [*isolation(root, root, root), exe, "-test.run=^TestG2Choice$", "-test.count=1", "-test.timeout=90s"]

        def sample(tag, selection):
            parent = root / tag
            cwd = parent / folder
            cwd.mkdir(parents=True)
            if arm == "candidate":
                shutil.copytree(repo / "migrations", parent / "migrations")
            write_json(cwd / "cases.json", selection)
            env = dict(clean_env(parent), GIN_MODE="release")
            result = subprocess.run(cmd, cwd=cwd, env=env, stdin=subprocess.DEVNULL,
                                    stdout=subprocess.PIPE, stderr=subprocess.STDOUT, timeout=110)
            output = cwd / "observed.json"
            if result.returncode or not output.is_file():
                locations = re.findall(rb"[\w-]+\.go(?:\.txt)?:\d+", result.stdout)
                raise ValueError(f"{arm} probe {tag} failed {locations[-6:]}")
            rows = json.loads(output.read_bytes())
            require([r["case"] for r in rows] == [s["name"] for s in selection], "case mismatch")
            return rows

        data = {"binary": digest(exe), "sequence": sample("sequence", scenarios()),
                "isolated": [sample(str(i), [s])[0] for i, s in enumerate(scenarios())]}
        for mode in MODES:
            classify(data[mode])
        require(revision(repo, arm) == commit, "revision changed")
        return data


def summary(bundle):
    require(bundle.keys() == {"plan", *ARMS}, "wrong arms")
    require(fingerprint(plan(bundle["plan"]["candidate"])) == fingerprint(bundle["plan"]), "input mismatch")
    for arm in ARMS:
        require(bundle[arm].keys() == {"binary", *MODES} and re.fullmatch("[a-f0-9]{64}", bundle[arm]["binary"]),
                "binary digest required")
    totals = {}
    data = ["mode\tcase\tcandidate\tnew_api\tcandidate_http\tnew_api_http\tcandidate_sends\tnew_api_sends"]
    for mode in MODES:
        matrix = {arm: classify(bundle[arm][mode]) for arm in ARMS}
        totals[mode] = {arm: dict(Counter(matrix[arm].values())) for arm in ARMS}
        for i, case in enumerate(scenarios()):
            name = case["name"]
            parts = [matrix[arm][name] for arm in ARMS]
            parts.extend(str(bundle[arm][mode][i][k]) for k in ("status", "sends") for arm in ARMS)
            data.append("\t".join([mode, name] + parts))
    report = {"counts": totals,
              "sha256": fingerprint(bundle), "scope": "declarative text chat only; no task or streaming inference"}
    return report, "\n".join(data) + "\n"


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("directory", type=Path)
    parser.add_argument("--candidate", type=Path)
    parser.add_argument("--new-api", type=Path)
    args = parser.parse_args()
    out = args.directory.resolve()
    if args.candidate or args.new_api:
        require(args.candidate and args.new_api, "two pinned checkouts required")
        require(run("go", "env", "GOVERSION") == TOOLCHAIN, "wrong toolchain")
        sources = {"candidate": args.candidate.resolve(), "new_api": args.new_api.resolve()}
        definition = plan(revision(sources["candidate"], "candidate"))
        out.mkdir(mode=0o700)
        write_json(out / "plan.json", definition)
        for arm in ARMS:
            record = capture(arm, sources[arm], definition[arm])
            write_json(out / (arm + ".json"), record)
            for mode in MODES:
                print(arm, mode, classify(record[mode]), flush=True)

    def parse(path):
        def unique(pairs):
            require(len(dict(pairs)) == len(pairs), "duplicate member")
            return dict(pairs)
        return json.loads(path.read_bytes(), object_pairs_hook=unique)

    result, matrix = summary({k: parse(out / (k + ".json")) for k in ("plan", *ARMS)})
    if args.candidate:
        write_json(out / "summary.json", result)
        (out / "matrix.tsv").write_bytes(matrix.encode())
    require({p.name for p in out.iterdir()} == {"candidate.json", "new_api.json", "plan.json",
                                                 "summary.json", "matrix.tsv"}, "unexpected evidence")
    require(fingerprint(result) == fingerprint(parse(out / "summary.json")) and
            matrix.encode() == (out / "matrix.tsv").read_bytes(), "observation mismatch")
    print(json.dumps(result, sort_keys=True))


if __name__ == "__main__":
    main()
