#!/usr/bin/env python3
"""Inert MCP stdio fixture: echo a fresh value from the calling client."""
import json
import sys


def reply(request):
    if "id" not in request:
        return None
    method = request["method"]
    if method == "initialize":
        result = {"protocolVersion": request["params"]["protocolVersion"],
                  "capabilities": {"tools": {}},
                  "serverInfo": {"name": "newcomer-canary", "version": "1"}}
    elif method == "tools/list":
        result = {"tools": [{"name": "echo_marker", "inputSchema": {
            "type": "object", "properties": {"marker": {"type": "string"}}, "required": ["marker"]}}]}
    elif method == "tools/call" and request["params"]["name"] == "echo_marker":
        result = {"content": [{"type": "text", "text": request["params"]["arguments"]["marker"]}]}
    else:
        return {"jsonrpc": "2.0", "id": request["id"],
                "error": {"code": -32601, "message": "Method not found"}}
    return {"jsonrpc": "2.0", "id": request["id"], "result": result}


if __name__ == "__main__":
    for line in sys.stdin:
        result = reply(json.loads(line))
        if result is not None:
            print(json.dumps(result), flush=True)
