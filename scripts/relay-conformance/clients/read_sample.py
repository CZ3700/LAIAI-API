"""A single read-only MCP tool. No path, command or arbitrary input is accepted."""
import json
from pathlib import Path
import sys

sample = Path(sys.argv[1])
if sample.name != "sample.txt" or sample.is_symlink() or not sample.is_file():
    raise SystemExit("sample file required")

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
    elif method == "tools/call" and params.get("name") == tool["name"] and not params.get("arguments"):
        reply["result"] = {"content": [{"type": "text", "text": sample.read_text().strip()}]}
    elif method == "ping":
        reply["result"] = {}
    else:
        reply["error"] = {"code": -32601, "message": "no such fixture operation"}
    print(json.dumps(reply), flush=True)
