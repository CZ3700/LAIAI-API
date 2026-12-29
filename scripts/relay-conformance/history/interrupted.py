"""Read a failed checkout overlay without changing its verdict or its files."""
import argparse
from itertools import islice
import json
from pathlib import Path

import history as h

INCOMPLETE = 3


def interrupted(batch, key, code):
    """A failed test event with no separate package result is never a normal failure."""
    h.require(code == 1 and len(batch) in (3, 5), "unrecognized interruption")
    package, test = key.split(":", 1)
    h.require(package == h.SERVER, "only server processes can be isolated")
    pattern = [("start", ""), ("run", test)]
    failures = []
    if len(batch) == 5:
        child = batch[2]["Test"]
        h.require(child.startswith(test + "/") and child != test + "/", "unexpected interrupted child")
        pattern.extend([("run", child), ("fail", child)])
        failures.append(child.partition("/")[2])
    pattern.append(("fail", test))
    expected = [dict(Package=package, Test=t, Action=a) for a, t in pattern]
    h.require(batch == expected, "unrecognized interrupted events")
    return dict(status="interrupted", children=set(failures), failures=failures, skipped=[])


def diagnose(records, expected, info):
    segments = info["segments"]
    names = h.server_cases(expected)
    h.require(names and len(segments) == len(names) + 1, "missing process")
    h.require(type(info["code"]) is int and info["code"] == int(any(s["code"] for s in segments)),
              "inconsistent combined status")
    records = iter(records)
    results = {}
    for index, segment in enumerate(segments):
        code, size = segment["code"], segment["count"]
        h.require(type(code) is int and code in (0, 1), "unexpected exit")
        h.require(type(size) is int and size > 0, "invalid event count")
        batch = list(islice(records, size))
        h.require(len(batch) == size, "missing events")
        if not index:
            h.require(all(e["Package"] != h.SERVER for e in batch), "unexpected server package")
            other = {k for k in expected if not k.startswith(h.SERVER + ":")}
            results.update(h.grade(batch, other, code))
            continue
        key = h.SERVER + ":" + names[index - 1]
        h.require(all(e["Package"] == h.SERVER for e in batch), "mixed packages")
        if batch[-1]["Test"]:
            results[key] = interrupted(batch, key, code)
        else:
            results.update(h.grade(batch, {key}, code))
    h.require(not any(True for _ in records) and set(results) == expected, "inconsistent process coverage")
    return results


def explain(archive, manifest, tests):
    try:
        h.review(archive, manifest, tests)
    except RuntimeError as exc:
        if str(exc) != "interrupted suite":
            raise
    else:
        raise RuntimeError("expected an interrupted archive")
    results, missing = {}, {}
    for arm in ("base", "candidate"):
        keys = {k for k, path in tests.items() if arm == "base" or path not in h.RETIRED}
        info = manifest[arm]
        events = archive / (arm + ".jsonl")
        h.require(h.digest(events) == info["events"], "event archive changed")
        with events.open(encoding="utf-8") as f:
            results[arm] = diagnose((json.loads(line) for line in f), keys, info)
        missing[arm] = sorted(k for k, value in results[arm].items() if value["status"] == "interrupted")
    h.require(any(missing.values()), "no interrupted cases")
    detail = h.compare(results["base"], results["candidate"], tests)
    h.require(not detail["unchanged"], "missing package results cannot pass")
    return dict(manifest=h.fingerprint(manifest), complete=False, interrupted=missing, **detail)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--base", required=True, type=Path)
    parser.add_argument("--candidate", required=True, type=Path)
    parser.add_argument("--archive", required=True, type=Path)
    parser.add_argument("--manifest-sha256", required=True)
    parser.add_argument("--report", required=True, type=Path)
    parser.add_argument("--verify", action="store_true")
    args = parser.parse_args()
    archive, target = args.archive.resolve(), args.report.resolve()
    h.require(not target.is_relative_to(archive), "keep the original archive read-only")
    meta = archive / "manifest.json"
    h.require(h.digest(meta) == args.manifest_sha256, "manifest differs")
    manifest = json.loads(meta.read_bytes())
    spec = h.SNAPSHOTS["checkout-0fa5bc7e"]
    base = h.verify_source_tree(args.base.resolve(), spec.commit)
    candidate = h.revision(args.candidate.resolve(), "candidate")
    h.require(candidate != base and manifest["revisions"] == dict(base=base, candidate=candidate),
              "source changed")
    tests = h.inventory(h.sources(args.base.resolve()), spec)
    h.require(manifest["tests"] == h.fingerprint(tests) and manifest["isolate_server"] is True,
              "wrong inventory or mode")
    runner = args.candidate / "scripts/relay-conformance/history/history.py"
    h.require(manifest["runner"] == h.digest(runner) == h.digest(Path(h.__file__)), "runner changed")
    h.require(manifest["go"].split()[2] == "go1.26.10", "unexpected toolchain")
    report = explain(archive, manifest, tests)
    report["diagnostic"] = h.digest(Path(__file__))
    report["manifest_sha256"] = args.manifest_sha256
    if args.verify:
        h.require(report == json.loads(target.read_bytes()), "diagnostic report differs")
    else:
        with target.open("x", encoding="utf-8") as f:
            print(json.dumps(report, ensure_ascii=False, sort_keys=True), file=f)
    print("INCOMPLETE", json.dumps(report["counts"], sort_keys=True))
    return INCOMPLETE


if __name__ == "__main__":
    raise SystemExit(main())
