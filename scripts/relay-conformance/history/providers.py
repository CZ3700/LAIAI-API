"""Compare driver selections and review sanitized channel projections offline."""

import argparse
from collections import Counter
import json
import os
from pathlib import Path
import re
import shlex
import subprocess
from tempfile import TemporaryDirectory

import history as h

OBSERVER = h.HERE / "providers_test.go.txt"
PLATFORM = h.HERE / "platform_test.go.txt"
SNAPSHOT = h.HERE / "channel_snapshot.sql"
STABLE = ("registered", "explicit", "compatible_alias")
COMMON = ("", "none", "openai_chat_to_anthropic_messages",
          "openai_chat_to_gemini_generate_content", "openai_chat_to_openai_responses")
OLLAMA = "openai_chat_to_ollama_chat"
ALIASES = ("openai_compat", "openai_compatible", "openai-compatible", "兼容")
UNKNOWN = "unregistered-chat-fixture"
LIMIT = 200


def check(value, message):
    if not value:
        raise ValueError(message)


def parse(raw):
    def unique(pairs):
        result = dict(pairs)
        check(len(pairs) == len(result), "duplicate object key")
        return result
    return json.loads(raw, object_pairs_hook=unique)


def indexed(rows):
    catalog = {}
    check(type(rows) is list and rows, "empty provider snapshot")
    for row in rows:
        check(type(row) is dict and set(row) == {"name", "builtin", "listed", "task_only", "metadata",
                                                 "default_url", "adapters"}, "unexpected snapshot fields")
        k = row["name"]
        check(isinstance(k, str) and k and k not in catalog, "missing or duplicate provider")
        check(all(type(row[f]) is bool for f in ("listed", "builtin", "task_only")), "invalid profile flags")
        check(all(isinstance(row[f], str) and re.fullmatch("[0-9a-f]{64}", row[f])
                  for f in ("metadata", "default_url")), "invalid profile evidence")
        routes = row["adapters"]
        check(type(routes) is dict and set(routes) == set(COMMON)
              and all(isinstance(v, str) and v for v in routes.values()), "missing legacy converter")
        catalog[k] = row
    check(all(k in catalog for k in (UNKNOWN, *ALIASES)), "missing control")
    return catalog


def compare(before, after):
    old, new = indexed(before), indexed(after)
    names = sorted(k for k, r in old.items() if r["listed"])
    added = sorted(k for k, r in new.items() if r["listed"] and k not in names)
    check(names and set(old) == set(names) | {UNKNOWN, *ALIASES}, "invalid original registry")
    changed = [k for k in names if not old[k]["builtin"] or old[k] != new.get(k)]
    # The four known spelling variants are preserved while undeclared protocols
    # must stop falling back implicitly. Explicitly selected routes must agree.
    failed = []
    for key in (*ALIASES, UNKNOWN):
        expect = old[key]["adapters"].copy()
        if key == UNKNOWN:
            expect[""] = "relay.unavailableAdapter"
        if (old[key]["adapters"][""] != "relay.openaiAdapter" or new[key]["adapters"] != expect
                or new[key]["listed"] or new[key]["builtin"] != (key != UNKNOWN)):
            failed.append(key)
    return dict(preserved=not changed and not failed, original=names, added=added, changed=changed,
                failed_controls=failed, compared_selections=len(names)*len(COMMON),
                controls=(1+len(ALIASES))*len(COMMON))


def fields(channel, source):
    check(type(channel) is dict and set(channel) == {"id", "provider", "converter", source},
          "only sanitized compatibility fields are accepted")
    name, converter = channel["provider"], channel["converter"]
    check(all(type(x) is str and len(x) <= 1024 for x in (name, converter)), "invalid channel values")
    check(name and name.strip() == name, "blank or ambiguous provider")
    return name, converter


def action(scan, channel):
    name, converter = fields(channel, "resolution")
    if converter == "none":
        resolution = "explicit_compatibility"
    elif converter in (*COMMON[2:], OLLAMA):
        resolution = "explicit_converter"
    elif converter:
        resolution = "unsupported_converter"
    elif name in scan["original"] or name in scan["added"] or name in ALIASES:
        resolution = "builtin"
    else:
        resolution = "signed_or_explicit_protocol"
    check(channel["resolution"] == resolution, "inventory resolution does not match this candidate")
    return classify(scan, name, converter)


