"""Pair the complete tests of a pinned LAIAI revision with their isolated replay."""
import argparse
from collections import Counter
from contextlib import ExitStack
from itertools import islice
import json
from pathlib import Path
import re
import shlex
import subprocess
import sys
from tempfile import TemporaryDirectory
from typing import NamedTuple
from urllib.parse import urlencode

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE.parent))
from upgrade.run import spawn_pg
from build import BASE, ENV, ROOT, digest, fingerprint, require, revision, run, verify_source_tree, write_json
from cluster import isolation

RELAY = "core/internal/relay/"
RETIRED = {RELAY + name + "_test.go" for name in (
    "affinity", "breaker", "ratelimit_createrpm", "ratelimit_p22", "tpm")}
WARMUP = RELAY + "bench_perf_test.go"
MODULE = "github.com/laiai/laiai-next/"
END = {"pass", "skip", "fail"}


class Snapshot(NamedTuple):
    commit: str
    files: int
    tests: int
    inventory_hash: str


SNAPSHOTS = {
    "original": Snapshot(
        BASE, 208, 798,
        "2d649838ef147a5cdf11282290dccdb15ed8b6749f6e8e896d1d21f05bd40adf"),
    "checkout-0fa5bc7e": Snapshot(
        "0fa5bc7e3863eb3070eed2dd1d0b2a0042d67cd2", 205, 788,
        "c8c856e75fe7b7ad09af15e0beb16447b1088a1d69cbbdfa9190448b5d19f916"),
    "main-d1d265d2": Snapshot(
        "d1d265d29bcda823d6dd62e5a1f04091dc197175", 210, 802,
        "9f1ec2c370218b96d3a59c288c3a6f2d0a72034b42f0dd952c28f1e13475703c"),
}


def support(path):
    if path in RETIRED:
        return "retired-api"
    return "old-warmup" if path == WARMUP else "original"


def sources(tree):
    return {str(p.relative_to(tree)): p for module in ("core", "relay")
            for p in (tree / module).rglob("*_test.go")}


def inventory(files, spec=SNAPSHOTS["original"]):
    # No build tags, fuzzers or examples in these pinned snapshots.
    tests = {}
    for name, path in sorted(files.items()):
        package = MODULE + name.rsplit("/", 1)[0]
        for f in re.findall(r"^func (Test[A-Z0-9_]\w*)\(", path.read_text(), re.M):
            key = package + ":" + f
            require(key not in tests, "duplicate legacy test " + key)
            tests[key] = name
    require(len(files) == spec.files and len(tests) == spec.tests, "unexpected legacy inventory")
    require(fingerprint(tests) == spec.inventory_hash, "legacy inventory digest mismatch")
    require(Counter(map(support, tests.values())) == {
        "original": spec.tests - 23, "retired-api": 16, "old-warmup": 7}, "legacy groups changed")
    return tests


def overlay(folder, old, new):
    # Omit new tests. Restore the *whole* old file, including its helpers.
    mapping = {str(ROOT / key): str(old[key]) if key in old and key not in RETIRED else ""
               for key in sorted(old.keys() | new.keys())}
    source = (old[WARMUP].parent / "adapter.go").read_text()
    constant = "const sseWatchdogShards = 8"
    require(constant in source.splitlines(), "expected legacy warm-up constant")
    fixture = folder / "warmup_test.go"
    fixture.write_text("package relay\n\n" + constant + "\n")
    dst = str(ROOT / RELAY / "history_warmup_only_test.go")
    require(dst not in mapping, "warm-up fixture collides with a tracked file")
    mapping[dst] = str(fixture)
    path = folder / "overlay.json"
    write_json(path, {"Replace": mapping})
    return path


def preserve(event):
    # Test output includes synthetic credentials and request content. Never archive it.
    if event.get("Action") in END | {"start", "run"}:
        return {key: event.get(key, "") for key in ("Package", "Test", "Action")}
    return None


