"""Orchestrate owned loopback services. Store protocol evidence without credentials or raw messages."""
from contextlib import ExitStack, contextmanager
from hashlib import file_digest, sha256
from importlib import metadata
import json
import os
from pathlib import Path
import platform
import re
import signal
import socket
import subprocess
import sys
import time
from urllib.parse import urlsplit
from uuid import uuid4

sys.dont_write_bytecode = True
sys.path.insert(0, str(Path(__file__).resolve().parent))
from evidence import (WS_CONTROL, WS_FLOWS, compare, compare_generations, compatible, parse_replays,
                      separate_generations, verify_compaction_flow)

runtime, work = map(Path, sys.argv[1:3])
gateway, node = sys.argv[3:]
here = Path(__file__).resolve().parent
python = runtime / "venv/bin/python"
modules = runtime / "js/node_modules"
arch = {"arm64": "arm64", "aarch64": "arm64", "x86_64": "x64"}.get(platform.machine())
target_os = platform.system().lower()
prefix = target_os + "-" + str(arch)
codex_tree = modules / "@openai" / ("codex-" + prefix) / "vendor"
claude = modules / "@anthropic-ai" / ("claude-code-" + prefix) / "claude"
fixture = work / "build/fixture.test"
trace = work / "candidate/trace.jsonl"
sample = work / "candidate/project/sample.txt"
openai_cases = ["chat_json", "chat_stream", "chat_parallel", "chat_parallel_stream",
                "responses_json", "responses_stream", "responses_parallel", "responses_parallel_stream",
                "compact", "unauthorized"]
expected = {
    "openai-python": openai_cases, "openai-js": openai_cases,
    "anthropic": ["tool_roundtrip", "count_tokens", "refusal", "unauthorized"],
    "google-genai": ["tool_roundtrip", "blocked", "unauthorized"],
}
openai_replays = ["TestP13ClientProvenProfiles", "TestP13SDKReplay/OpenAI", "TestP13SDKReplay/OpenAIChat",
                  "TestP13FixtureInterleavedTools", "TestP13FixtureCallIdentity"]
replay_requirements = {
    "codex-http": ["TestP13CodexReplay/HTTP", "TestP13PinnedClientShapes", "TestP13ClientProvenProfiles"],
    "codex-ws": ["TestP13CodexReplay/WS", "TestP13PinnedClientShapes", "TestP13ClientProvenProfiles",
                 "TestP13CodexPrewarmLedger"],
    "claude-code": ["TestP13ClaudeCodeReplay", "TestP13FixtureProof"],
    "openai-python": openai_replays,
    "openai-js": openai_replays,
    "anthropic": ["TestP13SDKReplay/Anthropic", "TestP13FixtureProof"],
    "google-genai": ["TestP13SDKReplay/Google", "TestP13FixtureProof", "TestP13PinnedClientShapes"],
}
cases = ["codex-http", "codex-ws", "claude-code", *expected]
rounds = 3
# rc.53's test database exists only while a SQLite connection is open.
# Its default 60s lifetime can drop all rows between client rounds.
newapi_settings = {"SQL_MAX_LIFETIME": "1800"}  # outlives the 20-minute fixture


class Blocked(Exception):
    pass


def require(condition, reason):
    if not condition:
        raise Blocked(reason)


def digest(path):
    with path.open("rb") as src:
        return file_digest(src, "sha256").hexdigest()


def hash_config(value):
    return sha256(json.dumps(value, sort_keys=True).encode()).hexdigest()


def local(url):
    require(re.fullmatch(r"http://127\.0\.0\.1:[0-9]{1,5}", url), "invalid local address")
    port = urlsplit(url).port
    require(1024 <= port <= 65535, "invalid port")
    return port


