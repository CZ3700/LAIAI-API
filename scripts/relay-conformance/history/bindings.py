"""Port retired *test entry points* only. Never alter the main history report."""

import argparse
from contextlib import contextmanager, nullcontext
import json
import os
from pathlib import Path
import re
import shlex
import shutil
import subprocess
import time
from tempfile import TemporaryDirectory

import history as h

BRIDGE = h.HERE / "bindings_test.go.txt"
PACKAGE = h.MODULE + h.RELAY.rstrip("/")
GONE = "TestBreakerPickerReopenBypass"
REASONS = {
    "want prefix": "affinity-prefix",
    "must fail open on counter error": "create-rpm-error-policy",
    "blocked; must fail open on redis error": "model-rpm-error-policy",
    "TPM limiter must fail open": "token-error-policy",
}


def attribution(event):
    if event.get("Action") == "output" and event.get("Test"):
        for phrase, label in REASONS.items():
            if phrase in event.get("Output", ""):
                return label


def ported(tests):
    keep = set(tests) - {PACKAGE + ":" + GONE}
    if len(tests) != 16 or len(keep) != 15:
        raise ValueError("expected precisely the legacy picker to be retired")
    return keep


def check_assertions(old, new):
    def conditions(s):
        s = s[s.index("func Test") :]
        return [
            v.strip()
            for v in s.splitlines()
            if v.strip().startswith(
                ("if ", "for ", "switch ", "case ", "t.Fatal", "t.Error", "t.Run", "func Test", "t.Skip")
            )
        ]

    if conditions(old.replace("len(fc.m)", "currentKeys(t, r)")) != conditions(new):
        raise ValueError("legacy check changed")


def translate(file, text):
    if file == "breaker_test.go":
        text = text[: text.index("func " + GONE + "(")]
    original = text
    if file == "breaker_test.go":
        text = text.replace("(*Relay, *time.Time)", "(*boundCircuit, *time.Time)")
        text = text.replace("return r, &now", "return bindCircuit(r), &now")
    if file == "affinity_test.go":
        text = re.sub(r"\t\tbreakerStates: .*?\n", "", text)
        text = text.replace("r.breakerNote(", "bindCircuit(r).breakerNote(")
    if file.startswith("ratelimit_"):
        text = text.replace("rateTestRelay(fc,", "rateTestRelay(t, fc,")
        text = text.replace("len(fc.m)", "currentKeys(t, r)")
    if file == "ratelimit_p22_test.go":
        text = text.replace("rc rateCounter", "t *testing.T, rc *fakeCounter")
        text = text.replace("return &Relay{", "r := &Relay{")
        text = re.sub(r"\t\trate: +rc,\n", "", text)
        text = text.replace("time.Now()", "historicalNow()").replace("time.Now,", "historicalNow,")
        text = text.replace("\t}\n}\n\n// P2-2", "\t}\n\tbindRedis(t,r,rc.err)\n\treturn r\n}\n\n// P2-2", 1)
    if file == "tpm_test.go":
        text = text.replace("tc tpmCounter", "t *testing.T, tc *fakeTPMCounter")
        text = text.replace(
            "modelTPM int) *Relay {\n\treturn &Relay{", "modelTPM int) *boundTPM {\n\tr := &Relay{"
        )
        text = re.sub(r"^\t+(?:tpmWindows|tpm): +.*\n", "", text, flags=re.M)
        text = text.replace(
            "\t}\n}\n\nfunc Test", "\t}\n\tbindRedis(t,r,tc.err)\n\treturn bindTPM(r)\n}\n\nfunc Test"
        )
        text = text.replace("tpmTestRelay(fc,", "tpmTestRelay(t, fc,")
        text = text.replace("\t\tr := &Relay{", "\t\tr := bindTPM(&Relay{")
        text = text.replace(
            "\n\t\t}\n\t\tepoch, ok := r.reserveTPM(ctx, 5,",
            "\n\t\t})\n\t\tepoch, ok := r.reserveTPM(ctx, 5,",
        )
    check_assertions(original, text)
    return text


def overlay(folder, old, new, tree, candidate):
    # Compile just the five old files with the production package on each side.
    mapping = {str(tree / k): "" for k in new if k.startswith(h.RELAY) and "/" not in k[len(h.RELAY) :]}
    for key in sorted(h.RETIRED):
        file = old[key]
        output = folder / file.name
        output.write_text(translate(file.name, file.read_text()) if candidate else file.read_text())
        mapping[str(tree / key)] = str(output)
    if candidate:
        shim = tree / h.RELAY / "history_bindings_test.go"
        h.require(not shim.exists(), "unexpected name collision")
        path = folder / shim.name
        path.write_bytes(BRIDGE.read_bytes())
        mapping[str(shim)] = str(path)
    path = folder / "overlay.json"
    h.write_json(path, {"Replace": mapping})
    return path


@contextmanager
def private_redis(folder):
    sock = folder / "sock" / "r.sock"
    sock.parent.mkdir(mode=0o700)
    binary = shutil.which("redis-server")
    h.require(binary, "Redis is required")
    cmd = [
        binary,
        "--port",
        "0",
        "--unixsocket",
        str(sock),
        "--unixsocketperm",
        "700",
        "--save",
        "",
        "--appendonly",
        "no",
        "--dir",
        str(folder),
        "--daemonize",
        "no",
    ]
    with subprocess.Popen(cmd, cwd=folder, env={"HOME": str(folder)}, stdout=subprocess.DEVNULL) as server:
        try:
            deadline = time.monotonic() + 4
            while not sock.exists():
                h.require(
                    server.poll() is None and time.monotonic() < deadline, "private Redis failed to start"
                )
                time.sleep(0.02)
            yield
            h.require(server.poll() is None, "private Redis quit during replay")
        finally:
            if server.poll() is None:
                server.terminate()
                try:
                    server.wait(3)
                except subprocess.TimeoutExpired:
                    server.kill()


