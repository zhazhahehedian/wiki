"""Small offline MCP stdio demo with fixed warehouse data."""

import json
import sys


VALUES = {
    "location": {"A": "库位 A-01", "B": "库位 B-02"},
    "stock": {"A": "库存 16", "B": "库存 8"},
}
SCHEMA = {
    "type": "object",
    "properties": {"sku": {"type": "string", "enum": ["A", "B"]}},
    "required": ["sku"],
    "additionalProperties": False,
}


def handle(method, params):
    if method == "initialize":
        return {"result": {
            "protocolVersion": "2025-11-25",
            "capabilities": {"tools": {}},
            "serverInfo": {"name": "warehouse-python", "version": "1.0.0"},
        }}
    if method == "ping":
        return {"result": {}}
    if method == "tools/list":
        tools = [{"name": name, "inputSchema": SCHEMA} for name in VALUES]
        return {"result": {"tools": tools}}
    if method == "tools/call":
        name, args = params.get("name"), params.get("arguments")
        if (isinstance(name, str) and name in VALUES
                and isinstance(args, dict) and len(args) == 1
                and args.get("sku") in ("A", "B")):
            text = VALUES[name][args["sku"]]
            return {"result": {"content": [{"type": "text", "text": text}]}}
        return {"error": {"code": -32602, "message": "Invalid params"}}
    return {"error": {"code": -32601, "message": "Method not found"}}


for line in sys.stdin.buffer:
    try:
        request = json.loads(line)
    except (ValueError, RecursionError):
        continue
    if not isinstance(request, dict) or request.get("jsonrpc") != "2.0" or "id" not in request:
        continue
    params = request.get("params")
    response = handle(request.get("method"), params if isinstance(params, dict) else {})
    print(json.dumps({"jsonrpc": "2.0", "id": request["id"], **response}), flush=True)
