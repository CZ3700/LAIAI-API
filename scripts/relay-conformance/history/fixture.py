"""Isolate historical SQLite fixture changes without grading them as compatibility."""
import argparse
from collections import Counter
from hashlib import sha256
import json
from pathlib import Path
from tempfile import TemporaryDirectory

import history as h
import interrupted

SPEC = h.SNAPSHOTS["checkout-0fa5bc7e"]
FILE = "core/internal/server/server_test.go"
ARMS = ("base", "original", "uid", "users", "tables")
PINS = ("bb060e968f854e58186450071b112874eaa115728faac1fee6239cbdb43a4bc6",
        "d1886abc7478c3bc9327581a1a65b8f675b8514e9cc120c87d99a70e9ad87cdd")


def variants(legacy, modern):
    h.require(tuple(sha256(v).hexdigest() for v in (legacy, modern)) == PINS, "unpinned fixture")
    start, end = b"CREATE TABLE users (\n", b"CREATE TABLE org_members (\n"
    for source in (legacy, modern):
        h.require(source.count(start) == source.count(end) == 1, "ambiguous user schema")
    header, _, rest = legacy.partition(start)
    users, _, tail = rest.partition(end)
    before, _, rest = modern.partition(start)
    changed, _, after = rest.partition(end)
    h.require(header == before and tail == after and end in rest, "change outside schema")
    marker = b"    id INTEGER PRIMARY KEY AUTOINCREMENT,\n"
    uid = b"    uid TEXT UNIQUE,\n"
    h.require(users.count(marker) == 1 and uid not in users, "unexpected legacy users")
    full, sep, extra = changed.partition(b"CREATE TABLE user_kyc (\n")
    h.require(sep and full.count(uid) == 1 and full.count(b"CREATE TABLE") == 0
              and extra.count(b"CREATE TABLE") == 2
              and b"CREATE TABLE redemption_codes (\n" in extra
              and b"CREATE TABLE redemption_logs (\n" in extra, "unexpected plan schema")
    return dict(original=legacy, uid=header + start + users.replace(marker, marker + uid) + end + tail,
                users=header + start + full + end + tail, tables=modern)


def expected(tests, arm):
    return {key for key, path in tests.items() if arm == "base" or path not in h.RETIRED}


def read_run(path, run, keys):
    h.require(h.digest(path) == run["events"], "fixture archive changed")
    with path.open(encoding="utf-8") as f:
        return interrupted.diagnose((json.loads(line) for line in f), keys, run)


def summarize(tests, results):
    h.require(set(results) == set(ARMS), "wrong fixture arms")
    for arm, cases in results.items():
        h.require(set(cases) == expected(tests, arm), "different checkout tests")
    base = results["base"]
    comparisons = {a: h.compare(base, results[a], tests) for a in ARMS[1:]}
    observations, transitions = {}, Counter()
    matching_pass = dict.fromkeys(ARMS[2:], 0)
    for key in sorted(tests):
        row = [results[a][key]["status"] if key in results[a] else "not-built" for a in ARMS]
        observations[key] = row
        if row[:2] == ["pass", "interrupted"]:
            transitions["/".join(row[1:])] += 1
            for arm in matching_pass:
                if results[arm][key] == base[key]:
                    matching_pass[arm] += 1
    complete = all("interrupted" not in row for row in observations.values())
    return dict(arms=list(ARMS), complete=complete, observations=observations,
                transitions=dict(transitions), matching_pass=matching_pass, comparisons=comparisons)


def outcome(report):
    if not report["complete"]:
        return interrupted.INCOMPLETE
    return int(not report["comparisons"]["original"]["unchanged"])


def collect(out, base, pg, tests, old, new, files):
    go = h.run("go", "version")
    h.require(go.split()[2] == "go1.26.10", "use Go 1.26.10")
    manifest = dict(go=go, postgres=h.run(pg / "postgres", "--version"), runs={})
    out.mkdir(parents=True, exist_ok=False)
    for arm in ARMS:
        print("Collecting", arm, flush=True)
        target = out / (arm + ".jsonl")
        tree = base if arm == "base" else h.ROOT
        with TemporaryDirectory(prefix="fixture-", dir="/tmp") as tmp:
            folder = Path(tmp).resolve()
            view = old
            if arm in ARMS[2:]:
                fixture = folder / "server_test.go"
                fixture.write_bytes(files[arm])
                view = {**old, FILE: fixture}
                h.require(h.inventory(view, SPEC) == tests, "changed test inventory")
            state = h.execute(folder, tree, pg, view, new, target, arm != "base", separate=tests)
        manifest["runs"][arm] = dict(state, events=h.digest(target))
    return manifest


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--base", required=True, type=Path, help="checkout-0fa5bc7e source")
    parser.add_argument("--out", required=True, type=Path)
    mode = parser.add_mutually_exclusive_group(required=True)
    mode.add_argument("--pg-bin", type=Path)
    mode.add_argument("--verify", metavar="MANIFEST_SHA256")
    args = parser.parse_args()
    base, out = args.base.resolve(), args.out.resolve()

    def revisions():
        return dict(base=h.verify_source_tree(base, SPEC.commit), candidate=h.revision(h.ROOT, "candidate"))

    pins = revisions()
    old, new = h.sources(base), h.sources(h.ROOT)
    tests = h.inventory(old, SPEC)
    files = variants(old[FILE].read_bytes(), new[FILE].read_bytes())
    h.require(len(h.server_cases(tests)) == 355, "unexpected server cases")
    locked = dict(revisions=pins, tests=h.fingerprint(tests), arms=list(ARMS),
                  fixtures={k: sha256(v).hexdigest() for k, v in files.items()},
                  scripts={p: h.digest(h.HERE / p) for p in ("fixture.py", "history.py", "interrupted.py")})
    meta, report = out / "manifest.json", out / "summary.json"
    if args.verify is not None:
        h.require(h.digest(meta) == args.verify, "wrong manifest digest")
        manifest = json.loads(meta.read_bytes())
        h.require(manifest["locked"] == locked, "different source or fixture")
    else:
        manifest = collect(out, base, args.pg_bin.resolve(), tests, old, new, files)
        h.require(revisions() == pins, "source changed during capture")
        manifest["locked"] = locked
        h.write_json(meta, manifest)
    h.require(set(manifest["runs"]) == set(ARMS), "different fixture runs")
    results = {arm: read_run(out / (arm + ".jsonl"), run, expected(tests, arm))
               for arm, run in manifest["runs"].items()}
    result = dict(manifest=h.digest(meta), **summarize(tests, results))
    if args.verify is not None:
        h.require(result == json.loads(report.read_bytes()), "recomputed observations differ")
    else:
        h.write_json(report, result)
    print(json.dumps({key: result[key] for key in ("manifest", "complete", "transitions", "matching_pass")},
                     sort_keys=True))
    return outcome(result)


if __name__ == "__main__":
    raise SystemExit(main())
