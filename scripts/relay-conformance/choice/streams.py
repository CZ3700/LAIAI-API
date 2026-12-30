"""Compare signed text chunks with a provider relay on the same synthetic frames."""
import argparse
from collections import Counter
import json
from pathlib import Path
import re
import shutil
import subprocess
import tempfile

import choice
from choice import ARMS, HERE, MODES, NEW, TOOLCHAIN, digest, fingerprint, require, revision, write_json

MODEL = "gpt-4o-mini"
DONE = "[DONE]"
FIELDS = {"case", "status", "sends", "route", "payload", "body"}


def cases():
    def chunk(delta, reason=None, usage=None, identity="s"):
        event = {"id": identity, "model": MODEL, "object": "chat.completion.chunk",
                 "choices": [] if delta is None else [{"index": 0, "delta": delta, "finish_reason": reason}]}
        if usage is not None:
            event["usage"] = usage
        return event

    def trial(name, frames, outcome="complete", text="甲🌿", count=2):
        lines = []
        for frame in frames:
            value = frame if isinstance(frame, str) else json.dumps(frame, ensure_ascii=False, separators=(",", ":"))
            lines.append("data: " + value + "\n\n")
        return dict(name=name, body="".join(lines), outcome=outcome, text=text, count=count)

    usage = {"prompt_tokens": 3, "completion_tokens": 2, "total_tokens": 5}
    role = chunk({"role": "assistant"})
    head = [role, chunk({"content": "甲"})]
    body = [*head, chunk({"content": "🌿"})]
    stop, counts = chunk({}, "stop"), chunk(None, usage=usage)
    separate = [*body, stop, counts, DONE]
    first = chunk({"content": "never-deliver"})
    many = dict(first, choices=first["choices"] * 2)
    return [
        trial("separate", separate),
        trial("inline", [*body, chunk({}, "stop", usage), DONE]),
        trial("zero", [*body, chunk({}, "stop", dict(usage, completion_tokens=0, total_tokens=3)), DONE], count=0),
        trial("mixed", [chunk({"content": "never-deliver", "tool_calls": []}), stop, DONE], "reject"),
        trial("multiple", [many, stop, DONE], "reject"),
        trial("switch", [*head, chunk({}, "stop", identity="other"), DONE], "abort", "甲"),
        trial("conflict", [*body, stop, chunk(None, usage=dict(usage, total_tokens=7)), DONE], "abort"),
        trial("repeated", [*body, stop, counts, counts, DONE], "abort"),
        trial("missing_done", separate[:-1], "abort"),
        trial("implicit", [*body, DONE], "abort"),
        trial("last", separate),
    ]


def parse_frame(frame):
    if frame == DONE:
        return DONE
    obj = json.loads(frame)
    if isinstance(obj, dict) and isinstance(obj.get("error"), dict) and obj["error"] and not obj.get("choices"):
        return "error"
    if obj.get("model") != MODEL or obj.get("object") != "chat.completion.chunk" or obj.get("error"):
        raise ValueError("not a Chat frame")
    return obj


def matches(case, body):
    values = body.replace("\r\n", "\n").split("\n\n")
    if values[-1] or not all(v.startswith("data:") for v in values[:-1]):
        return False
    frames = [parse_frame(v[5:].strip()) for v in values[:-1]]
    abort = case["outcome"] == "abort"
    if not frames or frames[-1] != ("error" if abort else DONE):
        return False
    seen, text, finished, counts, ids = 0, "", False, None, set()
    for item in frames[:-1]:
        if not isinstance(item, dict) or not isinstance(item.get("id"), str) or not item["id"]:
            return False
        ids.add(item["id"])
        parts = item["choices"]
        if type(parts) is not list or len(parts) > 1:
            return False
        if parts:
            part = parts[0]
            delta = part["delta"]
            if (finished or type(part.get("index")) is not int or part["index"] != 0 or
                    part.get("finish_reason") not in (None, "stop") or delta.keys() - {"role", "content"}):
                return False
            if "role" in delta:
                if delta["role"] != "assistant" or seen or text:
                    return False
                seen += 1
            text += delta.get("content", "")
            finished = part.get("finish_reason") == "stop"
        elif item.get("usage") is None:
            return False
        if item.get("usage") is not None:
            if not finished or counts is not None:
                return False
            counts = item["usage"]
            n = case["count"]
            if counts != {"prompt_tokens": 3, "completion_tokens": n, "total_tokens": 3 + n} or any(
                    type(i) is not int for i in counts.values()):
                return False
    return len(ids) == 1 and seen == 1 and text == case["text"] and (abort or (finished and counts is not None))