def execute(folder, tree, old, output, candidate):
    path = overlay(folder, old, h.sources(tree), tree, candidate)
    wrapper = folder / "loopback"
    wrapper.write_text(
        "#!/bin/sh\nexec " + shlex.join(h.isolation(folder, tree, tree / "migrations")) + ' "$@"\n'
    )
    wrapper.chmod(0o700)
    cache = json.loads(h.run("go", "env", "-json", "GOCACHE", "GOMODCACHE"))
    env = {**h.ENV, **cache, "HOME": str(folder), "TMPDIR": str(folder), "GOMAXPROCS": "2"}
    cmd = [
        "go",
        "test",
        "-tags=sonic",
        "-race",
        "-count=1",
        "-json",
        "-timeout=3m",
        "-exec=" + str(wrapper),
        "-overlay=" + str(path),
        "./" + h.RELAY.rstrip("/"),
    ]
    fixture_failed = False
    reasons = {}
    with (
        private_redis(folder) if candidate else nullcontext(),
        subprocess.Popen(cmd, cwd=tree, env=env, stdout=subprocess.PIPE) as proc,
        output.open("x") as log,
    ):
        for line in proc.stdout:
            event = json.loads(line)
            if re.search("HISTORY_REDIS_|WARNING: DATA RACE|panic:", event.get("Output", "")):
                fixture_failed = True
            label = attribution(event)
            if label:
                reasons[event["Test"]] = label
            item = h.preserve(event)
            if item:
                print(json.dumps(item, ensure_ascii=False), file=log)
    h.require(not fixture_failed, "fixture, panic or race failure, invalid replay")
    return proc.returncode, reasons


def report(base, candidate, tests):
    result = h.compare(base, candidate, tests)
    result["matching"] = result.pop("unchanged")
    for row in result["rows"]:
        row["support"] = "retired-picker" if row["test"] == GONE else "adapted-internal-api"
    return result


def main():
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument("--base", type=Path, required=True)
    p.add_argument("--candidate", type=Path, default=h.ROOT)
    p.add_argument("--out", type=Path, required=True)
    p.add_argument("--verify", action="store_true")
    args = p.parse_args()
    os.umask(0o077)
    out = args.out.resolve()
    trees = {"base": args.base.resolve(), "candidate": args.candidate.resolve()}
    old = h.sources(trees["base"])
    tests = {k: v for k, v in h.inventory(old).items() if v in h.RETIRED}
    keys = {"base": set(tests), "candidate": ported(tests)}
    meta = out / "manifest.json"
    summary = out / "summary.json"
    if not args.verify:
        out.mkdir(parents=True, exist_ok=False)
    locked = {
        "bridge": h.digest(BRIDGE),
        "collector": h.digest(Path(__file__)),
        "history": h.digest(Path(h.__file__)),
        "inventory": h.fingerprint(tests),
        "translated": h.fingerprint({k: translate(old[k].name, old[k].read_text()) for k in h.RETIRED}),
    }
    data = (
        json.loads(meta.read_bytes())
        if args.verify
        else {"locked": locked, "go": h.run("go", "version"), "redis": h.run("redis-server", "--version")}
    )
    h.require(
        data["locked"] == locked and data["go"].split()[2] == "go1.26.10", "fixture or toolchain changed"
    )
    results, unclassified = {}, {}
    for name, tree in trees.items():
        role = "laiai_base" if name == "base" else "candidate"
        commit = h.revision(tree, role)
        h.require(name == "base" or commit != h.BASE, "use a separate candidate")
        output = out / (name + ".jsonl")
        if not args.verify:
            with TemporaryDirectory(prefix="bridge-", dir="/tmp") as tmp:
                code, reasons = execute(Path(tmp).resolve(), tree, old, output, name == "candidate")
            data[name] = dict(commit=commit, events=h.digest(output), code=code, reasons=reasons)
            h.require(h.revision(tree, role) == commit, "version changed during replay")
        arm = data[name]
        h.require(
            arm["commit"] == commit and arm["events"] == h.digest(output), "different version or events"
        )
        with output.open() as stream:
            results[name] = h.grade((json.loads(s) for s in stream), keys[name], arm["code"])
        failed = set()
        for key, row in results[name].items():
            if row["status"] == "fail":
                case = key.split(":", 1)[1]
                failed.update({case + "/" + sub for sub in row["failures"]} or {case})
        h.require(
            set(arm["reasons"]) <= failed and set(arm["reasons"].values()) <= set(REASONS.values()),
            "attribution must name a failed check",
        )
        unclassified[name] = sorted(failed - arm["reasons"].keys())
        for row in results[name].values():
            h.require(row["status"] != "skip" and not row["skipped"], "skipped checks")
            h.require(name != "base" or row["status"] == "pass", "old control failed")
    result = dict(
        manifest=h.fingerprint(data),
        reasons=data["candidate"]["reasons"],
        unclassified=unclassified,
        **report(results["base"], results["candidate"], tests),
    )
    if args.verify:
        h.require(result == json.loads(summary.read_bytes()), "different report")
    else:
        h.write_json(meta, data)
        h.write_json(summary, result)
    print(json.dumps(result["counts"], sort_keys=True))
    h.require(not any(unclassified.values()), "inspect unclassified failures before using the result")


if __name__ == "__main__":
    main()