def grade(records, expected, code):
    packages, cases, subs = {}, {}, {}
    for record in records:
        require(record == preserve(record), "unrecognized event")
        pkg, test, action = (record[x] for x in ("Package", "Test", "Action"))
        require(pkg.startswith(MODULE) and type(test) is str, "unexpected test producer")
        if action == "start":
            require(not test and pkg not in packages, "duplicate package")
            packages[pkg] = "active"
            continue
        require(packages.get(pkg) == "active", "package never started or already complete")
        if not test:
            require(action in END, "missing package result")
            packages[pkg] = action
            continue
        top, _, child = test.partition("/")
        key = pkg + ":" + top
        require(key in expected, "unregistered test " + key)
        if child:
            require(cases.get(key) == "run", "child outside parent run")
            target, name = subs, (key, child)
        else:
            target, name = cases, key
        if action == "run":
            require(name not in target, "duplicate test start")
        else:
            require(action in END and target.get(name) == "run", "test did not run exactly once")
        target[name] = action
    require(set(cases) == expected, "unobserved tests: " + str(sorted(expected - cases.keys())[:5]))
    require(all(s in END for s in [*packages.values(), *cases.values(), *subs.values()]),
            "interrupted suite")
    failed = {k.split(":", 1)[0] for k, status in cases.items() if status == "fail"}
    require(failed == {p for p, a in packages.items() if a == "fail"}, "unexplained package failure")
    require(code == int(bool(failed)), "go test exit disagrees with event stream")
    result = {}
    for k, status in sorted(cases.items()):
        require(packages[k.split(":", 1)[0]] != "skip", "test in skipped package")
        result[k] = dict(status=status, skipped=[], failures=[], children=set())
    for (k, name), status in sorted(subs.items()):
        result[k]["children"].add(name)
        if status == "fail":
            require(cases[k] == "fail", "failure hidden by successful parent")
            result[k]["failures"].append(name)
        if status == "skip":
            result[k]["skipped"].append(name)
            if cases[k] == "pass":
                result[k]["status"] = "skip"
    return result


def compare(base, candidate, files):
    rows, counts = [], Counter()
    unchanged = True
    for key, path in sorted(files.items()):
        before, after = base[key], candidate.get(key, {"status": "not-built"})
        first, last = before["status"], after["status"]
        old_children, new_children = before["children"], after.get("children", set())
        unchanged &= first == last == "pass" and old_children == new_children
        counts[first + "/" + last] += 1
        rows.append(dict(path=path, test=key.split(":", 1)[1], support=support(path),
                         baseline=first, candidate=last,
                         missing_children=sorted(old_children - new_children),
                         added_children=sorted(new_children - old_children),
                         old_exceptions=before["failures"] + before["skipped"],
                         new_exceptions=after.get("failures", []) + after.get("skipped", [])))
    return dict(counts=dict(counts), unchanged=unchanged, rows=rows)


SERVER = MODULE + "core/internal/server"


def server_cases(keys):
    prefix = SERVER + ":"
    return sorted(k.removeprefix(prefix) for k in keys if k.startswith(prefix))


def grade_isolated(records, expected, code, segments):
    """One invocation for all other packages, then one per registered server test."""
    names = server_cases(expected)
    require(names and len(segments) == len(names) + 1, "missing isolated process")
    cases = [{k for k in expected if not k.startswith(SERVER + ":")}]
    cases.extend({SERVER + ":" + name} for name in names)
    result = {}
    records = iter(records)
    for index, (segment, keys) in enumerate(zip(segments, cases)):
        require(type(segment["code"]) is int and segment["code"] in (0, 1), "invalid process exit")
        size = segment["count"]
        require(type(size) is int and size > 0, "invalid process length")
        batch = list(islice(records, size))
        require(len(batch) == size, "incomplete isolated process")
        if index:
            require(all(event.get("Package") == SERVER for event in batch), "mixed server processes")
        else:
            require(not any(event.get("Package") == SERVER for event in batch), "extra server process")
        result.update(grade(batch, keys, segment["code"]))
    require(not any(True for _ in records), "unregistered process")
    require(code == int(any(s["code"] for s in segments)), "combined exit contradicts individual results")
    return result


