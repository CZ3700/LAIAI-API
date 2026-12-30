"""Recheck and join cross-gateway operations. Never pool unlike denominators."""
import argparse
from collections import Counter
import csv
import hashlib
import json
from pathlib import Path
import re
import subprocess
import sys


ROOT = Path(__file__).resolve().parents[1]
REFERENCE = "0143253591179419b6a1a374ee8e350018dd6c66"
DRIVERS = ("chat", "retrieval", "ollama", "cloud", "apps", "scoped", "spark")
VIDEO = {17: "alibaba", 35: "hailuo", 48: "xai", 50: "kling", 51: "jimeng",
         52: "vidu", 54: "doubao", 55: "sora"}
MEDIA = {"plugin-video": "video_compare", "replicate": "replicate_compare", "media": "run"}


def require(condition, message):
    if not condition:
        raise ValueError(message)


def bind(doc, revision, field="reference"):
    require(doc.get("candidate") == revision and doc.get(field) == REFERENCE, "mismatched source revisions")


def row(code, operation, candidate, reference):
    require(all(type(x) is str and x and x != "本组未测" and not any(c in x for c in "\n\r\t")
                for x in (operation, candidate, reference)), "missing or malformed comparison")
    return code, operation, candidate, reference


def coverage(names, rows):
    seen = {(n, op) for n, op, _, _ in rows}
    require(len(seen) == len(rows), "duplicate operation")
    observed = {n for n, _ in seen}
    require(observed <= names.keys() and 0 not in observed, "unknown or reserved label")
    return {"observed": sorted(observed), "outside": sorted(names.keys() - observed), "pairs": len(seen)}


def tally(data, total):
    require(all(type(v) is int and v >= 0 for v in data.values()) and sum(data.values()) == total,
            "invalid outcome total")
    return " ".join(f"{k}={v}" for k, v in sorted(data.items()) if v)


def action(data):
    state, failed = data["state"], data["failed"]
    require((state == "pending" and failed == []) or (state == "diff" and failed), "missing receipt verdict")
    return state if not failed else "diff(" + ",".join(failed) + ")"


def ordinary(n, operation, left, right):
    columns = [v.split(" · ") for v in (operation, left, right)]
    require(len({len(col) for col in columns}) == 1, "incomplete operation")
    rows = []
    for op, a, b in zip(*columns):
        require(all(re.fullmatch(r"[0-9]+/[1-9][0-9]*", v) for v in (a, b)), "invalid fraction")
        size = int(a.split("/")[1])
        require(int(b.split("/")[1]) == size and max(int(x.split("/")[0]) for x in (a, b)) <= size,
                "unmatched sample size")
        rows.append(row(n, op, a, b))
    return rows


def read(path):
    return json.loads(path.read_bytes())


def table(path):
    with path.open(encoding="utf-8", newline="") as f:
        return list(csv.DictReader(f, delimiter="\t"))


def verify(script, *args):
    subprocess.run([sys.executable, "-B", ROOT / script, *args], check=True, stdout=subprocess.DEVNULL)


def material(folder):
    return {f.name: hashlib.sha256(f.read_bytes()).hexdigest() for f in sorted(folder.iterdir()) if f.is_file()}


def recheck(dirs, rev):
    params = ["--commit", rev, "--out", dirs["catalog"], "--verify"]
    for suite in DRIVERS:
        params.extend(["--" + suite, dirs[suite]])
    verify("drivers/catalog.py", *params)
    require(read(dirs["catalog"] / "summary.json")["candidate"] == rev, "driver source mismatch")
    for d, script in MEDIA.items():
        verify("media-comparison/" + script + ".py", dirs[d], "--verify")
        bind(read(dirs[d] / "observations.json")["inputs"], rev)
    verify("midjourney/mj.py", dirs["mj"])
    bind(read(dirs["mj"] / "plan.json"), rev, "new_api")
    verify("native-tasks/native_tasks.py", dirs["native"])
    bind(read(dirs["native"] / "plan.json"), rev)


def merge(dirs):
    names, rows, outside = {}, [], {}
    for item in table(dirs["catalog"] / "channels.tsv"):
        n = int(item["编号"])
        require(n not in names, "duplicated label in catalog")
        names[n] = item["参考标签"]
        if item["操作与配置"]:
            rows.extend(ordinary(n, item["操作与配置"], item["candidate"], item["new_api"]))
        else:
            outside[n] = item["范围"]
    require(len(rows) == 48 and len(names) == 60, "driver plan changed")
    clips = table(dirs["plugin-video"] / "matrix.tsv")
    require({int(x["code"]) for x in clips} == VIDEO.keys(), "video plugin inventory changed")
    for n, plugin in VIDEO.items():
        records = [x for x in clips if int(x["code"]) == n]
        require({r["plugin"] for r in records} == {plugin}, "different video plugin")
        models = {x["model"] for x in records}
        require(len(models) == 1, "different video models")
        results = [tally(Counter(x["result"] for x in records if x["product"] == arm), 8)
                   for arm in ("laiai", "new_api")]
        rows.append(row(n, f"video/{plugin}/{models.pop()}", *results))
    replicate = read(dirs["replicate"] / "summary.json")["counts"]
    rows.append(row(56, "image/replicate", tally(replicate["laiai"], 15), tally(replicate["new_api"], 15)))
    receipts = read(dirs["native"] / "summary.json")["summary"]
    for label in ("MUSIC", "LYRICS"):
        rows.append(row(36, "suno/" + label, action(receipts["laiai"][label]), action(receipts["new_api"][label])))
    mj = read(dirs["mj"] / "summary.json")["counts"]
    for n in (2, 5):
        for profile in ("default", "configured"):
            rows.append(row(n, "mj/imagine/" + profile, tally(mj[profile], 17), tally(mj["new_api_" + str(n)], 17)))
    stats = coverage(names, rows)
    require(stats["outside"] == [0, 11, 15, 16, 21, 57, 61], "revisit residual coverage")
    for n in stats["outside"]:
        rows.append((n, "未列为双端观测", "—", outside[n]))
    header = "编号\t标签\t操作和配置\t候选\t参考或未评估原因"
    lines = [header] + ["\t".join([str(n), names[n], op, a, b]) for n, op, a, b in sorted(rows)]
    media = read(dirs["media"] / "summary.json")["counts"]
    stats["media_workflow_only"] = {k: tally(v, 31) for k, v in media.items()}
    return "\n".join(lines) + "\n", stats


