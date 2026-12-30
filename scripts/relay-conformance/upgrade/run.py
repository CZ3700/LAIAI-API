"""Exercise a real be8e318 writer, new readers and a versioned worker on isolated PostgreSQL."""

import argparse
from collections import Counter
from contextlib import ExitStack
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
import json
import os
from pathlib import Path
import re
import subprocess
import sys
import tempfile
from threading import Lock, Thread

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE.parent / "replay"))
from build import BASE, ENV, ROOT, digest, revision, run, write_json
from cluster import Process, clean_env, isolation

VERSION = "relay-pg-upgrade-v1"
MINIMUM_SCHEMA = 26
FIXTURE = HERE / "cutover_test.go.txt"
PHASES = ("legacy", "migrate", "default", "readback", "enable", "drain")
OLD = {"legacy", "readback"}
PREVIOUS = 15
LIMITS = {
    "legacy": (
        ("POST", 1, "accepted"),
        ("GET", 1, "succeeded"),
        ("POST", 2, "accepted"),
        ("GET", 2, "running"),
        ("POST", 3, "accepted"),
    ),
    "migrate": (),
    "default": (
        ("POST", 4, "accepted"),
        ("GET", 2, "succeeded"),
        ("GET", 3, "failed"),
        ("GET", 4, "succeeded"),
    ),
    "readback": (),
    "enable": (("POST", 5, "accepted"),),
    "drain": (
        ("POST", 6, "accepted"),
        ("GET", 5, "succeeded"),
        ("GET", 6, "succeeded"),
        ("GET", 5, "downloaded"),
    ),
}


def expect(phase, releases=MINIMUM_SCHEMA):
    old = ["succeeded", "running", "queued"]
    settled = ["succeeded", "succeeded", "failed", "succeeded"]
    if phase in ("legacy", "migrate"):
        states, versions, balance, held = old, [] if phase == "legacy" else [1] * 3, 49, "6.318"
    elif phase in ("default", "readback"):
        states, versions, balance, held = settled, [1] * 4, 47, "0"
    elif phase == "enable":
        states, versions, balance, held = settled + ["queued"], [1] * 4 + [2], 47, "3.159"
    elif phase == "drain":
        states, versions, balance, held = settled + ["succeeded"] * 2, [1] * 4 + [2, 1], 45, "0"
    else:
        raise ValueError("unregistered phase")
    migrations = {"legacy": PREVIOUS, "migrate": releases - PREVIOUS}.get(phase, 0)
    return dict(
        phase=phase,
        statuses=states,
        versions=versions,
        migrations=migrations,
        posted=str(balance),
        held=held,
        captured=states.count("succeeded"),
        released=states.count("failed"),
        open=states.count("queued") + states.count("running"),
        repeats=1 if phase == "enable" else 0,
    )


def require(ok, why):
    if not ok:
        raise ValueError(why)


def is_digest(value, size=64):
    return isinstance(value, str) and re.fullmatch(r"[0-9a-f]{%d}" % size, value) is not None


def same(a, b):
    return json.dumps(a, sort_keys=True, allow_nan=False) == json.dumps(b, sort_keys=True, allow_nan=False)


