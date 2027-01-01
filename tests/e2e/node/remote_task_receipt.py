#!/usr/bin/env python3
"""Read one Code Mode task from an enrolled Full without a vote."""

import argparse
from contextlib import ExitStack
import json
from pathlib import Path
import tempfile

from topology_fixture import Hub, secret, wait
from gptadmin_node_manage import perform_join
from live_canary_native import exact_stdout, metadata, native_rpc


def exercise(entry_binary, member_binary):
    with tempfile.TemporaryDirectory(prefix="remote-task-receipt-") as directory, ExitStack() as stack:
        root = Path(directory)
        entry = Hub(stack, root, "entry", entry_binary)
        member = Hub(stack, root, "executor", member_binary)
        entry.env.update(GPTADMIN_AUTH_MODE="writer", GPTADMIN_NODE_PUBLIC_URL=entry.origin,
                         GPTADMIN_INSTRUCTION_CONTEXT_REQUIRED="0")
        entry.start()

        # Enrollment is independent of the member's local public URL setting.
        # This is a real routed member, not an ordinary local queue or a voter.
        grant = entry.api("/admin/api/nodes/grant", {"name": member.target, "ttl_minutes": 5})
        joined = perform_join(entry.origin, grant["grant"], member.path / "node-identity.json",
                              member.name, [member.origin], None, None)
        member.env.update(GPTADMIN_AUTH_MODE="reader", GPTADMIN_AUTH_SOURCE_ID=joined["writer_id"],
                          GPTADMIN_NODE_SEED=entry.origin, GPTADMIN_NODE_HEARTBEAT_INTERVAL_S="1",
                          CTL_TOKEN=entry.owner, GPTADMIN_INSTRUCTION_CONTEXT_REQUIRED="0")
        member.owner = entry.owner
        member.start()
        wait("the enrolled executor has a ready route", lambda: any(
            row["name"] == member.target and row["routing_ready"] and not row.get("ordered_node_id")
            for row in entry.api("/admin/api/nodes").get("nodes", [])))

        def run(seq, code):
            result = native_rpc(entry.origin + "/mcp", entry.owner, "tools/call", {
                "name": "exec", "arguments": {"code": code, "timeout_ms": 15000}, "_meta": metadata()}, seq)
            body = result["structuredContent"]
            assert not result.get("isError"), body.get("error")
            return body

        target = json.dumps(member.target)
        assert exact_stdout(run(1, f"return await mcp.call({target}, 'shell_exec', {{cmd:'printf reachable',timeout:5}})")) == "reachable"
        marker = secret()
        args = json.dumps({"cmd": f"echo {marker} >> invocations; printf {marker}", "timeout": 5})
        options = json.dumps({"idempotency_key": marker})
        started = run(2, f"return await mcp.tasks.start({target}, 'shell_exec', {args}, {options})")["result"]
        assert started["owner_endpoint"] == member.origin, started
        assert started["owner_id"], started
        # Both the receipt and its scoped ID are usable, in separate execs.
        hint = {key: started[key] for key in ("taskId", "owner_id", "owner_target", "owner_endpoint")}
        task = run(3, f"return await mcp.tasks.wait({json.dumps(hint)})")["result"]
        assert task["taskId"] == started["taskId"] and task["status"] == "completed", task
        assert exact_stdout(task) == marker, task
        result = run(4, f"return mcp.tasks.result({json.dumps(started['taskId'])})")
        assert exact_stdout(result) == marker, result
        assert (member.path / "invocations").read_text().splitlines() == [marker]
        assert not (entry.path / "invocations").exists()
        print(f"One execution and remote task readback verified (member {member.api('/version')['build_version']})")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("entry", type=Path)
    parser.add_argument("member", type=Path)
    args = parser.parse_args()
    exercise(args.entry, args.member)
