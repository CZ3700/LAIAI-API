"""Diagnose R14 windows. No injections, substitutions or changes to the gate."""

import argparse
from collections import Counter, defaultdict
import json
from pathlib import Path
import subprocess
import sys

REPLAY = Path(__file__).resolve().parent.parent / "replay"
sys.path.insert(0, str(REPLAY))
from build import digest, fingerprint
from evidence import distribution, lines

SEGMENTS = ("before_transport", "until_headers", "headers_to_commit", "after_commit", "handler", "client_first")


def measure(client, arrivals, calls):
    if (client["status"] != 200 or not client["valid"] or not client["in_window"]
            or client["written"] != 1):
        return "client_failure", None
    if len(arrivals) != 1 or arrivals[0][1]["status"] != client["status"]:
        return "ingress", None
    if not calls:
        return "not_dispatched", None
    if len(calls) != 1:
        return "multiple_dispatches", None
    node, ingress = arrivals[0]
    remote_node, transport = calls[0]
    if remote_node != node:
        return "cross_node", None
    if transport["status"] != 200 or transport["error"] or transport["writes"] != 1:
        return "transport", None
    # Gateway points share a process-relative epoch. The client's elapsed
    # duration is a separate observation, never subtracted from these points.
    points = [ingress["at_ns"], transport["at_ns"], transport["end_ns"],
              ingress["committed_ns"], ingress["end_ns"]]
    first = client["first_ns"]
    if (any(type(v) is not int or v < 0 for v in [*points, first]) or
            not first or not points[3] or sorted(points) != points):
        return "clock", None
    values = [end - start for start, end in zip(points, points[1:])]
    return "one_dispatch", [*values, points[-1] - points[0], first]


def breakdown(clients, nodes):
    wanted = {c["ref"] for c in clients}
    if len(wanted) != len(clients):
        raise ValueError("duplicate client reference")
    events = {"ingress": defaultdict(list), "transport": defaultdict(list)}
    for index, node in enumerate(nodes):
        for event in node:
            if event["kind"] in events and event["ref"] in wanted:
                events[event["kind"]][event["ref"]].append((index, event))
    counts = Counter()
    samples = {key: [] for key in SEGMENTS}
    for client in clients:
        ref = client["ref"]
        state, values = measure(client, events["ingress"][ref], events["transport"][ref])
        counts[state] += 1
        if values is not None:
            for key, value in zip(SEGMENTS, values):
                samples[key].append(value)
    return dict(offers=len(clients), population=dict(counts),
                ms={k: distribution(v) if v else None for k, v in samples.items()})


def diagnose(folder):
    subprocess.run([sys.executable, "-B", REPLAY / "run.py", "--out", folder, "--verify"],
                   stdout=subprocess.DEVNULL, check=True)
    registration = json.loads((folder / "registration.json").read_bytes())
    config = registration["settings"]
    windows = []
    for i, plan in enumerate(registration["plans"]):
        block = folder / "blocks" / f"{i:04d}"
        pair = json.loads((block / "pair.json").read_bytes())
        for arm in plan["arms"]:
            path = block / arm
            clients = lines(path / "client.jsonl")
            node_logs = (lines(path / f"node{n+1}.jsonl") for n in range(config["nodes"]))
            peer = pair["arms"][arm]
            if len(clients) != plan["count"]:
                raise ValueError("incomplete client population")
            windows.append(dict(slot=i, arm=arm, scene=plan["scene"], phase=plan["phase"],
                                round=plan["round"], missing=peer["missing"], workload=pair["workload_id"],
                                source=fingerprint(pair["digests"]), **breakdown(clients, node_logs)))
    return dict(registration=fingerprint(registration), progress=json.loads((folder / "progress.json").read_bytes()),
                gate_sha256=digest(folder / "gate.json"), profile=config["profile"], nodes=config["nodes"],
                mode=config["mode"], revisions=registration["revisions"], windows=windows)


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("capture", type=Path, help="a complete R14 smoke, pilot, or study directory")
    parser.add_argument("--out", type=Path, required=True)
    args = parser.parse_args()
    result = diagnose(args.capture)
    with args.out.open("x", encoding="utf-8") as f:
        json.dump(result, f, indent=2, ensure_ascii=False, allow_nan=False)
        f.write("\n")
    print("Diagnosed", len(result["windows"]), "windows. Original gate unchanged.")


if __name__ == "__main__":
    main()
