#!/usr/bin/env python3
"""Run against an isolated Node: python3 tests/e2e/exec_content_quota.py /path/to/gptadmin-node."""
from contextlib import ExitStack
import json
from pathlib import Path
import sys
from tempfile import TemporaryDirectory

sys.path.insert(0, str(Path(__file__).resolve().parent / "node"))
from topology_fixture import Hub


def execute(hub, credential, code):
    _, reply = hub.request("/mcp", {
        "jsonrpc": "2.0", "id": 1, "method": "tools/call",
        "params": {"name": "exec", "arguments": {"code": code, "max_output_bytes": 2048}},
    }, token=credential, headers={"Accept": "application/json, text/event-stream"})
    return reply["result"]["structuredContent"]


def completed(answer):
    if answer.get("status") != "completed":
        raise AssertionError(f"exec failed: {answer}")
    return answer["result"]


def save(hub, credential, prefix):
    answer = execute(hub, credential, f"return {json.dumps(prefix)} + 'x'.repeat(2500);")
    result = completed(answer)
    assert result["saved"] and result["complete"] and not result["indexed"], result
    assert result["bytes"] == len(prefix) + 2500, result
    return result["source"]


def read(hub, credential, source, text):
    return execute(hub, credential, f"""
        const value = await mcp.content.read({json.dumps(source)}, 1);
        return value.text === {text};
    """)


def run(binary):
    with TemporaryDirectory(prefix="exec-content-quota-") as directory, ExitStack() as stack:
        hub = Hub(stack, Path(directory), "quota", binary)
        hub.env.update(SHELL_HOST="127.0.0.1", SHELL_PORT="0",
                       GPTADMIN_INSTRUCTION_CONTEXT_REQUIRED="0", ROOTD_AUTO_UPDATE="0")
        hub.start()
        first, second = [
            hub.api("/admin/api/mcp/issue-token", {
                "client_id": f"quota-{i}", "role": "client", "access_mode": "full", "ttl_days": 1,
            })["access_token"] for i in range(2)
        ]
        pinned = completed(execute(hub, first,
            'return await mcp.content.index("pinned", {name: "exec-result"});'))["source"]
        oldest = save(hub, first, "oldest:")
        for i in range(998):
            last = save(hub, first, f"past-{i}:")
        newest = save(hub, second, "newest:")
        assert completed(read(hub, second, newest, '"newest:" + "x".repeat(2500)')) is True
        assert read(hub, first, oldest, '""')["status"] == "failed"
        assert completed(read(hub, first, last, '"past-997:" + "x".repeat(2500)')) is True
        assert completed(read(hub, first, pinned, '"pinned"')) is True
        assert read(hub, second, last, '""')["status"] == "failed"
        print("PASS: exec saved and read back more than 2 KiB at the shared 1,000-source cap; "
              "only the oldest automatic entry was reclaimed, and ownership and indexed content survived")


if __name__ == "__main__":
    run(Path(sys.argv[1]))
