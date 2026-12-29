"""Build the three isolated test binaries without editing a baseline tree."""

import argparse
from hashlib import sha256, sha1
import json
import os
from pathlib import Path
import platform
import subprocess

HERE = Path(__file__).resolve().parent
ROOT = HERE.parents[2]
BASE = "be8e3184b598534195252407383a43fe6a77b6ef"
NEW = "0143253591179419b6a1a374ee8e350018dd6c66"
ARMS = ("candidate", "laiai_base", "new_api")
TOOLCHAIN = "go1.26.12"
ENV = {
    k: v
    for k, v in os.environ.items()
    if k
    in (
        "PATH",
        "HOME",
        "SDKROOT",
        "CC",
        "CXX",
        "GOMAXPROCS",
        "DEVELOPER_DIR",
        "TMPDIR",
        "GOMODCACHE",
        "GOCACHE",
        "GOPATH",
    )
}
ENV.update(
    GOTOOLCHAIN="local",
    GOPROXY="off",
    GOSUMDB="off",
    GOENV="off",
    GOWORK="auto",
    GOTELEMETRY="off",
    GIT_OPTIONAL_LOCKS="0",
    GIT_TERMINAL_PROMPT="0",
)


def digest(path):
    h = sha256()
    with path.open("rb") as source:
        for block in iter(lambda: source.read(1 << 20), b""):
            h.update(block)
    return h.hexdigest()


def canonical(value):
    return json.dumps(
        value, sort_keys=True, ensure_ascii=False, separators=(",", ":"), allow_nan=False
    ).encode()


def fingerprint(value):
    return sha256(canonical(value)).hexdigest()


def write_json(path, obj):
    tmp = path.with_suffix(".pending")
    tmp.write_bytes(canonical(obj) + b"\n")
    tmp.replace(path)


def run(*args, cwd=ROOT):
    return subprocess.check_output(args, cwd=cwd, env=ENV, text=True).strip()


def require(ok, message):
    if not ok:
        raise RuntimeError(message)


def verify_archive(path):
    # The three-arm benchmark always uses its original LAIAI reference.
    return verify_source_tree(path, BASE)


def verify_source_tree(path, commit):
    # Archives can omit .git. Verify the full source, migration and module
    # file inventory against the selected immutable commit in this repo.
    listing = run(
        "git", "ls-tree", "-r", "-z", commit, "--", "core", "relay", "migrations", "go.work", "go.work.sum"
    )
    expected = {}
    for entry in listing.rstrip("\0").split("\0"):
        attrs, name = entry.split("\t", 1)
        expected[name] = attrs.split()[-1]
    files = {
        str(p.relative_to(path)): p
        for top in ("core", "relay", "migrations")
        for p in (path / top).rglob("*")
        if p.is_file()
    }
    files.update({n: path / n for n in ("go.work", "go.work.sum")})
    require(set(files) == set(expected), "unexpected or missing legacy files")
    for name, p in files.items():
        data = p.read_bytes()
        require(
            not p.is_symlink() and sha1(b"blob %d\0" % len(data) + data).hexdigest() == expected[name],
            f"legacy source mismatch in {name}",
        )
    return commit


def revision(path, arm):
    if arm == "laiai_base":
        return verify_archive(path)
    rev = run("git", "rev-parse", "HEAD", cwd=path)
    if arm == "new_api":
        require(rev == NEW, "expected New API v1.0.0-rc.53")
    paths = ["core", "migrations", "relay", "go.work", "go.work.sum"] if arm == "candidate" else ["."]
    dirty = run("git", "status", "--porcelain", "--untracked-files=all", "--", *paths, cwd=path)
    require(
        all(
            x == "?? web/dist/index.html" and (path / "web/dist/index.html").stat().st_size == 0
            for x in dirty.splitlines()
        ),
        f"{arm} has unregistered changes",
    )
    return rev


def fixture_digest():
    return fingerprint(
        {
            str(p.relative_to(HERE)): digest(p)
            for p in HERE.rglob("*")
            if p.is_file() and p.suffix in {".txt", ".go"}
        }
    )