def capture(cmd, cwd, env, log):
    count = 0
    with subprocess.Popen(cmd, cwd=cwd, env=env, stdout=subprocess.PIPE) as proc:
        for line in proc.stdout:
            item = preserve(json.loads(line))
            if item:
                print(json.dumps(item, ensure_ascii=False), file=log)
                count += 1
    return dict(code=proc.returncode, count=count)


def list_packages(tree, env, common):
    # A read-only copy may be owned by the build user. Source provenance is
    # checked separately before and after execution. Only enumerate names here.
    return subprocess.check_output(
        ["go", "list", "-buildvcs=false", *common, "./core/...", "./relay/..."],
        env=env, cwd=tree, text=True,
    ).splitlines()


def isolated_server(folder, tree, env, wrapper, options, tests, log):
    # An abrupt failure in this historical fixture can terminate the package.
    # Apply the same process boundaries to both sources before observing either.
    common = ["-tags=sonic", "-p=1", *options]
    packages = list_packages(tree, env, common)
    require(packages.count(SERVER) == 1, "unexpected server package")
    packages.remove(SERVER)
    target = folder / "server.test"
    subprocess.run(["go", "test", *common, "-c", "-o", target, SERVER], cwd=tree, env=env, check=True)
    rest = ["go", "test", "-json", *common, "-count=1", "-timeout=25m", "-exec=" + str(wrapper), *packages]
    segments = [capture(rest, tree, env, log)]
    run_one = ["go", "tool", "test2json", "-p", SERVER, wrapper, target,
               "-test.v=test2json", "-test.count=1", "-test.timeout=25m"]
    for name in server_cases(tests):
        require(re.fullmatch(r"Test[A-Z0-9_]\w*", name), "unexpected test identifier")
        cmd = [*run_one, f"-test.run=^{name}$"]
        segments.append(capture(cmd, tree / "core/internal/server", env, log))
    return dict(code=int(any(s["code"] for s in segments)), segments=segments)


def execute(folder, tree, pg, old, new, output, candidate, *, valid_inputs=False, separate=None):
    with ExitStack() as stack:
        spawn_pg(folder, pg, stack)
        dsn = "postgres://cutover@/postgres?" + urlencode(
            dict(host=str(folder / "sock"), port=55432, sslmode="disable"))
        wrapper = folder / "loopback"
        wrapper.write_text("#!/bin/sh\nexec " + shlex.join(
            isolation(folder, tree, tree / "migrations")) + ' "$@"\n')
        wrapper.chmod(0o700)
        cache = json.loads(run("go", "env", "-json", "GOCACHE", "GOMODCACHE"))
        env = {**ENV, **cache, "LAIAI_PG_TEST_DSN": dsn, "HOME": str(folder),
               "TMPDIR": str(folder), "GOMAXPROCS": "3", "GIN_MODE": "release"}
        options = []
        if valid_inputs:
            import controls
            changed = controls.prepare(folder, old, ENV)
            old = {**old, **changed}
            options.append("-run=^(" + "|".join(sorted(controls.CASES)) + ")$")
            if not candidate:
                path = folder / "base.json"
                write_json(path, {"Replace": {str(tree / k): str(v) for k, v in changed.items()}})
                options.append("-overlay=" + str(path))
        if candidate:
            options.append("-overlay=" + str(overlay(folder, old, new)))
        with output.open("x", encoding="utf-8") as log:
            if separate is not None:
                return isolated_server(folder, tree, env, wrapper, options, separate, log)
            cmd = ["go", "test", "-json", "-p=1", "-tags=sonic", "-count=1",
                   "-timeout=25m", "-exec=" + str(wrapper), *options]
            if valid_inputs:
                cmd.extend("./core/internal/" + pkg for pkg in ("relay", "server", "task"))
            else:
                cmd.extend(["./core/...", "./relay/..."])
            return {"code": capture(cmd, tree, env, log)["code"]}