def classify(scan, name, converter):
    if name in scan["added"]:
        return "name_collision"
    if converter == OLLAMA:
        return "new_converter"
    if converter not in COMMON:
        return "invalid_converter"
    if converter:
        return "explicit"
    if name in scan["original"]:
        return "registered"
    if name in ALIASES:
        return "compatible_alias"
    return "declare_protocol"


def review(scan, pages):
    """Only a complete, ordered export is acceptable. IDs may have gaps."""
    check(scan["preserved"], "legacy registry changed")
    check(type(pages) is list and pages, "missing inventory pages")
    result, previous = [], 0
    for i, page in enumerate(pages):
        check(type(page) is dict and set(page) == {"channels", "next_after"}, "invalid page")
        channels, cursor = page["channels"], page["next_after"]
        check(type(channels) is list and len(channels) <= LIMIT and (channels or len(pages) == 1),
              "unexpected page size")
        check(type(cursor) is int and cursor >= 0, "invalid cursor")
        for row in channels:
            state = action(scan, row)
            key = row["id"]
            check(type(key) is int and previous < key < 2**64, "unordered or invalid channel")
            result.append({"id": key, "action": state})
            previous = key
        if i+1 == len(pages):
            check(cursor == 0, "incomplete inventory")
        else:
            check(len(channels) == LIMIT and cursor == previous, "broken cursor chain")
    needs_review = sum(r["action"] not in STABLE for r in result)
    return {"rows": result, "review": needs_review, "counts": dict(Counter(r["action"] for r in result))}


def review_snapshot(scan, doc):
    """Review both platform and BYOK rows without exporting owner identifiers."""
    check(scan["preserved"], "legacy registry changed")
    scopes = ("platform", "organization")
    check(type(doc) is dict and set(doc) == {"version", "rows", *scopes}, "unexpected snapshot")
    check(type(doc["version"]) is int and doc["version"] == 1 and type(doc["rows"]) is list, "invalid format")
    counts = dict.fromkeys(scopes, 0)
    review = dict.fromkeys(scopes, 0)
    result, previous = [], 0
    for row in doc["rows"]:
        name, converter = fields(row, "scope")
        key, scope = row["id"], row["scope"]
        check(type(key) is int and previous < key < 2**63, "invalid channel order")
        previous = key
        check(scope in scopes, "invalid channel scope")
        counts[scope] += 1
        state = classify(scan, name, converter)
        review[scope] += int(state not in STABLE)
        result.append(dict(id=key, scope=scope, action=state))
    check(all(type(doc[k]) is int and doc[k] == counts[k] for k in scopes), "incomplete snapshot")
    return dict(rows=result, review=sum(review.values()), review_by_scope=review, channels=counts,
                counts=dict(Counter(r["action"] for r in result)))


def capture(tree, platform=False):
    package = "core/internal/server" if platform else h.RELAY.rstrip("/")
    test = "TestHistoryPlatformExport" if platform else "TestHistoryProviderSnapshot"
    source = PLATFORM if platform else OBSERVER
    with TemporaryDirectory(dir="/tmp", prefix="relay-profiles-") as tmp:
        root = Path(tmp).resolve()
        (root / "sock").mkdir()
        path = tree / package / "history_providers_test.go"
        check(not path.exists(), "observer overlay conflict")
        h.write_json(root / "overlay.json", {"Replace": {str(path): str(source)}})
        wrapper = root / "loopback"
        wrapper.write_text("#!/bin/sh\nexec " + shlex.join(h.isolation(root, tree, tree / "migrations"))
                           + ' "$@"\n')
        wrapper.chmod(0o700)
        cache = json.loads(h.run("go", "env", "-json", "GOCACHE", "GOMODCACHE"))
        env = {**h.ENV, **cache, "HOME": str(root), "TMPDIR": str(root), "GOMAXPROCS": "2"}
        cmd = ["go", "test", "-tags=sonic", "-count=1", "-json", "-timeout=60s",
               "-run=^"+test+"$", "-exec="+str(wrapper),
               "-overlay="+str(root / "overlay.json"), "./"+package]
        raw = subprocess.run(cmd, cwd=tree, env=env, stdout=subprocess.PIPE, timeout=480, check=True)
        rows, passed = [], 0
        for line in raw.stdout.splitlines():
            event = json.loads(line)
            if event.get("Test") == test:
                passed += event["Action"] == "pass"
                msg = event.get("Output", "")
                if msg.startswith("HISTORY_PROVIDER "):
                    rows.append(parse(msg.removeprefix("HISTORY_PROVIDER ")))
        check(passed == 1, "observer did not pass")
        if platform:
            return parse((root / "platform.json").read_bytes())
        check(rows, "empty profile capture")
        return sorted(rows, key=lambda x: x["name"])