def sandbox(target=None, *, server=False):
    if target_os == "linux":
        require({name for _, name in socket.if_nameindex()} == {"lo"},
                "a private network namespace is required")
        return []
    require(target_os == "darwin", "no network isolation for this host")
    # The gateway may create ephemeral localhost servers. Each client is
    # restricted to a single test port. Explicitly deny user data, including
    # any CLI configuration in the host account.
    network = ""
    if server:
        network = ('(allow network-outbound (remote ip "localhost:*"))'
                   '(allow network-bind (local ip "localhost:*"))'
                   '(allow network-inbound (local ip "localhost:*"))')
    elif target:
        network = f'(allow network-outbound (remote ip "localhost:{local(target)}"))'
    def subtree(path):
        return f"(subpath {json.dumps(str(path.resolve()))})"
    profile = ("(version 1)(allow default)(deny network*)" + network
               + '(deny file-read-data (subpath "/Users"))'
               + "(allow file-read-data " + subtree(runtime) + subtree(here) + subtree(work) + ")"
               + "(deny file-write*)(allow file-write* " + subtree(work) + '(literal "/dev/null"))')
    return ["/usr/bin/sandbox-exec", "-p", profile]


def isolated_env(home):
    home.mkdir(mode=0o700, parents=True, exist_ok=True)
    tmp = home / "tmp"
    tmp.mkdir(mode=0o700, exist_ok=True)
    return {
        "HOME": str(home), "TMPDIR": str(tmp), "PATH": os.environ["PATH"], "LANG": "en_US.UTF-8",
        "SHELL": "/bin/sh", "NO_PROXY": "127.0.0.1,localhost", "NO_COLOR": "1",
        "XDG_CONFIG_HOME": str(home), "XDG_CACHE_HOME": str(home), "XDG_DATA_HOME": str(home),
        "PYTHONDONTWRITEBYTECODE": "1",
    }


def kill_group(proc):
    try:
        os.killpg(proc.pid, signal.SIGKILL)
    except ProcessLookupError:
        pass
    proc.wait()


def execute(cmd, env, url=None, timeout=30, *, server=False):
    proc = subprocess.Popen([*sandbox(url, server=server), *map(str, cmd)], env=env, cwd=sample.parent,
                            stdin=subprocess.DEVNULL, stdout=subprocess.PIPE, stderr=subprocess.DEVNULL,
                            start_new_session=True)
    try:
        out = proc.communicate(timeout=timeout)[0]
    except subprocess.TimeoutExpired:
        kill_group(proc)
        return 124, ""
    finally:
        if proc.poll() is None:
            kill_group(proc)
    return proc.returncode, out.decode(errors="replace")


@contextmanager
def service(name, upstream=""):
    folder = work / name
    env = isolated_env(folder / "home")
    env["LOCAL_PROTOCOL_HOME"] = str(folder)
    if name == "candidate":
        env["LOCAL_PROTOCOL_GATEWAY"] = urlsplit(gateway).netloc
        binary, test_name = fixture, "TestLocalClientFixture"
    else:
        local(upstream)
        if name == "newapi":
            env.update(newapi_settings)
        env["LOCAL_PROTOCOL_UPSTREAM"] = upstream
        binary, test_name = runtime / (name + ".test"), "TestLocalProtocolBaseline"
    proc = subprocess.Popen([*sandbox(server=True), binary, "-test.run", f"^{test_name}$",
                             "-test.timeout", "20m"], env=env, cwd=folder, stdin=subprocess.DEVNULL,
                            stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL, start_new_session=True)
    ready = folder / "ready"
    started = False
    try:
        until = time.monotonic() + 20
        while time.monotonic() < until and proc.poll() is None:
            if ready.is_file():
                lines = ready.read_text().splitlines()
                if len(lines) == (3 if name == "candidate" else 2):
                    local(lines[0])
                    if name == "candidate":
                        require(lines[0] == gateway, "unexpected gateway address")
                        local(lines[2])
                    started = True
                    yield lines
                    return
            time.sleep(.05)
        raise Blocked(name + " startup failed")
    finally:
        (folder / "stop").touch()
        try:
            proc.wait(timeout=5)
        except subprocess.TimeoutExpired:
            kill_group(proc)
        ready.unlink(missing_ok=True)
        if started and proc.returncode:
            raise Blocked(name + " did not shut down cleanly")