def audit(data, candidate, fixture, runner, releases):
    require(
        set(data)
        == {
            "schema",
            "legacy",
            "candidate",
            "binaries",
            "fixture",
            "runner",
            "releases",
            "go",
            "postgres",
            "race",
            "steps",
            "wire",
        },
        "report fields",
    )
    require(
        data["legacy"] == BASE
        and data["schema"] == VERSION
        and is_digest(candidate, 40)
        and candidate == data["candidate"]
        and candidate != BASE
        and fixture == data["fixture"]
        and runner == data["runner"]
        and releases == data["releases"]
        and type(data["releases"]) is int
        and releases >= MINIMUM_SCHEMA
        and is_digest(fixture)
        and is_digest(runner),
        "release boundary",
    )
    require(
        set(data["binaries"]) == {"legacy", "candidate"}
        and all(is_digest(v) for v in data["binaries"].values())
        and len(set(data["binaries"].values())) == 2,
        "need both executables",
    )
    go = re.fullmatch(r"go1\.26\.(\d+)", data["go"])
    require(
        type(data["race"]) is bool and go and int(go[1]) >= 10 and re.fullmatch(r"16\.\d+", data["postgres"]),
        "runtime",
    )
    require(isinstance(data["steps"], list) and len(data["steps"]) == len(PHASES), "missing stage")
    require(isinstance(data["wire"], list), "missing provider events")
    session_ids, want = set(), []
    for phase, step in zip(PHASES, data["steps"]):
        row = step.copy()
        pid = row.pop("backend", None)
        require(type(pid) is int and pid > 0 and pid not in session_ids, "stages must reconnect")
        session_ids.add(pid)
        if phase == "migrate":
            tables, populated, rows = (row.pop(k, None) for k in ("tables", "populated", "rows"))
            before, after = row.pop("before", None), row.pop("after", None)
            require(
                all(type(x) is int for x in (tables, populated, rows))
                and tables >= populated >= 8
                and rows >= populated
                and tables >= 30
                and is_digest(before)
                and before == after,
                "pre-existing records changed",
            )
        require(same(row, expect(phase, releases)), f"cutover mismatch in {phase}")
        want.extend(dict(phase=phase, method=m, remote=n, outcome=s) for m, n, s in LIMITS[phase])

    # Different workers may claim and query an eligible batch in different order.
    def by_row(rows):
        return Counter(json.dumps(x, sort_keys=True) for x in rows)

    require(by_row(want) == by_row(data["wire"]), "poll or submission multiplicity")
    return dict(
        legacy_tables=tables, legacy_rows=rows, accepted=6, captured=5, released=1, posted="45", held="0"
    )


def decode(raw):
    def distinct(pairs):
        result = dict(pairs)
        require(len(result) == len(pairs), "duplicate JSON field")
        return result

    return json.loads(raw, object_pairs_hook=distinct)


class Upstream(BaseHTTPRequestHandler):
    """A single external witness survives all process restarts."""

    def log_message(self, *args):
        pass

    def do_POST(self):
        self.exchange("POST")

    def do_GET(self):
        self.exchange("GET")

    def exchange(self, method):
        try:
            if method == "GET" and self.path == "/clip-5.mp4":
                require(
                    self.server.phase == "drain"
                    and not any(self.headers.get(k) for k in ("Authorization", "Cookie", "X-Api-Key")),
                    "unexpected artifact request",
                )
                body = b"synthetic-product-number-5"
                with self.server.lock:
                    self.server.events.append(
                        dict(phase="drain", method=method, remote=5, outcome="downloaded")
                    )
                self.send_response(200)
                self.send_header("Content-Type", "video/mp4")
                self.send_header("Content-Length", str(len(body)))
                self.end_headers()
                self.wfile.write(body)
                return
            require(self.headers.get("Authorization") == "Bearer sk-upstream-secret", "credential")
            root = "/api/v3/contents/generations/tasks"
            with self.server.lock:
                phase = self.server.phase
                if method == "POST":
                    length = int(self.headers.get("Content-Length", 0))
                    require(self.path == root and 0 < length < 65536, "bad submission")
                    doc = decode(self.rfile.read(length))
                    require(
                        doc["model"] == "seedance-test" and doc["content"][0]["type"] == "text",
                        "misrouted body",
                    )
                    self.server.posts += 1
                    n = self.server.posts
                    outcome, response = "accepted", {"id": f"cgt-{n}"}
                else:
                    found = re.fullmatch(root + r"/cgt-([1-6])", self.path)
                    require(found is not None, "bad poll")
                    n = int(found[1])
                    require(self.server.posts >= n, "unrecognized task")
                    outcome = (
                        "running" if n == 2 and phase == "legacy" else "failed" if n == 3 else "succeeded"
                    )
                    response = dict(id=f"cgt-{n}", status=outcome)
                    if outcome == "succeeded":
                        host = (
                            f"http://127.0.0.1:{self.server.server_port}" if n == 5 else "https://cdn.invalid"
                        )
                        response.update(
                            content=dict(video_url=f"{host}/clip-{n}.mp4"),
                            usage=dict(completion_tokens=100000),
                        )
                    if outcome == "failed":
                        response["error"] = {"code": "internal", "message": "provider-private-details"}
                self.server.events.append(dict(phase=phase, method=method, remote=n, outcome=outcome))
            body = json.dumps(response, separators=(",", ":")).encode()
            self.send_response(200)
            self.send_header("Content-Type", "application/json")
            self.send_header("Content-Length", str(len(body)))
            self.end_headers()
            self.wfile.write(body)
        except (KeyError, ValueError, IndexError, TypeError, OSError):
            self.server.events.append({"invalid": True})
            self.send_error(400)