def inspect(case, row):
    require(row.keys() == FIELDS and row["case"] == case["name"] and type(row["status"]) is int and
            100 <= row["status"] <= 599 and type(row["sends"]) is int and row["sends"] >= 0 and
            all(type(row[k]) is bool for k in ("route", "payload")) and type(row["body"]) is str, "invalid observation")
    if row["sends"] != 1:
        return "dispatch"
    if not row["route"] or not row["payload"]:
        return "upstream"
    raw, status = row["body"], row["status"]
    if "never-deliver" in raw or "fixture-choice-upstream" in raw:
        return "unexpected_output"
    try:
        if case["outcome"] == "reject":
            result = json.loads(raw)
            ok = 400 <= status < 600 and not result.get("choices") and isinstance(result.get("error"), dict) and result["error"]
        else:
            ok = status == 200 and matches(case, raw)
    except (ValueError, TypeError, KeyError, AttributeError):
        ok = False
    return "pass" if ok else "client"


def driver(arm):
    src = (HERE / (arm + "_test.go.txt")).read_text()
    if arm == "new_api":
        return src
    original = "p := f.singleChoicePackage(t, false, func(m map[string]any) {"
    tail = "\n\t})\n\tid := f.publish"
    require(src.count(original) == src.count(tail) == 1, "review candidate fixture")
    extra = '\n\t\tm["input"].(map[string]any)["stream"] = "stream"\n'
    extra += '\t\tm["output"] = map[string]any{"format":"chat.completion.chunk"}'
    return src.replace(original, original.replace("false", "true")).replace(tail, extra + tail)


def capture(arm, repo, rev):
    folder = Path("core/internal/server" if arm == "candidate" else "router")
    require(revision(repo, arm) == rev, "commit mismatch")
    with tempfile.TemporaryDirectory(prefix="g2-text-", dir="/tmp") as tmp:
        root = Path(tmp).resolve()
        (root / "sock").mkdir()
        common = (HERE / "stream/shared.go.txt").read_text().replace("package main\n", "package " + folder.name + "\n", 1)
        overlays = {}
        for name, src in (("entry", driver(arm)), ("stream", common)):
            original = repo / folder / ("g2_text_" + name + "_test.go")
            require(not original.exists(), "overlay collision")
            path = root / (name + ".go")
            path.write_text(src)
            overlays[str(original)] = str(path)
        write_json(root / "overlay.json", {"Replace": overlays})
        exe = root / "stream.test"
        subprocess.run(["go", "test", "-c", "-tags=sonic", "-overlay", root / "overlay.json", "-o", exe,
                        "./" + str(folder)], cwd=repo, env=choice.ENV, timeout=480, check=True)
        cmd = [*choice.isolation(root, root, root), exe, "-test.run=^TestG2Choice$", "-test.count=1", "-test.timeout=90s"]

        def sample(tag, records):
            parent = root / tag
            cwd = parent / folder
            cwd.mkdir(parents=True)
            if arm == "candidate":
                shutil.copytree(repo / "migrations", parent / "migrations")
            write_json(cwd / "cases.json", records)
            process = subprocess.run(cmd, cwd=cwd, env=dict(choice.clean_env(parent), GIN_MODE="release"),
                                     stdin=subprocess.DEVNULL, stdout=subprocess.PIPE, stderr=subprocess.STDOUT, timeout=110)
            if process.returncode or not (cwd / "observed.json").is_file():
                lines = re.findall(rb"[\w-]+\.go(?:\.txt)?:\d+", process.stdout)
                raise ValueError(f"{arm} {tag} failed at {lines[-4:]}")
            rows = json.loads((cwd / "observed.json").read_bytes())
            require([r["case"] for r in rows] == [c["name"] for c in records], "case mismatch")
            return rows

        result = {"binary": digest(exe), "sequence": sample("sequence", cases()),
                  "isolated": [sample(x["name"], [x])[0] for x in cases()]}
        require(revision(repo, arm) == rev, "commit changed")
        return result