def mini_replays():
    env = isolated_env(work / "replays")
    code, _ = execute([python, "-IB", here / "test_evidence.py"], env)
    require(code == 0, "client evidence gate self-tests failed")
    code, output = execute([fixture, "-test.v", "-test.run", "^TestP13", "-test.timeout", "60s"],
                           env, timeout=75, server=True)
    require(code in (0, 1), "replay process failed")
    try:
        result = parse_replays(output, {name for group in replay_requirements.values() for name in group})
    except ValueError as err:
        raise Blocked(str(err)) from err
    require((code == 0) == all(value == "PASS" for value in result.values()), "unaccounted replay failure")
    print("mini replays", json.dumps(result, sort_keys=True), flush=True)
    return result


def inventory():
    require(sys.version_info[:2] == (3, 12), "Python 3.12 required")
    require(arch is not None, "unsupported architecture")
    binaries = list(codex_tree.glob("*/bin/codex"))
    require(len(binaries) == 1 and claude.is_file(), "Codex CLI or Claude Code missing")
    codex = binaries[0]
    env = isolated_env(work / "versions")
    info = {}
    for name, binary, version in [
        ("codex", codex, "codex-cli 0.180.0"), ("claude-code", claude, "2.1.358 (Claude Code)")]:
        status, result = execute([binary, "--version"], env)
        require(status == 0 and result.strip() == version, name + " version mismatch")
        info[name] = {"version": version, "sha256": digest(binary)}
    for dist in (here / "requirements.txt").read_text().splitlines():
        pkg, version = dist.split("==")
        require(metadata.version(pkg) == version, pkg + " version mismatch")
    for pkg in ["openai", "anthropic", "google-genai"]:
        record = metadata.distribution(pkg).read_text("RECORD")
        require(record, pkg + " missing distribution record")
        info["openai-python" if pkg == "openai" else pkg] = {
            "version": metadata.version(pkg), "interpreter_sha256": digest(python),
            "distribution_sha256": sha256(record.encode()).hexdigest(),
        }
    lock = json.loads((here / "package.json").read_text())["dependencies"]
    for package, version in lock.items():
        manifest = modules / package / "package.json"
        require(manifest.is_file() and json.loads(manifest.read_text())["version"] == version,
                package + " version mismatch")
    info["openai-js"] = {"version": lock["openai"], "node_sha256": digest(Path(node)),
                         "module_sha256": digest(modules / "openai/index.js")}
    info["fixtures"] = {p.name: digest(p) for p in [
        fixture, runtime / "legacy.test", runtime / "newapi.test", here / "package-lock.json",
        here / "requirements.txt", here / "sdk.py", here / "sdk.cjs", here / "read_sample.py",
        here / "run.py", here / "evidence.py", here / "test_evidence.py"]}
    return codex, info


def json_lines(output):
    for line in output.splitlines():
        try:
            row = json.loads(line)
        except ValueError:
            continue
        if isinstance(row, dict):
            yield row