def paired(groups):
    values = {"both_met": 0, "candidate_only": 0, "reference_only": 0, "neither_met": 0}
    for a, b in groups:
        require(type(a) is bool and type(b) is bool, "invalid paired comparison")
        key = {(True, True): "both_met", (True, False): "candidate_only",
               (False, True): "reference_only", (False, False): "neither_met"}[a, b]
        values[key] += 1
    require(sum(values.values()), "no comparable cases")
    return values


def pairs_table(cases):
    totals = {}
    lines = ["组别\t同条件场景\t候选结果\t参考结果\t候选满足\t参考满足"]
    for family, records in cases.items():
        require(len({item[0] for item in records}) == len(records), "duplicate paired case")
        totals[family] = paired((a, b) for _, _, _, a, b in records)
        for key, left, right, a, b in records:
            parts = [family, key, left, right, str(a), str(b)]
            require(all(s and not re.search(r"[\n\r\t]", s) for s in parts), "invalid case")
            lines.append("\t".join(parts))
    return totals, "\n".join(lines) + "\n"


def scenario_report(dirs):
    cases = {"driver": []}
    for d in DRIVERS:
        for item in table(dirs[d] / "matrix.tsv"):
            if item["candidate"] == "本组未测":
                require(item["new_api"] == "本组未测", "one-sided observation")
                continue
            a, b = item["candidate"], item["new_api"]
            key = " · ".join([d, *list(item.values())[:5]])
            cases["driver"].append((key, a, b, a.endswith(" 通过"), b.endswith(" 通过")))
    require(len(cases["driver"]) == 254, "driver count mismatch")
    for d, size in (("media", 31), ("plugin-video", 64), ("replicate", 15)):
        rows = table(dirs[d] / "matrix.tsv")
        profiles = ["default", "configured"] if d == "media" else [None]
        for profile in profiles:
            # Only the exact case for the same profile and plugin can be paired.
            by_arm = {"laiai": {}, "new_api": {}}
            for x in rows:
                if x.get("profile") != profile:
                    continue
                key = x.get("plugin"), x["case"]
                arm = by_arm[x["product"]]
                require(key not in arm, "duplicate media case")
                arm[key] = x["result"]
            a, b = by_arm.values()
            require(len(a) == size and a.keys() == b.keys(), "unpaired media tests")
            cases[d + ("." + profile if profile else "")] = [
                (" · ".join(filter(None, k)), a[k], b[k], a[k] == "met", b[k] == "met") for k in a]
    mj = table(dirs["mj"] / "matrix.tsv")
    for profile in ("default", "configured"):
        for code in ("2", "5"):
            ref = "new_api_" + code
            cases["mj." + profile + "." + code] = [
                (x["case"], x[profile], x[ref], x[profile] == "pass", x[ref] == "pass") for x in mj]
    # Both Suno actions end in unknown receipt scenarios. Preserve outcomes in
    # the detailed table and keep them out of delivery counts.
    return pairs_table(cases)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--evidence", required=True, type=Path)
    parser.add_argument("--tag", required=True)
    parser.add_argument("--candidate", required=True)
    parser.add_argument("--native", required=True, type=Path)
    parser.add_argument("--out", required=True, type=Path)
    parser.add_argument("--verify", action="store_true")
    args = parser.parse_args()
    require(re.fullmatch(r"[A-Za-z0-9_-]+", args.tag) and re.fullmatch(r"[a-f0-9]{40}", args.candidate),
            "use a simple evidence tag and full candidate commit")
    dirs = {name: args.evidence / (("drivers" if name == "chat" else name) + "-" + args.tag)
            for name in (*DRIVERS, *MEDIA, "mj", "catalog")}
    dirs["native"] = args.native
    sources = {key: material(folder) for key, folder in dirs.items()}
    recheck(dirs, args.candidate)
    tsv, stats = merge(dirs)
    outcomes, detail = scenario_report(dirs)
    stats.update(candidate=args.candidate, reference=REFERENCE, files=sources,
                 script_sha256=hashlib.sha256(Path(__file__).read_bytes()).hexdigest(),
                 paired_by_family=outcomes, labels_including_reserved=60)
    require(all(material(folder) == sources[name] for name, folder in dirs.items()),
            "evidence changed while reading")
    outputs = {"operations.tsv": tsv, "pairs.tsv": detail,
               "report.json": json.dumps(stats, sort_keys=True, indent=2) + "\n"}
    if not args.verify:
        args.out.mkdir(mode=0o700)
        for name, body in outputs.items():
            with (args.out / name).open("xb") as f:
                f.write(body.encode())
    require({f.name for f in args.out.iterdir()} == outputs.keys(), "unexpected report files")
    for name, body in outputs.items():
        require((args.out / name).read_bytes() == body.encode(), "recomputed evidence differs")
    print(json.dumps({k: v for k, v in stats.items() if k != "files"}, sort_keys=True))


if __name__ == "__main__":
    main()