def compile_service(name, tree, folder, race):
    output = folder / f"{name}.test"
    overlay = folder / f"{name}.json"
    target = tree / "core/internal/server/version_cutover_test.go"
    require(not target.exists(), "overlay would replace repository code")
    write_json(overlay, {"Replace": {str(target): str(FIXTURE)}})
    cmd = ["go", "test", "-c", "-tags=sonic", "-overlay", str(overlay), "-o", str(output)]
    if race:
        cmd.append("-race")
    subprocess.run(cmd + ["./core/internal/server"], check=True, cwd=tree, env=ENV, timeout=360)
    return output


def spawn_pg(root, pg_bin, stack):
    db = root / "pg"
    sock = root / "sock"
    sock.mkdir(mode=0o700)
    subprocess.run(
        [
            pg_bin / "initdb",
            "-D",
            db,
            "-U",
            "cutover",
            "--auth-local=trust",
            "--auth-host=reject",
            "--no-locale",
            "--encoding=UTF8",
            "--no-sync",
        ],
        check=True,
        cwd=root,
        env=clean_env(root),
        stdout=subprocess.DEVNULL,
        timeout=30,
    )
    pg = Process(
        "postgres",
        [
            pg_bin / "postgres",
            "-D",
            db,
            "-k",
            sock,
            "-p",
            "55432",
            "-c",
            "listen_addresses=",
            "-c",
            "max_wal_size=256MB",
            "-c",
            "log_min_error_statement=panic",
            "-c",
            "log_statement=none",
        ],
        root,
        clean_env(root),
    )
    stack.callback(pg.close)
    pg.ready(
        lambda: (db / "postmaster.pid").exists()
        and (db / "postmaster.pid").read_text().rstrip().endswith("ready")
    )


def step(root, exe, tree, upstream, phase):
    migrations = tree / "migrations"
    target = root / f"{phase}.json"
    upstream.phase = phase
    env = {
        **clean_env(root),
        "CUTOVER_STAGE": phase,
        "CUTOVER_ORIGIN": f"http://127.0.0.1:{upstream.server_port}",
        "CUTOVER_MIGRATIONS": str(migrations),
        "GIN_MODE": "release",
    }
    cmd = [
        *isolation(root, exe.parent, migrations),
        exe,
        "-test.run=^TestVersionCutover$",
        "-test.count=1",
        "-test.timeout=70s",
    ]
    proc = subprocess.run(
        cmd,
        env=env,
        cwd=root,
        stdout=subprocess.PIPE,
        stdin=subprocess.DEVNULL,
        stderr=subprocess.STDOUT,
        timeout=85,
    )
    if proc.returncode != 0 or not target.is_file():
        # Limit diagnostics to source locations, never dump HTTP/SQL logs or the test state.
        locations = re.findall(rb"[\w-]+(?:_test)?\.go(?:\.txt)?:\d+", proc.stdout)
        markers = re.findall(rb"CUTOVER_[A-Z_]+(?:\([0-9, ]+\))?", proc.stdout)
        raise ValueError(f"stage {phase} failed at {locations[-6:]} {markers[-3:]}")
    return decode(target.read_bytes())