def codex_run(binary, url, key, home, ws):
    config_dir = home / ".codex"
    config_dir.mkdir(mode=0o700)
    env = isolated_env(home)
    env.update(CODEX_HOME=str(config_dir), FIXTURE_TOKEN=key)
    # This CLI version supports the v2 compaction_trigger item. The standalone
    # /responses/compact contract is also exercised by both OpenAI SDKs.
    config = f'''model = "gpt-4o-mini"
model_provider = "local"
model_context_window = 40000
model_auto_compact_token_limit = 25000
sandbox_mode = "read-only"
approval_policy = "never"
cli_auth_credentials_store = "file"
check_for_update_on_startup = false
web_search = "disabled"
[features]
shell_tool = false
view_image = false
image_generation = false
goals = false
plugins = false
[model_providers.local]
name = "Local"
wire_api = "responses"
base_url = "{url}/v1"
env_key = "FIXTURE_TOKEN"
supports_websockets = {str(ws).lower()}
request_max_retries = 0
stream_max_retries = 0
[model_providers.local.capabilities]
remote_compaction = "v2"
[mcp_servers.fixture]
command = {json.dumps(str(python))}
args = {json.dumps(["-I", str(here / "read_sample.py"), str(sample)])}
enabled_tools = ["read_sample"]
required = true
default_tools_approval_mode = "writes"
[projects.{json.dumps(str(sample.parent))}]
trust_level = "trusted"
'''
    (config_dir / "config.toml").write_text(config)
    status, output = execute([binary, "exec", "--skip-git-repo-check", "--no-subagents",
                              "--no-read-memories", "--sandbox", "read-only", "--ephemeral", "--json",
                              "LOCAL_CODEX read only sample.txt once and answer with its content."], env, url)
    events = list(json_lines(output))
    items = [e.get("item", {}) for e in events if e.get("type") == "item.completed"]
    calls = [i for i in items if i.get("type") == "mcp_tool_call"]
    answers = [i.get("text") for i in items if i.get("type") == "agent_message"]
    ok = (status == 0 and len(calls) == 1 and calls[0].get("server") == "fixture"
          and calls[0].get("tool") == "read_sample" and calls[0].get("status") == "completed"
          and (calls[0].get("result") or {}).get("content") == [{"type": "text", "text": "fixture-314159"}]
          and answers == ["fixture-314159"] and events[-1].get("type") == "turn.completed")
    flags = {"supports_websockets": ws, "remote_compaction": "v2", "wire_api": "responses",
             "model": "gpt-4o-mini", "tools": ["fixture.read_sample"], "shell_tool": False,
             "view_image": False, "image_generation": False, "plugins": False}
    return {"passed": ok, "exit": status, "tool_count": len(calls), "flags": flags,
            "config_sha256": hash_config(config), "usage": events[-1].get("usage") if ok else None}


def claude_run(url, key, home):
    env = isolated_env(home)
    env.update(ANTHROPIC_API_KEY=key, ANTHROPIC_BASE_URL=url, CLAUDE_CONFIG_DIR=str(home / ".claude"),
               CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC="1", DISABLE_AUTOUPDATER="1",
               DISABLE_TELEMETRY="1", DISABLE_ERROR_REPORTING="1")
    env["ENABLE_TOOL_SEARCH"] = "false"
    only_tool = "mcp__fixture__read_sample"
    mcp = {"mcpServers": {"fixture": {"command": str(python),
            "args": ["-I", str(here / "read_sample.py"), str(sample)]}}}
    settings = ["--bare", "--print", "--output-format", "json", "--tools", "",
                "--strict-mcp-config", "--mcp-config", json.dumps(mcp), "--permission-mode", "dontAsk",
                "--allowedTools", only_tool, "--model", "claude-sonnet-4-5-20250929"]
    session = str(uuid4())
    runs = [
        ("first", ["--session-id", session], "LOCAL_CLAUDE_MULTI_1 answer one", "fixture-turn-1"),
        ("second", ["--resume", session], "LOCAL_CLAUDE_MULTI_2 answer two", "fixture-turn-2"),
        ("read", ["--no-session-persistence"], "LOCAL_CLAUDE_READ read sample.txt once", "fixture-314159"),
        ("long", ["--no-session-persistence"], "LOCAL_CLAUDE_LONG " + "long input " * 3200, "fixture-long"),
    ]
    results = []
    for name, opts, prompt, answer in runs:
        before = trace.stat().st_size
        status, output = execute([claude, *settings, *opts, prompt], env, url)
        event = next((row for row in json_lines(output) if row.get("type") == "result"), {})
        ok = (not status and event.get("result") == answer and event.get("stop_reason") == "end_turn"
              and not event.get("is_error"))
        results.append({"scenario": name, "passed": ok, "exit": status, "usage": event.get("usage"),
                        "terminal": event.get("stop_reason"), "wire_offset": [before, trace.stat().st_size]})
    return {"passed": all(r["passed"] for r in results), "scenarios": results,
            "flags": {"tools": [only_tool], "builtin_tools": [], "strict_mcp_config": True, "model": "claude-sonnet-4-5-20250929", "bare": True},
            "config_sha256": hash_config([url, settings])}


