"""Isolated, time-bound exercise of the media.workflow writer allowlist."""

import argparse
from hashlib import sha256
import json
import os
from pathlib import Path
import re
import subprocess
from tempfile import TemporaryDirectory


HERE = Path(__file__).resolve().parent
PHASES = ("pilot", "one", "five", "quarter", "withdraw", "resume", "all", "drain")
BOUNDARIES = [0, 1, 4, 5, 24, 25, 49, 59, 98, 99]
FIXTURES = ("rollout", "origin", "audit")
FILES = (
    "roster.json",
    "stages.jsonl",
    "client.jsonl",
    "upstream.jsonl",
    "unexpected.json",
    "tasks.jsonl",
    "attempts.jsonl",
    "drain.json",
)


def require(ok, detail):
    if not ok:
        raise ValueError(detail)


def canon(obj):
    return json.dumps(obj, sort_keys=True, allow_nan=False, ensure_ascii=False, separators=(",", ":"))


def parse(text):
    def pairs(items):
        d = dict(items)
        require(len(d) == len(items), "duplicate key")
        return d

    def reject(_):
        raise ValueError("nonfinite number")

    return json.loads(text, object_pairs_hook=pairs, parse_constant=reject)


def equal(actual, expected, where):
    require(canon(actual) == canon(expected), where)


def digest(blob):
    return sha256(blob).hexdigest()


def index(rows, field):
    result = {r[field]: r for r in rows}
    require(len(result) == len(rows), "duplicate " + field)
    return result


def rank(people):
    pool = people["pool"]
    require(
        type(pool) is list and len(pool) == 100 and len(set(pool)) == 100 and people["pilot"] not in pool,
        "invalid rollout pool",
    )
    require(all(type(k) is int and k > 0 for k in [*pool, people["pilot"]]), "invalid org")
    return sorted(pool, key=lambda n: digest(f"rollout-v1/{n}".encode()))


def plan(mode, people):
    require(mode in ("smoke", "full"), "unknown mode")
    pilot, ranks = people["pilot"], rank(people)
    order = [ranks[i] for i in range(100) if i not in BOUNDARIES] + [ranks[i] for i in BOUNDARIES]
    result = []
    for phase, limit in zip(PHASES, (0, 1, 5, 25, 0, 25, 100, 0)):
        long = phase != "drain" and mode == "full"
        work = order * 6 if long else order[-10:]
        enabled = ranks[:limit]
        if phase == "pilot":
            enabled, work = [pilot], [pilot] * len(work)
        result.append(dict(phase=phase, enabled=enabled, duration=1800 if long else 0, work=work))
    return result


def offset(batch):
    return batch // 2 * 60 + batch % 2 * 12


def windows(planned, rows):
    require(len(rows) == len(planned), "incomplete phases")
    last = 0
    for p, r in zip(planned, rows):
        start, finish = r["start"], r["finish"]
        equal([r["phase"], r["enabled"]], [p["phase"], p["enabled"]], "policy or phase changed")
        require(
            type(start) is type(finish) is int
            and 0 <= start - last <= 5000
            and 0 <= finish - start - p["duration"] * 1000 <= 30000,
            "wrong hold duration",
        )
        last = finish


def attempt(row, request, org):
    equal(
        row,
        dict(
            request_id=request,
            org_id=org,
            attempt=1,
            operation="task_create",
            terminal="completed",
            delivery="available",
            stream=False,
        ),
        "wrong attempt or owner",
    )