def plan(rev):
    require(re.fullmatch("[0-9a-f]{40}", rev), "use a full candidate commit")
    inputs = [Path(__file__), HERE / "choice.py", HERE / "stream/shared.go.txt",
              HERE.parent / "replay/build.py", HERE.parent / "replay/cluster.py"]
    return dict(candidate=rev, new_api=NEW, go=TOOLCHAIN, cases=cases(), modes=list(MODES),
                sources={p.name: digest(p) for p in inputs}, fixtures={arm: fingerprint(driver(arm)) for arm in ARMS})


def render(bundle):
    require(bundle.keys() == {"plan", *ARMS} and fingerprint(bundle["plan"]) == fingerprint(plan(bundle["plan"]["candidate"])),
            "wrong stream fixture")
    counts, lines = {}, ["mode\tcase\tcontract\tcandidate\tnew_api\tcandidate_http\tnew_api_http\tcandidate_sends\tnew_api_sends"]
    for mode in MODES:
        counts[mode] = {}
        for arm in ARMS:
            rows = bundle[arm][mode]
            require(len(rows) == len(cases()) and bundle[arm].keys() == {"binary", *MODES}
                    and re.fullmatch("[0-9a-f]{64}", bundle[arm]["binary"]), "missing observation")
            counts[mode][arm] = Counter()
        for idx, item in enumerate(cases()):
            rows = [bundle[arm][mode][idx] for arm in ARMS]
            results = [inspect(item, row) for row in rows]
            for arm, result in zip(ARMS, results):
                counts[mode][arm][result] += 1
            extra = [str(row[k]) for k in ("status", "sends") for row in rows]
            lines.append("\t".join([mode, item["name"], item["outcome"], *results, *extra]))
    return {"sha256": fingerprint(bundle), "counts": counts, "candidate": bundle["plan"]["candidate"], "new_api": NEW,
            "scope": "synthetic provider relay, SSE with text only, client and dispatch"}, "\n".join(lines) + "\n"


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("out", type=Path)
    parser.add_argument("--new-api", type=Path)
    parser.add_argument("--candidate", type=Path)
    args = parser.parse_args()
    out = args.out
    if args.new_api or args.candidate:
        require(args.new_api and args.candidate and choice.run("go", "env", "GOVERSION") == TOOLCHAIN,
                "two clean checkouts and pinned Go toolchain required")
        info = plan(revision(args.candidate, "candidate"))
        out.mkdir(mode=0o700)
        data = {"plan": info}
        for arm in ARMS:
            data[arm] = capture(arm, getattr(args, arm).resolve(), info[arm])
        write_json(out / "raw.json", data)

    def unique(pairs):
        require(len(dict(pairs)) == len(pairs), "duplicate field")
        return dict(pairs)

    result, matrix = render(json.loads((out / "raw.json").read_bytes(), object_pairs_hook=unique))
    if args.candidate:
        write_json(out / "summary.json", result)
        (out / "matrix.tsv").write_bytes(matrix.encode())
    require(fingerprint(json.loads((out / "summary.json").read_bytes(), object_pairs_hook=unique)) == fingerprint(result)
            and (out / "matrix.tsv").read_bytes() == matrix.encode(), "changed report")
    print(json.dumps(result, sort_keys=True))


if __name__ == "__main__":
    main()