def sdk_run(name, url, key, home):
    env = isolated_env(home)
    env.update(FIXTURE_TOKEN=key, FIXTURE_URL=url, FIXTURE_TRACE=str(trace), FIXTURE_JS_PACKAGE=str(runtime / "js/package.json"))
    cmd = [node, here / "sdk.cjs"] if name == "openai-js" else [python, "-I", here / "sdk.py", name]
    status, output = execute(cmd, env, url, timeout=45)
    results = [r for r in json_lines(output) if "scenario" in r]
    ok = (status == 0 and [r["scenario"] for r in results] == expected[name]
          and all(r["passed"] for r in results))
    flags = {"model": {"anthropic": "claude-sonnet-4-5-20250929", "google-genai": "gemini-2.5-flash"}.get(
        name, ["gpt-4o", "gpt-4o-mini"]), "retries": 0, "stream": True}
    return {"passed": ok, "exit": status, "scenarios": results, "flags": flags,
            "config_sha256": hash_config([url, flags, digest(here / ("sdk.cjs" if name == "openai-js" else "sdk.py"))])}


def verify_wire(client, target, rows):
    denied = [r for r in rows if r.get("op") == "denied"]
    if target == "direct" and client in expected:
        if len(denied) != (2 if client.startswith("openai") else 1):
            return False
    elif denied:
        return False
    active = [r for r in rows if r.get("op") != "denied"]
    phases = [r.get("phase") for r in active]
    operations = [r.get("op") for r in active]
    if client.startswith("codex") or client == WS_CONTROL:
        return verify_compaction_flow(client, target, active)
    if client == "claude-code":
        return (phases == ["first", "second", "read", "finish", "long"]
                and all(r["declared"] and r["tool"] == "mcp__fixture__read_sample" for r in active[2:4])
                and active[3]["signature"] and active[3]["result"] and active[4]["length"] > 32000)
    if client.startswith("openai"):
        return (operations == ["chat"] * 6 + ["responses"] * 6 + ["compact", "responses"]
                and all(active[i]["strict"] for i in [0, 1, 3, 5, 6, 7, 9, 11])
                and all(active[i]["parallel"] and active[i]["declared"] for i in [2, 4, 8, 10])
                and all(active[i]["results"] == ["c2", "c1"] for i in [3, 5, 9, 11])
                and [r["stream"] for r in active[:6]] == [False, True, False, False, True, False]
                and [r["transport"] for r in active[6:12]] == ["json", "sse", "json", "json", "sse", "json"]
                and active[13]["compact"])
    if client == "anthropic":
        return (operations == ["messages", "messages", "count_tokens", "messages"]
                and active[0]["phase"] == "read" and active[0]["image"]
                and all(r["declared"] and r["image"] for r in active[:3])
                and active[1]["phase"] == "finish" and active[1]["signature"] and active[1]["result"]
                and active[-1]["phase"] == "blocked")
    if client == "google-genai":
        return (operations == ["gemini"] * 3 and active[0]["image"] and active[0]["tool"]
                and all(r["declared"] and r["image"] for r in active[:2])
                and active[1]["signature"] and active[1]["result"] and active[2]["blocked"])
    return False



def client_terminal(row):
    if not row["passed"]:
        return str(row.get("status", row.get("error", "failed")))
    if "terminal" in row:
        return row["terminal"]
    payload = row.get("result", {})
    for key in ("finish", "stop_reason", "blocked", "status"):
        if key in payload:
            return payload[key]
    if "events" in payload:
        return payload["events"]
    if row.get("scenario") == "unauthorized":
        return [payload.get("chat"), payload.get("responses")]
    if "input_tokens" in payload:
        return "counted"
    if payload.get("continued"):
        return "continued"
    return "unknown"


