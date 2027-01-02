"""A disconnected executor must not prevent a planned Node restart."""
from contextlib import ExitStack
from pathlib import Path
import json
import sys
import tempfile
import time

from topology_fixture import Hub, execute, secret, wait


DRAIN = "/admin/api/node/drain"
CALL = "/mcp-relay/call"


def enqueue(hub, target, cmd):
    reply = hub.api(CALL, dict(target=target, tool="shell_exec", background=True,
                               idempotency_key=secret(), arguments=dict(cmd=cmd, timeout=60)))
    return reply["job_id"]


def queued(hub, job):
    rows = hub.api("/admin/api/jobs?view=compact&task_id=" + job)["tasks"]
    assert len(rows) == 1, f"expected one row for original TaskID, got {len(rows)}"
    row = rows[0]
    assert row["status"] == "queued" and "started_at" not in row, row["status"]
    return row["task_id"], row["created_at"], row["queue_context"]["queue_expires_at"]


def main(old, candidate, shell):
    with tempfile.TemporaryDirectory(prefix="drain-queue-") as directory, ExitStack() as stack:
        root = Path(directory)
        hub = Hub(stack, root, "fixture-writer", old)
        hub.start()
        original_revision = hub.api("/version")["git_commit"]
        worker = hub.worker(root, "fixture-executor", shell)
        worker.stop()
        effect = worker.path / "effect"
        job = enqueue(hub, worker.target, "printf 'once\\n' >> effect")
        before = queued(hub, job)
        assert not effect.exists()

        started = time.monotonic()
        result = hub.api(DRAIN, dict(action="begin", reason="fixture update"))
        while not result["ready_to_stop"] and time.monotonic() - started < 3:
            time.sleep(.1)
            result = hub.api(DRAIN)
        assert result["ready_to_stop"], ("offline queued command prevented update", result["counters"])
        hub.stop()
        hub.binary = candidate
        hub.start()
        assert hub.api("/version")["git_commit"] != original_revision, "candidate revision was not activated"

        assert time.monotonic() - started <= 15, "update left submission admission closed >15s"
        assert not hub.api(DRAIN)["draining"]
        assert queued(hub, job) == before, "queue identity or expiry changed on restart"
        assert not effect.exists()
        worker.start()
        wait("original receipt completes",
             lambda: hub.api("/mcp-relay/job/" + job)["status"] == "completed")
        execute(hub, hub, worker)  # A later call also passes through the same executor queue.
        assert effect.read_text() == "once\n", "queued command must execute exactly once"
        print("PASS offline queue: drain ready, successor accepting within 15s, same TaskID and expiry, one effect",
              flush=True)

        # A real, started command that survives in the standalone executor
        # must still defer the restart, and loss of the manager cannot leave
        # admission closed. Keep it running until after we prove reopening.
        started_file = worker.path / "started"
        release = worker.path / "release"
        canary = "fixture-command-private-canary"
        blocker = enqueue(hub, worker.target,
                          f"printf {canary} > started; while [ ! -e release ]; do sleep .1; done")
        try:
            wait("executor started the blocking command", started_file.exists)
            draining = hub.api(DRAIN, dict(action="begin", reason="fixture busy update"))
            assert draining["draining"] and not draining["ready_to_stop"]
            assert draining["counters"]["unfinished_executions"] == 1
            assert draining["blocking_machines"] == {worker.target: 1}
            assert canary not in json.dumps(draining)
            probe = dict(target=worker.target, tool="shell_exec", background=True,
                         idempotency_key=secret(), arguments=dict(cmd="true", timeout=5))
            started = time.monotonic()
            status, rejection = hub.request(CALL, probe)
            assert status == 503 and rejection["executed"] is False
            time.sleep(max(0, 15 - (time.monotonic() - started)))
            status, admission = hub.request(CALL, probe)
            assert status == 200 and admission.get("job_id"), "still refusing work at the 15s deadline"
            deferred = hub.api(DRAIN)
            assert deferred["timed_out"] and not deferred["ready_to_stop"] and not deferred["draining"]
            assert deferred["blocking_machines"] == {worker.target: 1}
            assert canary not in json.dumps(deferred)
        finally:
            release.touch()
        wait("blocking command finishes on original service",
             lambda: hub.api("/mcp-relay/job/" + blocker)["status"] == "completed")
        print("PASS busy drain: 503 during wait, admission reopened at 15s, counter and machine only", flush=True)


if __name__ == "__main__":
    main(*(Path(arg).resolve() for arg in sys.argv[1:]))