def simulate(base, pg_bin, candidate, releases, race):
    postgres = run(pg_bin / "postgres", "--version").split()[2]
    go = run("go", "env", "GOVERSION")
    require(re.fullmatch(r"16\.\d+", postgres), "PostgreSQL 16 required")
    with tempfile.TemporaryDirectory(prefix="cut-", dir="/tmp") as tmp, ExitStack() as stack:
        root = Path(tmp).resolve()
        build = root / "build"
        build.mkdir(mode=0o700)
        old = compile_service("legacy", base, build, race)
        new = compile_service("candidate", ROOT, build, race)
        require(
            revision(ROOT, "candidate") == candidate and revision(base, "laiai_base") == BASE,
            "source changed during build",
        )
        spawn_pg(root, pg_bin, stack)
        server = ThreadingHTTPServer(("127.0.0.1", 0), Upstream)
        server.posts, server.events, server.lock = 0, [], Lock()
        thread = Thread(target=server.serve_forever, daemon=True)
        thread.start()
        stack.callback(server.server_close)
        stack.callback(thread.join, 5)
        stack.callback(server.shutdown)
        data = dict(
            schema=VERSION,
            legacy=BASE,
            candidate=candidate,
            releases=releases,
            fixture=digest(FIXTURE),
            runner=digest(Path(__file__)),
            race=race,
            go=go,
            postgres=postgres,
            binaries=dict(legacy=digest(old), candidate=digest(new)),
            steps=[],
            wire=server.events,
        )
        for phase in PHASES:
            exe, tree = (old, base) if phase in OLD else (new, ROOT)
            item = step(root, exe, tree, server, phase)
            data["steps"].append(item)
            print(phase, item["statuses"], item["posted"], item["held"], flush=True)
        return data


def main():
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument("--base", type=Path)
    p.add_argument("--pg-bin", type=Path)
    p.add_argument("--out", type=Path)
    p.add_argument("--verify", type=Path)
    p.add_argument("--commit")
    p.add_argument("--race", action="store_true")
    a = p.parse_args()
    os.umask(0o077)
    releases = len((ROOT / "migrations/versions.txt").read_text().split())
    if a.verify:
        if a.out or a.base or a.pg_bin:
            p.error("use --verify REPORT [--commit REV] independently")
        candidate = a.commit or run("git", "rev-parse", "HEAD")
        data = decode(a.verify.read_bytes())
        require(not a.race or data["race"] is True, "race-enabled build required")
    else:
        if not a.out or not a.base or not a.pg_bin or a.commit or a.out.exists():
            p.error("need --base --pg-bin --out (new path)")
        base = a.base.resolve()
        candidate = revision(ROOT, "candidate")
        require(
            revision(base, "laiai_base") == BASE
            and not run(
                "git", "status", "--porcelain", "--untracked-files=all", "--", HERE, HERE.parent / "replay"
            ),
            "use a clean checkout",
        )
        data = simulate(base, a.pg_bin.resolve(), candidate, releases, a.race)
    summary = audit(data, candidate, digest(FIXTURE), digest(Path(__file__)), releases)
    if not a.verify:
        require(revision(ROOT, "candidate") == candidate, "candidate changed during observation")
        a.out.parent.mkdir(parents=True, exist_ok=True)
        with a.out.open("x") as f:
            json.dump(data, f, sort_keys=True, indent=2)
            f.write("\n")
    print(json.dumps(summary, sort_keys=True))


if __name__ == "__main__":
    main()