def activities(client, result, start, end):
    # The scripts emit offsets into the fixture's own append-only trace at
    # each SDK call group. This attributes retries to the actual activity,
    # rather than slicing a fixed number of rows and hiding extra attempts.
    actions = result.get("scenarios", [])
    if client.startswith("codex") or client == WS_CONTROL:
        actions = [{"scenario": "read_compact_continue", "passed": result["passed"],
                    "terminal": result.get("terminal", "turn.completed"), "wire_offset": [start, end]}]
    evidence = []
    cursor = start
    with trace.open("rb") as journal:
        for action in actions:
            low, high = action.pop("wire_offset", [-1, -1])
            require(cursor <= low <= high <= end, "bad client evidence offsets")
            journal.seek(cursor)
            gap = [json.loads(line) for line in journal.read(low - cursor).splitlines()]
            require(not any(r["side"] == "upstream" for r in gap), "unattributed upstream call")
            rows = [json.loads(line) for line in journal.read(high - low).splitlines()]
            cursor = high
            wire = [r for r in rows if r["side"] == "upstream" and r["op"] != "denied"]
            terminal = client_terminal(action)
            valid = action["passed"] and terminal not in ("unknown", None)
            evidence.append({"scenario": action["scenario"], "passed": valid, "attempts": len(wire),
                             "operations": [r["op"] for r in wire],
                             "transports": [r.get("transport", "sse" if r.get("stream") else "json") for r in wire],
                             "upstream_terminals": [r.get("terminal", "unknown") for r in wire],
                             "client_terminal": terminal})
    return evidence



def socket_ledger(ingress, count):
    """Wait for the local recorder without changing recorded trace offsets."""
    connections = {event["connection"] for event in ingress if event.get("connection")}
    if not connections or count == 0:
        return []
    ledger = work / "candidate" / "ledger.json"
    deadline = time.monotonic() + 5
    rows = []
    while time.monotonic() < deadline:
        if ledger.is_file():
            rows = [row for row in json.loads(ledger.read_text()) if row["connection"] in connections]
            if len(rows) >= count:
                break
        time.sleep(.05)
    return rows


def scenario(codex, target, url, key, client, iteration):
    home = work / "runs" / target / client / str(iteration)
    home.mkdir(parents=True, mode=0o700)
    start = trace.stat().st_size
    ingress_file = work / target / "ingress.jsonl"
    offset = ingress_file.stat().st_size if ingress_file.exists() else 0
    if client == WS_CONTROL:
        env = isolated_env(home)
        env.update(FIXTURE_TARGET=target, FIXTURE_URL=url, FIXTURE_TOKEN=key)
        status, output = execute([python, "-IB", here / "ws_control.py"], env, url)
        result = next(json_lines(output), {})
        result.update(exit=status, passed=status == 0 and result.get("passed") is True)
    elif client.startswith("codex"):
        result = codex_run(codex, url, key, home, client == "codex-ws")
    elif client == "claude-code":
        result = claude_run(url, key, home)
    else:
        result = sdk_run(client, url, key, home)
    with trace.open("rb") as journal:
        journal.seek(start)
        entries = [json.loads(line) for line in journal]
    wire = [row for row in entries if row["side"] == "upstream"]
    try:
        valid = verify_wire(client, target, wire)
    except (KeyError, TypeError, IndexError):
        valid = False
    result.update(client=client, target=target, round=iteration, wire=wire, verified_wire=valid)
    proof = activities(client, result, start, trace.stat().st_size)
    result["activities"] = proof
    assigned = sum(row["attempts"] for row in proof)
    client_ok = bool(result["passed"] and all(r["passed"] for r in proof)
                     and assigned == sum(r["op"] != "denied" for r in wire))
    if target == "candidate":
        ingress = [r for r in entries if r["side"] == "gateway"]
    elif target == "direct":
        ingress = []
    else:
        with ingress_file.open("rb") as journal:
            journal.seek(offset)
            ingress = [json.loads(line) for line in journal]
    result["gateway"] = ingress
    if (client.startswith("codex") or client == WS_CONTROL) and target != "direct":
        requested_ws = client in WS_FLOWS
        transports = [event["ws"] for event in ingress if event["path"] == "/v1/responses"]
        valid_transport = bool(transports) and all(ws == requested_ws for ws in transports)
        result["verified_client_transport"] = valid_transport
        client_ok = client_ok and valid_transport
    if client in WS_FLOWS and target == "candidate":
        result["ledger"] = socket_ledger(ingress, len(wire))
    result["raw_passed"] = client_ok and valid
    result.update(separate_generations(result))
    result["passed"] = client_ok and result["verified_generation_wire"]
    return result