def review(out, manifest, tests):
    results = {}
    for arm in ("base", "candidate"):
        expected = {k for k, path in tests.items() if arm == "base" or path not in RETIRED}
        log = out / (arm + ".jsonl")
        require(digest(log) == manifest[arm]["events"], "event archive changed")
        with log.open(encoding="utf-8") as f:
            items = (json.loads(s) for s in f)
            info = manifest[arm]
            if manifest.get("isolate_server"):
                results[arm] = grade_isolated(items, expected, info["code"], info["segments"])
            else:
                require("segments" not in info, "unexpected split process records")
                results[arm] = grade(items, expected, info["code"])
    return dict(manifest=fingerprint(manifest), **compare(results["base"], results["candidate"], tests))


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--base", type=Path, required=True)
    parser.add_argument("--snapshot", choices=sorted(SNAPSHOTS), default="original")
    parser.add_argument("--out", type=Path, required=True)
    parser.add_argument("--pg-bin", type=Path)
    parser.add_argument("--verify", action="store_true")
    parser.add_argument("--isolate-server", action="store_true",
                        help="run each server test in its own process on both sides")
    mode = parser.add_mutually_exclusive_group()
    mode.add_argument("--require-unchanged", action="store_true")
    mode.add_argument("--valid-inputs", action="store_true",
                      help="separate positive controls with matched fixtures, never original behavior")
    args = parser.parse_args()
    if args.valid_inputs and args.snapshot != "original":
        parser.error("--valid-inputs is available only for the original snapshot")
    if args.isolate_server and args.snapshot != "checkout-0fa5bc7e":
        parser.error("--isolate-server is available only for checkout-0fa5bc7e")
    spec = SNAPSHOTS[args.snapshot]
    base, out = args.base.resolve(), args.out.resolve()
    roots = {"base": base, "candidate": ROOT}

    def pinned(arm):
        if arm == "base":
            return verify_source_tree(base, spec.commit)
        return revision(ROOT, "candidate")

    revisions = {arm: pinned(arm) for arm in roots}
    require(revisions["candidate"] != spec.commit, "expected a separate candidate")
    old, new = sources(base), sources(ROOT)
    tests = inventory(old, spec)
    if args.valid_inputs:
        import controls
        tests = controls.select(tests)
        controls.touched()
    locked = dict(revisions=revisions, tests=fingerprint(tests), runner=digest(Path(__file__)))
    if args.valid_inputs:
        locked.update(controls=digest(Path(controls.__file__)), fixture_patch=controls.SHA)
    if args.isolate_server:
        locked["isolate_server"] = True
    meta, report = out / "manifest.json", out / "summary.json"
    if args.verify:
        manifest = json.loads(meta.read_bytes())
        require(manifest.get("isolate_server", False) is args.isolate_server, "process mode differs")
        require(all(manifest.get(k) == value for k, value in locked.items()), "source changed")
    else:
        require(args.pg_bin, "isolated PostgreSQL tools are required")
        pg = args.pg_bin.resolve()
        go = run("go", "version")
        require(go.split()[2] == "go1.26.10", "use Go 1.26.10 for the historical suite")
        manifest = dict(**locked, go=go, postgres=run(pg / "postgres", "--version"))
        out.mkdir(parents=True, exist_ok=False)
        for arm, tree in roots.items():
            print("Collecting", arm, flush=True)
            target = out / (arm + ".jsonl")
            with TemporaryDirectory(prefix="history-", dir="/tmp") as tmp:
                state = execute(Path(tmp).resolve(), tree, pg, old, new, target, arm == "candidate",
                                valid_inputs=args.valid_inputs, separate=tests if args.isolate_server else None)
            manifest[arm] = dict(state, events=digest(target))
            require(pinned(arm) == revisions[arm], "source changed during replay")
        write_json(meta, manifest)
    result = review(out, manifest, tests)
    if args.valid_inputs:
        result = controls.label(result)
    if args.verify:
        require(result == json.loads(report.read_bytes()), "recomputed report differs")
    else:
        write_json(report, result)
    print(json.dumps(result["counts"], sort_keys=True))
    if args.valid_inputs:
        return int(not result["controls_passed"])
    if args.require_unchanged and not result["unchanged"]:
        return 1
    return 0


if __name__ == "__main__":
    sys.exit(main())
