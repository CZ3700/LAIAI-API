"""Replay task submissions with and without Idempotency-Key on private databases."""
import argparse
from contextlib import ExitStack
import json
from pathlib import Path
import shlex
import subprocess
from tempfile import TemporaryDirectory
from urllib.parse import urlencode

import history as h

PROBE = h.HERE / "task_headers_test.go.txt"
MODES = {"laiai_base": ("plain", "header"), "candidate": ("plain", "header", "enabled")}
ROUTES = ("mj", "ark", "video", "videos")


def capture(tree, pg, arm):
    name = "TestHistoryTaskHeaderProbe"
    target = tree / "core/internal/server/history_task_headers_test.go"
    h.require(not target.exists(), "observer name collision")
    with TemporaryDirectory(prefix="task-keys-", dir="/tmp") as tmp, ExitStack() as stack:
        root = Path(tmp).resolve()
        h.spawn_pg(root, pg, stack)
        dsn = "postgres://cutover@/postgres?" + urlencode(
            dict(host=str(root / "sock"), port=55432, sslmode="disable"))
        h.write_json(root / "overlay.json", {"Replace": {str(target): str(PROBE)}})
        wrapper = root / "loopback"
        wrapper.write_text("#!/bin/sh\nexec " + shlex.join(h.isolation(root, tree, tree / "migrations"))
                           + ' "$@"\n')
        wrapper.chmod(0o700)
        cache = json.loads(h.run("go", "env", "-json", "GOCACHE", "GOMODCACHE"))
        env = {**h.ENV, **cache, "HOME": str(root), "TMPDIR": str(root), "GOMAXPROCS": "2",
               "LAIAI_PG_TEST_DSN": dsn, "GIN_MODE": "release", "G2_TASK_HEADER_MODES": ",".join(MODES[arm])}
        cmd = ["go", "test", "-tags=sonic", "-p=1", "-count=1", "-json", "-timeout=180s",
               "-run=^" + name + "$", "-exec=" + str(wrapper),
               "-overlay=" + str(root / "overlay.json"), "./core/internal/server"]
        raw = subprocess.run(cmd, cwd=tree, env=env, stdout=subprocess.PIPE, timeout=600)
        rows, passes, failures = [], 0, []
        for line in raw.stdout.splitlines():
            event = json.loads(line)
            test = event.get("Test", "")
            if event["Action"] == "fail":
                failures.append(test)
            passes += event["Action"] == "pass" and test == name
            msg = event.get("Output", "")
            if test.startswith(name + "/") and msg.startswith("TASK_HEADER_OBS "):
                rows.append(json.loads(msg.removeprefix("TASK_HEADER_OBS ")))
        h.require(raw.returncode == 0 and passes == 1 and not failures,
                  "observer did not pass: " + ",".join(failures[:8]))
        return rows


def summarize(data):
    h.require(set(data) == set(MODES), "missing build")
    report = []
    for arm, modes in MODES.items():
        rows = data[arm]
        expected = [(route, mode, i) for route in ROUTES for mode in modes for i in (1, 2)]
        h.require([(r["route"], r["mode"], r["step"]) for r in rows] == expected,
                  "unexpected, duplicate or incomplete action")
        for x, y in zip(rows[::2], rows[1::2]):
            for obs in (x, y):
                h.require(all(type(obs[k]) is bool for k in ("id", "repeat", "retention"))
                          and all(type(obs[k]) is int for k in ("http", "sends", "tasks", "holds", "active", "step")),
                          "wrong value type")
                h.require(obs["sends"] == obs["tasks"] == obs["holds"] == obs["active"],
                          "upstream, tasks and holds disagree")
            record = dict(arm=arm, route=x["route"], mode=x["mode"], status=[x["http"], y["http"]],
                          sent=y["sends"], tasks=y["tasks"], active=y["active"],
                          same_id=y["repeat"], retention=x["retention"] and y["retention"])
            report.append(record)
            disabled = x["mode"] == "header" and arm == "candidate"
            enabled = x["mode"] == "enabled"
            code = 200 if x["route"] in ("mj", "ark") else 202
            for obs in (x, y):
                expected_sends = 0 if disabled else (1 if enabled else obs["step"])
                h.require(obs["http"] == (422 if disabled else code) and obs["id"] != disabled
                          and obs["sends"] == expected_sends and obs["retention"] == enabled
                          and obs["repeat"] == (enabled and obs["step"] == 2),
                          "changed replay behavior: " + arm + "/" + x["route"] + "/" + x["mode"])
    return report


def main():
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument("--base", type=Path, required=True)
    p.add_argument("--candidate", type=Path, default=h.ROOT)
    p.add_argument("--pg-bin", type=Path, required=True)
    p.add_argument("--out", type=Path, required=True)
    p.add_argument("--verify", action="store_true")
    args = p.parse_args()
    trees = {"laiai_base": args.base.resolve(), "candidate": args.candidate.resolve()}
    pg = args.pg_bin.resolve()
    out = args.out.resolve()

    def sources():
        rev = {arm: h.revision(tree, arm) for arm, tree in trees.items()}
        h.require(rev["candidate"] != h.BASE, "separate candidate required")
        return dict(revisions=rev, collector=h.digest(Path(__file__)), fixture=h.digest(PROBE),
                    postgres=h.digest(pg / "postgres"), go=h.run("go", "version"))

    before = sources()
    if not args.verify:
        out.mkdir(mode=0o700)
        for arm, tree in trees.items():
            h.write_json(out / (arm + ".json"), capture(tree, pg, arm))
    observations = {arm: json.loads((out / (arm + ".json")).read_bytes()) for arm in trees}
    result = dict(before, rows=summarize(observations),
                  files={arm: h.digest(out / (arm + ".json")) for arm in trees})
    h.require(sources() == before, "source changed during replay")
    if not args.verify:
        h.write_json(out / "summary.json", result)
    h.require(set(f.name for f in out.iterdir()) == {"laiai_base.json", "candidate.json", "summary.json"}
              and json.loads((out / "summary.json").read_bytes()) == result, "replay summary changed")
    print(len(result["rows"]), "observed pairs, including four deliberate default refusals")


if __name__ == "__main__":
    main()