def summarize(results, field="passed"):
    summary = {}
    for name in ("direct", "newapi", "legacy", "candidate"):
        summary[name] = {c: sum(1 for r in results if r["target"] == name and r["client"] == c and r[field])
                         for c in cases}
    return summary


def main():
    local(gateway)
    sample.parent.mkdir(parents=True, mode=0o700)
    sample.write_text("fixture-314159\n")
    sample.chmod(0o400)
    codex, versions = inventory()
    results = []
    replays = mini_replays()
    report = {
        "replays": replays, "required_replays": replay_requirements,
        "rounds": rounds, "versions": versions, "real_upstream": "未实测",
        "baseline": {"legacy": "be8e3184b598534195252407383a43fe6a77b6ef",
                     "newapi": "0143253591179419b6a1a374ee8e350018dd6c66"},
        "baseline_settings": {"newapi": newapi_settings},
        "results": results,
    }
    with ExitStack() as scope:
        candidate, key, upstream = scope.enter_context(service("candidate"))
        newapi = scope.enter_context(service("newapi", upstream))
        legacy = scope.enter_context(service("legacy", upstream))
        targets = [("direct", [upstream, "synthetic-upstream"]), ("newapi", newapi),
                   ("legacy", legacy), ("candidate", [candidate, key])]
        for iteration in range(1, rounds + 1):
            direct = {}
            for name, (url, token) in targets:
                for client in cases:
                    row = scenario(codex, name, url, token, client, iteration)
                    if name == "direct":
                        direct[client] = row
                    else:
                        row["comparison"] = compare(direct[client], row)
                        row["generation_comparison"] = compare_generations(direct[client], row)
                    results.append(row)
                    state = "PASS" if row["passed"] else "FAIL"
                    print(f"{name} {client} round={iteration} {state}", flush=True)
                    (work / "report.json").write_text(json.dumps(report, indent=2, ensure_ascii=False) + "\n")
        # The CLI can omit its speculative warmup. Exercise a deterministic
        # 3-vs-4-request control with the official SDK, outside all 84 ranked rows.
        baseline = scenario(codex, "direct", upstream, "synthetic-upstream", WS_CONTROL, 1)
        observed = scenario(codex, "candidate", candidate, key, WS_CONTROL, 1)
        raw = compare(baseline, observed)
        generated = compare_generations(baseline, observed)
        control_ok = (baseline["passed"] and observed["passed"] and generated["matches"]
                      and any(d["field"] == "attempts" and d["direct"] == 3 and d["actual"] == 4
                              for d in raw["differences"]))
        report["prewarm_control"] = {"passed": control_ok, "direct": baseline, "candidate": observed,
                                     "comparison": raw, "generation_comparison": generated}
    summary = summarize(results)
    report["passes"] = summary
    report["raw_passes"] = summarize(results, "raw_passed")
    report["locally_compatible"] = compatible(results, replay_requirements, replays, rounds)
    for comparison in ("comparison", "generation_comparison"):
        report[comparison + "_matches"] = {
            target: {client: sum(row[comparison]["matches"] for row in results
                                 if row["client"] == client and row["target"] == target) for client in cases}
            for target in ("candidate", "newapi", "legacy")
        }
    (work / "report.json").write_text(json.dumps(report, indent=2, ensure_ascii=False) + "\n")
    print(json.dumps(summary, sort_keys=True))
    print("locally compatible", json.dumps(report["locally_compatible"]))
    print("OpenAI Python WS prewarm control", "PASS" if control_ok else "FAIL")
    return 0 if len(report["locally_compatible"]) == len(cases) and control_ok else 1


if __name__ == "__main__":
    def stop(*_):
        raise KeyboardInterrupt

    signal.signal(signal.SIGTERM, stop)
    try:
        raise SystemExit(main())
    except (Blocked, FileNotFoundError, metadata.PackageNotFoundError, PermissionError) as err:
        print("BLOCKED:", err, file=sys.stderr)
        raise SystemExit(2)
    finally:
        # Remove private per-client HOME directories (session histories, CLI
        # configuration and socket files) and our own compiled fixture only.
        import shutil
        for transient in [work / "runs", work / "build"]:
            if transient.exists():
                shutil.rmtree(transient)