def main():
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument("--base", type=Path, required=True)
    p.add_argument("--candidate", type=Path, default=h.ROOT)
    p.add_argument("--out", type=Path, required=True)
    p.add_argument("--verify", action="store_true")
    mode = p.add_mutually_exclusive_group()
    mode.add_argument("--inventory", type=Path)
    mode.add_argument("--snapshot", type=Path)
    args = p.parse_args()
    os.umask(0o077)
    out = args.out.resolve()
    source = args.inventory or args.snapshot
    check(args.verify or not source, "review requires previously captured evidence")
    trees = {"laiai_base": args.base.resolve(), "candidate": args.candidate.resolve()}
    revisions = {k: h.revision(tree, k) for k, tree in trees.items()}
    check(revisions["candidate"] != h.BASE, "expected a separate candidate")
    collector = {"script": h.digest(Path(__file__)), "observer": h.digest(OBSERVER),
                 "platform": h.digest(PLATFORM), "snapshot": h.digest(SNAPSHOT)}
    files = {}
    go = h.run("go", "version")
    check(go.split()[2] == "go1.26.10", "use Go 1.26.10 for legacy replay")
    if not args.verify:
        out.mkdir(parents=True, exist_ok=False)
    for arm, tree in trees.items():
        target = out / (arm + ".json")
        if not args.verify:
            h.write_json(target, capture(tree))
            check(revisions[arm] == h.revision(tree, arm), "source changed during capture")
        files[arm] = h.digest(target)
    pages = out / "synthetic.json"
    if not args.verify:
        h.write_json(pages, capture(trees["candidate"], platform=True))
        check(revisions["candidate"] == h.revision(trees["candidate"], "candidate"), "source changed")
    files["synthetic"] = h.digest(pages)
    manifest = dict(revisions=revisions, go=go, collector=collector, files=files)
    scan = compare(*(parse((out / (key+".json")).read_bytes()) for key in trees))
    trial = {"blocked": True}
    if scan["preserved"]:
        trial = review(scan, parse(pages.read_bytes()))
        check(trial["counts"] == {"registered": 199, "name_collision": 6, "compatible_alias": 4,
                                  "declare_protocol": 1, "explicit": 2, "new_converter": 1,
                                  "invalid_converter": 1}, "unexpected platform migration decisions")
    for file, data in [("manifest.json", manifest), ("summary.json", scan), ("trial.json", trial)]:
        if args.verify:
            check(h.fingerprint(data) == h.fingerprint(parse((out / file).read_bytes())), "evidence differs")
        else:
            h.write_json(out / file, data)
    if source:
        with source.open("rb") as f:
            raw = f.read((8 << 20)+1)
        check(len(raw) <= 8 << 20, "inventory too large")
        report = (review_snapshot if args.snapshot else review)(scan, parse(raw))
        print(json.dumps(report, sort_keys=True))
        return int(report["review"] != 0)
    print(json.dumps({**scan, "original": len(scan["original"])}, sort_keys=True))
    return int(not scan["preserved"])


if __name__ == "__main__":
    try:
        raise SystemExit(main())
    except (ValueError, RuntimeError, OSError, subprocess.SubprocessError, RecursionError):
        raise SystemExit("provider review incomplete, check versions, evidence or sanitized inventory")
