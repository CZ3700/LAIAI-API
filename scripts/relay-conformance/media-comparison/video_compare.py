"""Run or verify the configured video plugin supplement, independent of the original 31 cases."""

import csv
import io
import json
import subprocess
import sys
from collections import Counter

import evidence
import run
import video_capture as capture
import video_report as report
import video_wire as wire
import workload as w


def evaluate(name, product, arm, direct, media):
    w.require(arm.keys() == {"trace", "settings", "native"}, "incomplete gateway arm")
    report.check_settings(name, product, arm["settings"])
    trace, native = arm["trace"], arm["native"]
    w.require(trace.keys() == set(capture.CASES), "missing video workflow")
    evidence.check_observer(trace, native)
    previous, rows = {}, {}
    for case in capture.CASES:
        observed = trace[case]
        row = report.judge(name, product, case, observed, direct, media, set(previous))
        for step in observed:
            gateway = step["gateway"]
            if product == "new_api":
                w.require(type(gateway["overloaded"]) is bool, "missing overload sample")
            tasks = {r["id"]: r for r in gateway["tasks"]}
            if any(tasks.get(task) != old for task, old in previous.items()):
                row["missing"].append("earlier_task_changed")
        previous = tasks
        if native["drops"] or native["attempt_drops"]:
            row["missing"].append("native_observer_drops")
        if row["missing"]:
            row["result"] = "unverified"
            row["missing"] = sorted(set(row["missing"]))
        rows[case] = row
    return rows


def table(matrix):
    buf = io.StringIO()
    writer = csv.writer(buf, delimiter="\t", lineterminator="\n")
    fields = ("result", "creates", "accepted", "file_reads", "refresh", "tasks", "http", "issues", "missing")
    writer.writerow(["code", "plugin", "model", "product", "case", *fields])
    for name, profile in wire.PROFILES.items():
        for case in capture.CASES:
            for product in report.PRODUCTS:
                row = matrix[name][product][case]
                writer.writerow(
                    [
                        profile.code,
                        name,
                        profile.model,
                        product,
                        case,
                        *[
                            ",".join("-" if x is None else str(x) for x in row[key])
                            if isinstance(row[key], list)
                            else row[key]
                            for key in fields
                        ],
                    ]
                )
    return buf.getvalue().encode()


def summarize(bundle):
    w.require(set(bundle) == {"inputs", "observations", "media"}, "invalid video evidence")
    meta, observations, media = bundle["inputs"], bundle["observations"], bundle["media"]
    run.check_inputs(meta)
    run.check_media(media)
    w.require(meta.get("video_plan") == capture.registration(), "changed video plan")
    w.require(observations.keys() == wire.PROFILES.keys(), "incomplete video inventory")
    matrix = {}
    budgets = {product: set() for product in report.PRODUCTS}
    counts = {product: Counter() for product in report.PRODUCTS}
    for name in wire.PROFILES:
        record = observations[name]
        w.require(record.keys() == {"direct", *report.PRODUCTS}, "missing comparison arm")
        capture.check_direct(name, record["direct"], media)
        matrix[name] = {}
        for product in report.PRODUCTS:
            arm = record[product]
            rows = evaluate(name, product, arm, record["direct"], media)
            counts[product].update(row["result"] for row in rows.values())
            budgets[product].add(arm["settings"]["max_sends"])
            matrix[name][product] = rows
    w.require(all(len(b) == 1 for b in budgets.values()), "retry budget changed across video plugins")
    data = table(matrix)
    summary = dict(
        scope="configured synthetic POST /v1/videos, GET status, HEAD and GET content",
        candidate=meta["candidate"],
        reference=meta["reference"],
        profiles=len(matrix),
        per_product=len(matrix) * len(capture.CASES),
        counts=counts,
        matrix=matrix,
        observations_sha256=w.sha(w.encode(bundle)),
        matrix_sha256=w.sha(data),
    )
    return summary, data


def collect(args):
    w.require(not args.out.exists(), "output directory must not exist")
    clip = w.make_clip(args.ffmpeg)
    media = w.media_manifest(clip)
    observations = {}
    plan = capture.registration()
    print("Registration", plan, flush=True)
    for name in wire.PROFILES:
        with capture.origin(name, clip) as origin:
            direct = capture.direct(origin)
        capture.check_direct(name, direct, media)
        observations[name] = dict(direct=direct)
    print("Direct controls verified", flush=True)
    with run.gateway_builds(args) as (meta, binary_for):
        meta["video_plan"] = plan
        for i, name in enumerate(wire.PROFILES):
            order = report.PRODUCTS if i % 2 == 0 else report.PRODUCTS[::-1]
            for product in order:
                binary = binary_for(product)
                print("Recording", name, product, flush=True)
                with (
                    capture.origin(name, clip) as origin,
                    run.isolated_arm(args, binary, "video_" + name, origin.url) as gateway,
                ):
                    report.check_settings(name, product, gateway.settings)
                    trace = capture.exercise(name, origin, gateway)
                    data = dict(trace=trace, native=gateway.finish(), settings=gateway.settings)
                observations[name][product] = data
                rows = evaluate(name, product, data, observations[name]["direct"], media)
                print("Outcomes", {k: r["result"] for k, r in rows.items()}, flush=True)
    bundle = dict(inputs=meta, media=media, observations=observations)
    return run.save_capture(args.out, bundle, summarize)


def main():
    args = run.arguments(__doc__)
    summary = run.verify(args.out, summarize) if args.verify else collect(args)
    print("Evidence verified", json.dumps(summary["counts"], sort_keys=True))
    if args.fail_on_difference and any(set(c) - {"met", "unconfirmed"} for c in summary["counts"].values()):
        sys.exit(2)


if __name__ == "__main__":
    try:
        main()
    except (ValueError, KeyError, OSError, RuntimeError, subprocess.SubprocessError) as exc:
        sys.exit(str(exc))
