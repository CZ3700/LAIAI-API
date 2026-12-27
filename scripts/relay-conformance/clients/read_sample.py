"""A single read-only MCP tool. No path, command or arbitrary input is accepted."""
import json
import os
import stat
from pathlib import Path
import sys

sample = Path(sys.argv[1])
if not sample.is_absolute() or sample.name != "sample.txt" or sample.parent.name != "project":
    raise SystemExit("sample file required")
descriptor = os.open(sample, os.O_RDONLY | os.O_NOFOLLOW)
if not stat.S_ISREG(os.fstat(descriptor).st_mode) or os.fstat(descriptor).st_nlink != 1:
    raise SystemExit("owned sample file required")

tool = {
    "name": "read_sample",
    "description": "Read the fixed local sample.txt file.",
    "inputSchema": {"type": "object", "properties": {}, "additionalProperties": False},
    "annotations": {"readOnlyHint": True, "openWorldHint": False},
}
for line in sys.stdin:
    request = json.loads(line)
    if "id" not in request:
        continue
    method, params = request["method"], request.get("params", {})
    reply = {"jsonrpc": "2.0", "id": request["id"]}
    if method == "initialize":
        reply["result"] = {
            "protocolVersion": params["protocolVersion"],
            "capabilities": {"tools": {}},
            "serverInfo": {"name": "fixture", "version": "1.0.0"},
        }
    elif method == "tools/list":
        reply["result"] = {"tools": [tool]}
    elif method == "tools/call" and params.get("name") == tool["name"] and params.get("arguments", {}) == {}:
        data = os.pread(descriptor, 128, 0)
        if data != b"fixture-314159\n":
            raise SystemExit("sample changed")
        reply["result"] = {"content": [{"type": "text", "text": data.decode().strip()}]}
    elif method == "ping":
        reply["result"] = {}
    else:
        reply["error"] = {"code": -32601, "message": "no such fixture operation"}
    print(json.dumps(reply), flush=True)