def build(base, new_api, out):
    version = run("go", "version")
    require(version.split()[2] == TOOLCHAIN, "use the same offline Go 1.26.12 toolchain for all arms")
    require(not out.exists() or not any(out.iterdir()), "build directory must be empty")
    out.mkdir(parents=True, exist_ok=True, mode=0o700)
    sources = {"candidate": ROOT, "laiai_base": base.resolve(), "new_api": new_api.resolve()}
    revisions = {arm: revision(path, arm) for arm, path in sources.items()}
    require(len(set(revisions.values())) == 3, "revisions must be distinct")
    inputs = {
        "go": version,
        "arch": platform.machine(),
        "revisions": revisions,
        "roots": {k: str(v) for k, v in sources.items()},
        "fixture_sha256": fixture_digest(),
        "gate_sha256": digest(HERE.parent / "benchmark_gate.py"),
        "binaries": {},
        "dependencies": {},
    }
    overlay_dir = out / "overlays"
    overlay_dir.mkdir()

    def overlay(name, files):
        dest = overlay_dir / (name + ".json")
        write_json(dest, {"Replace": {str(k): str(v) for k, v in files.items()}})
        return "-overlay=" + str(dest)

    driver = ROOT / "core/internal/relay/testdata"
    mapping = overlay("driver", {driver / p.name: p for p in (HERE / "driver").glob("*.go")})
    target = "./core/internal/relay/testdata"
    print("Checking driver and semantic controls", flush=True)
    run("go", "test", "-count=1", mapping, target)
    run("go", "build", "-buildvcs=false", mapping, "-o", out / "driver", target)
    write_json(out / "routing-matrix.json", json.loads(run(out / "driver", "-mode=matrix")))
    inputs["binaries"]["driver"] = digest(out / "driver")
    for arm, path in sources.items():
        print("Building", arm, revisions[arm][:12], flush=True)
        new = arm == "new_api"
        package = "router" if new else "server"
        target = "router" if new else "core/internal/server"
        files = ["newapi"] if new else ["laiai", "base" if arm == "laiai_base" else "candidate"]
        observer = overlay_dir / (arm + "-observer.go")
        observer.write_text(
            (HERE / "fixtures/observer_test.go.txt")
            .read_text()
            .replace("package gateway", "package " + package)
        )
        sources_map = {path / target / "r14_observer_test.go": observer}
        for fixture in files:
            sources_map[path / target / ("r14_" + fixture + "_test.go")] = (
                HERE / "fixtures" / (fixture + "_test.go.txt")
            )
        binary = out / (arm + ".test")
        fixture_overlay = overlay(arm, sources_map)
        run(
            "go",
            "test",
            "-tags=sonic",
            "-buildvcs=false",
            "-c",
            fixture_overlay,
            "-o",
            binary,
            "./" + target,
            cwd=path,
        )
        if new:
            run(binary, "-test.run=^TestReplayLogProjection$", "-test.count=1", cwd=path)
        version_info = run("go", "version", "-m", binary)
        require(TOOLCHAIN in version_info and "-race=true" not in version_info, "invalid benchmark build")
        modules = run(
            "go",
            "list",
            "-test",
            "-deps",
            "-tags=sonic",
            fixture_overlay,
            "-f",
            "{{if .Module}}{{.Module.Path}} {{.Module.Version}} {{.Module.Sum}}{{end}}",
            "./" + target,
            cwd=path,
        )
        (out / (arm + ".modules.txt")).write_text(
            version_info + "\n" + "\n".join(sorted(set(modules.splitlines()))) + "\n"
        )
        inputs["binaries"][arm] = digest(binary)
        inputs["dependencies"][arm] = digest(out / (arm + ".modules.txt"))
        require(revision(path, arm) == revisions[arm], "source changed while compiling")
    write_json(out / "build.json", inputs)


def check_build(directory):
    info = json.loads((directory / "build.json").read_bytes())
    require(info["fixture_sha256"] == fixture_digest(), "fixture changed, rebuild in an empty directory")
    require(info["gate_sha256"] == digest(HERE.parent / "benchmark_gate.py"), "gate changed")
    for arm in (*ARMS, "driver"):
        path = directory / (arm if arm == "driver" else arm + ".test")
        require(digest(path) == info["binaries"][arm], "binary digest mismatch")
        if arm != "driver":
            require(
                digest(directory / (arm + ".modules.txt")) == info["dependencies"][arm],
                "module record changed",
            )
            require(revision(Path(info["roots"][arm]), arm) == info["revisions"][arm], "source mismatch")
    return info


if __name__ == "__main__":
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument("--base", type=Path, required=True)
    p.add_argument("--new-api", type=Path, required=True)
    p.add_argument("--out", type=Path, required=True)
    args = p.parse_args()
    build(args.base, args.new_api, args.out.resolve())