def audit(out, mode):
    def records(name):
        with (out / (name + ".jsonl")).open() as f:
            return [parse(line) for line in f]

    people = parse((out / "roster.json").read_bytes())
    equal(
        parse((out / "unexpected.json").read_bytes()),
        dict(count=0, samples=[]),
        "unexpected origin activity",
    )
    planned = plan(mode, people)
    stages = records("stages")
    windows(planned, stages)
    client = index(records("client"), "seq")
    suppliers = index(records("upstream"), "tag")
    tasks = index(records("tasks"), "task")
    attempts = index(records("attempts"), "request_id")
    ids = set()
    sequence = 0
    totals = []
    for step, p in enumerate(planned):
        phase = p["phase"]
        v2 = 0
        for i, org in enumerate(p["work"]):
            sequence += 1
            row = client.pop(sequence)
            task, request = row["task"], row["request"]
            tag = f"item-{sequence:05d}"
            require(
                type(task) is str
                and task.startswith("tsk_")
                and type(request) is str
                and request
                and task != request
                and not ({task, request} & ids),
                "reused task or request",
            )
            ids.update((task, request))
            modern = org in p["enabled"]
            v2 += int(modern)
            crossed = i >= len(p["work"]) - 10 and step < len(planned) - 1
            finish_stage = step + int(crossed)
            start, finish = row["start"], row["finish"]
            due = stages[step]["start"] + offset(i // 10) * 1000
            require(
                type(start) is type(finish) is int
                and 0 <= start - due <= 10000
                and start <= stages[step]["finish"]
                and start <= finish
                and stages[finish_stage]["start"] <= finish <= stages[finish_stage]["finish"],
                "wrong batch clock",
            )
            payload = digest(("test-asset/" + tag + "\n").encode() * 32)
            equal(
                row,
                dict(
                    seq=sequence,
                    org=org,
                    phase=phase,
                    task=task,
                    request=request,
                    start=start,
                    finish=finish,
                    replay=int(modern),
                    deny=int(not modern),
                    cross=404,
                    body=payload,
                    channel="managed" if modern else "direct",
                ),
                "wrong client or artifact",
            )
            equal(
                suppliers.pop(tag),
                dict(tag=tag, creates=1, polls=1, files=1, remote="remote-" + tag),
                "wrong side effect",
            )
            equal(
                tasks.pop(task),
                dict(
                    task=task,
                    org=org,
                    remote="remote-" + tag,
                    version=2 if modern else 1,
                    captured=True,
                    logged=True,
                    stored_attempts=int(modern),
                    terminal=True,
                    artifact=int(modern),
                    request=request if modern else "",
                ),
                "state or settlement mismatch",
            )
            if modern:
                attempt(attempts.pop(request), request, org)
        totals.append(
            dict(
                phase=phase,
                seconds=(stages[step]["finish"] - stages[step]["start"]) / 1000,
                v1=len(p["work"]) - v2,
                v2=v2,
            )
        )
    require(not (client or suppliers or tasks or attempts), "unmatched evidence")
    modern = sum(v["v2"] for v in totals)
    equal(
        parse((out / "drain.json").read_bytes()),
        dict(
            tasks=sequence,
            runs=modern,
            holds=sequence,
            captures=sequence,
            logs=sequence,
            active=0,
            bad=0,
            leases=0,
            artifacts=modern,
            steps=modern,
        ),
        "pending or unaccounted task",
    )
    return dict(
        mode=mode,
        phases=totals,
        tasks=sequence,
        modern=modern,
        legacy_without_step_trace=sequence - modern,
        cross_phase=10 * (len(stages) - 1),
        idempotent_replays=modern,
        declined_fresh_keys=sequence - modern,
        policy_seconds=sum(p["duration"] for p in planned),
    )


def git(tree, *args):
    return subprocess.check_output(["git", *args], cwd=tree, text=True).strip()


def fixtures():
    return {
        p: digest((HERE / p).read_bytes()) for p in ["rollout.py", *(k + "_test.go.txt" for k in FIXTURES)]
    }


def collect(tree, mode, commit, out):
    def clean():
        require(
            git(tree, "rev-parse", "HEAD") == commit and not git(tree, "status", "--porcelain"),
            "candidate changed or dirty",
        )

    clean()
    require(not out.exists() and not out.is_relative_to(tree), "use a new output outside the candidate")
    env = {
        k: v
        for k, v in os.environ.items()
        if k
        in (
            "HOME",
            "PATH",
            "GOMODCACHE",
            "GOCACHE",
            "SDKROOT",
            "CC",
            "CXX",
            "DEVELOPER_DIR",
            "LAIAI_PG_TEST_DSN",
            "TMPDIR",
        )
    }
    env.update(
        GOENV="off",
        GOWORK=str(tree / "go.work"),
        GOMAXPROCS="2",
        GOPROXY="off",
        GOSUMDB="off",
        GOTOOLCHAIN="local",
        GOTELEMETRY="off",
        GIN_MODE="release",
        RAMP_MODE=mode,
        RAMP_COMMIT=commit,
        RAMP_OUT=str(out),
    )
    lock = fixtures()
    with TemporaryDirectory(prefix="relay-allowlist-", dir="/tmp") as tmp:
        root = Path(tmp).resolve()
        sources = {}
        for k in FIXTURES:
            dest = tree / "core/internal/server" / ("g4_writer_" + k + "_test.go")
            require(not dest.exists(), "overlay collides with source")
            src = root / dest.name
            src.write_bytes((HERE / (k + "_test.go.txt")).read_bytes())
            sources[str(dest)] = str(src)
        path = root / "overlay.json"
        path.write_text(canon({"Replace": sources}))
        version = subprocess.check_output(["go", "env", "GOVERSION"], env=env, cwd=tree, text=True).strip()
        require(version == "go1.26.10", "use Go 1.26.10")
        command = [
            "go",
            "test",
            "-count=1",
            "-tags=sonic,g4restart",
            "-overlay=" + str(path),
            "-json",
            "-timeout=" + ("4h" if mode == "full" else "6m"),
            "-run=^TestRelayWriterRamp$",
            "./core/internal/server",
        ]
        started = passed = 0
        with subprocess.Popen(command, cwd=tree, env=env, stdout=subprocess.PIPE) as proc:
            for line in proc.stdout:
                e = parse(line)
                if e.get("Test") == "TestRelayWriterRamp":
                    started += e["Action"] == "run"
                    passed += e["Action"] == "pass"
                for token in re.findall(
                    r"(?:RAMP_[A-Z0-9_]+|g4_writer_\w+\.go:\d+|SQLSTATE [0-9A-Z]{5})", e.get("Output", "")
                ):
                    print(token, flush=True)
        require(proc.returncode == 0 and started == passed == 1, "incomplete or failed rollout")
    clean()
    require(lock == fixtures(), "runner changed")
    manifest = dict(
        mode=mode,
        commit=commit,
        go=version,
        fixtures=lock,
        files={k: digest((out / k).read_bytes()) for k in FILES},
    )
    (out / "manifest.json").write_text(canon(manifest) + "\n")
    (out / "summary.json").write_text(canon(audit(out, mode)) + "\n")


def main():
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument("--mode", choices=("smoke", "full"), required=True)
    p.add_argument("--candidate", type=Path)
    p.add_argument("--commit", required=True)
    p.add_argument("--out", required=True, type=Path)
    p.add_argument("--verify", action="store_true")
    args = p.parse_args()
    require(re.fullmatch("[a-f0-9]{40}", args.commit), "require exact revision")
    os.umask(0o077)
    out = args.out.resolve()
    if args.verify:
        require(args.candidate is None, "verify only the archive")
    else:
        tree = (args.candidate or HERE.parents[2]).resolve()
        collect(tree, args.mode, args.commit, out)
    expected = dict(
        mode=args.mode,
        commit=args.commit,
        go="go1.26.10",
        fixtures=fixtures(),
        files={k: digest((out / k).read_bytes()) for k in FILES},
    )
    equal(parse((out / "manifest.json").read_bytes()), expected, "source, mode or evidence changed")
    summary = audit(out, args.mode)
    equal(parse((out / "summary.json").read_bytes()), summary, "summary changed")
    print(canon(summary))


if __name__ == "__main__":
    main()
