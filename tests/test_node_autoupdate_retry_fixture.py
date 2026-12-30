"""Unit checks for the disposable retry E2E's safe cleanup and receipt handling."""
import importlib
import sys
from pathlib import Path
from types import SimpleNamespace

import pytest

sys.path.insert(0, str(Path(__file__).resolve().parent / 'e2e' / 'node'))
try:
    fixture = importlib.import_module('autoupdate_verified_retry')
finally:
    sys.path.pop(0)


def test_cleanup_removes_only_known_cpu_dropin(tmp_path):
    unit = tmp_path / 'test.service.d'
    unit.mkdir()
    dropin = unit / 'zzzzzz-node-cpu.conf'
    dropin.write_text(fixture.node.CPU_DROPIN)
    fixture.cleanup_cpu_dropin(dropin)
    assert not unit.exists()


def test_cleanup_refuses_foreign_dropin(tmp_path):
    unit = tmp_path / 'test.service.d'
    unit.mkdir()
    dropin = unit / 'zzzzzz-node-cpu.conf'
    dropin.write_text('foreign')
    with pytest.raises(RuntimeError, match='unexpected'):
        fixture.cleanup_cpu_dropin(dropin)
    assert dropin.read_text() == 'foreign'


def test_consumer_waits_on_exact_handle_without_replaying_effect(monkeypatch):
    calls = []
    def fake_rpc(hub, seq, tool, code):
        calls.append((seq, tool, code))
        if len(calls) == 1:
            return {'status': 'running', 'wait': {'args': {'taskId': 'task-1'}}}
        return {'status': 'completed', 'taskId': 'task-1', 'result': {'stdout': 'one'}}
    monkeypatch.setattr(fixture, 'rpc', fake_rpc)
    monkeypatch.setattr(fixture, 'exact_stdout', lambda result: result['stdout'])
    assert fixture.fixture_command(SimpleNamespace(target='fixture'), 1, {'cmd': 'append one'}) == 'one'
    assert len(calls) == 2
    assert 'shell_exec' in calls[0][2] and 'append one' in calls[0][2]
    assert 'idempotency_key' in calls[0][2] and 'verified-retry-fixture-1' in calls[0][2]
    assert 'mcp.tasks.wait' in calls[1][2] and 'task-1' in calls[1][2]
    assert 'append one' not in calls[1][2]


def test_fanotify_package_open_event_requires_exact_pid_and_permission():
    event = fixture.FAN_METADATA.pack(24, 3, 0, 24, fixture.FAN_OPEN_PERM, 17, 42)
    assert fixture.package_open_event(event, 42) == 17
    for malformed in (event + event, event[:-1],
                      fixture.FAN_METADATA.pack(24, 3, 0, 24, 0, 17, 42),
                      fixture.FAN_METADATA.pack(24, 3, 0, 24, fixture.FAN_OPEN_PERM, -1, 42)):
        with pytest.raises(RuntimeError, match="permission event"):
            fixture.package_open_event(malformed, 42)
    with pytest.raises(RuntimeError, match="unverified"):
        fixture.package_open_event(event, 99)


def test_manager_alarm_observation_checks_signal_is_caught_not_blocked():
    import os
    import signal
    with fixture.node.UpdateBudget(10):
        assert fixture.manager_alarm_armed(os.getpid())
        prior = signal.pthread_sigmask(signal.SIG_BLOCK, {signal.SIGALRM})
        try:
            assert not fixture.manager_alarm_armed(os.getpid())
        finally:
            signal.pthread_sigmask(signal.SIG_SETMASK, prior)


def test_candidate_start_latch_only_blocks_candidate(tmp_path):
    import subprocess
    import time
    old = tmp_path/"old"; old.mkdir()
    new = tmp_path/"new"; new.mkdir()
    current = tmp_path/"current"; current.symlink_to(old)
    latch = tmp_path/"latch"; latch.touch()
    marker = tmp_path/"started"
    script = tmp_path/"wait.sh"
    script.write_text(fixture.candidate_start_latch(latch, marker, current, old))
    subprocess.run(["sh", str(script)], check=True, timeout=2)
    assert not marker.exists()
    current.unlink(); current.symlink_to(new)
    process = subprocess.Popen(["sh", str(script)])
    try:
        deadline = time.monotonic()+2
        while not marker.exists() and time.monotonic() < deadline:
            time.sleep(.01)
        assert marker.exists() and process.poll() is None
        current.unlink(); current.symlink_to(old)
        assert process.wait(timeout=2) == 0
    finally:
        if process.poll() is None:
            latch.unlink(missing_ok=True)
            process.wait(timeout=2)


def test_native_primary_fixture_refuses_unprivileged_host(monkeypatch, tmp_path):
    monkeypatch.setattr(fixture.os, "geteuid", lambda: 1000)
    with pytest.raises(RuntimeError, match="disposable"):
        fixture.run_primary_deadlines(tmp_path/"previous", tmp_path/"candidate")


def test_failed_child_retains_bounded_safe_manager_diagnostics(monkeypatch, tmp_path):
    import json
    import subprocess
    state = tmp_path / "state" / "autoupdate"
    state.mkdir(parents=True)
    downloads = tmp_path / "downloads"
    downloads.write_text("download\n")
    (tmp_path / "candidate-blocked").touch()
    monkeypatch.setattr(fixture.node, "Layout", lambda: SimpleNamespace(state_root=state.parent))

    # The fixture sees the actual updater failure contract minus the native child.
    # Its private log may contain credentials, arbitrary URLs or untrusted text:
    # no content from those fields should be printed.
    def child(*args, **kwargs):
        (state / "retry-000000000000-last-private.log").write_text(
            'gptadmin-node-manage: preflight failed: ordered domain pin missing '
            'https://synthetic.invalid/login?token=never-print-token\n')
        (state / "hold.json").write_text(json.dumps({
            "reason": "manager_update_failed_review_required",
            "complete": False, "source": "a" * 40, "secret": "never-print-hold",
        }))
        return subprocess.CompletedProcess(args[0], 1, "", "never-print-stderr")
    monkeypatch.setattr(fixture.subprocess, "run", child)
    with pytest.raises(AssertionError) as error:
        fixture.run_child(tmp_path/"candidate", tmp_path/"scripts",
                          "retry-000000000000", "b"*40, downloads)
    message = str(error.value)
    assert "real updater exited 1" in message
    assert '"manager_error": "ordered_preflight"' in message
    assert '"reason": "manager_update_failed_review_required"' in message
    assert '"source": "' + "a"*40 + '"' in message
    assert '"candidate_start_reached": true' in message
    assert "never-print" not in message and "synthetic.invalid" not in message


def test_private_diagnostic_log_refuses_missing_symlink_oversized_corrupt_and_stale(tmp_path):
    import os
    import time
    log = tmp_path / "manager.log"
    started = 0
    assert fixture.read_diagnostic_file(log, started) == (None, "missing")
    payload = tmp_path / "payload"
    payload.write_text("never-print")
    log.symlink_to(payload)
    assert fixture.read_diagnostic_file(log, started) == (None, "unsafe")
    log.unlink()
    log.write_bytes(b"x" * (fixture.DIAGNOSTIC_LIMIT + 1))
    assert fixture.read_diagnostic_file(log, started) == (None, "oversized")
    log.write_bytes(b"\xff")
    assert fixture.read_diagnostic_file(log, started) == (None, "invalid")
    log.write_text("old")
    os.utime(log, ns=(1, 1))
    assert fixture.read_diagnostic_file(log, time.time_ns()) == (None, "stale")
    assert fixture.fresh_diagnostic(log, fixture.diagnostic_identity(log)) == (None, "stale")
    alias = tmp_path / "alias"
    alias.symlink_to(tmp_path, target_is_directory=True)
    assert fixture.read_diagnostic_file(alias / "payload", 0) == (None, "unsafe")


def test_unknown_manager_message_never_reflects_raw_text():
    result = fixture.manager_failure_summary(
        'gptadmin-node-manage: runtime failure: unknown value SECRET\n'
        '{"command":"update","reason":"SECRET", "restored_commit":"SECRET"}')
    assert result == {"manager_error": "runtime_unclassified"}


def test_untrusted_receipt_fields_never_escape_diagnostics():
    import json
    for invalid in ({"reason": []}, {"reason": {"secret": "do not print"}},
                    {"reason": 3}, None, []):
        assert fixture.known_diagnostic_receipt(invalid) == {}
    receipt = {"command": "update", "reason": "verified_deadline_rollback",
               "restored_commit": "a" * 40, "target_commit": "b" * 40,
               "rollback_verified": True, "package_sha256": "bad",
               "password": "never-print", "complete": "never-print"}
    summary = fixture.manager_failure_summary(json.dumps(receipt))
    assert summary["manager_receipt"] == {
        "reason": "verified_deadline_rollback", "restored_commit": "a" * 40,
        "target_commit": "b" * 40, "rollback_verified": True,
    }
    assert "never-print" not in json.dumps(summary)


def test_zero_exit_without_deadline_marker_keeps_safe_evidence(monkeypatch, tmp_path):
    import json
    import subprocess
    state = tmp_path / "state" / "autoupdate"
    state.mkdir(parents=True)
    downloads = tmp_path / "downloads"
    downloads.write_text("download\n")
    missing_marker = tmp_path / "candidate-blocked"
    monkeypatch.setattr(fixture.node, "Layout", lambda: SimpleNamespace(state_root=state.parent))

    def child(*args, **kwargs):
        (state / "retry-000000000000-last-private.log").write_text(
            'gptadmin-node-manage: preflight failed: ordered domain pin missing '
            'https://synthetic.invalid/?token=never-print-url\n')
        return subprocess.CompletedProcess(args[0], 0, json.dumps({
            "reason": "busy_drain_cancelled_retry_on_next_timer",
            "updated": False, "complete": False, "source": "a" * 40,
            "private": "never-print-stdout"
        }), "never-print-stderr")
    monkeypatch.setattr(fixture.subprocess, "run", child)
    args = (tmp_path/"candidate", tmp_path/"scripts", "retry-000000000000", "b"*40, downloads)
    with pytest.raises(AssertionError, match="deadline did not reach candidate service start") as error:
        fixture.run_child(*args, expected_marker=missing_marker,
                          missing_marker_message="deadline did not reach candidate service start")
    message = str(error.value)
    assert '"manager_error": "ordered_preflight"' in message
    assert '"candidate_start_reached": false' in message
    assert '"updater_receipt": {' in message
    assert '"reason": "busy_drain_cancelled_retry_on_next_timer"' in message
    assert '"source": "' + "a"*40 + '"' in message
    assert '"updated": false' in message
    assert "never-print" not in message and "synthetic.invalid" not in message

    # A present marker changes no success receipt or downstream assertions.
    missing_marker.touch()
    result = fixture.run_child(*args, expected_marker=missing_marker,
                               missing_marker_message="deadline did not reach candidate service start")
    assert result["reason"] == "busy_drain_cancelled_retry_on_next_timer"
    assert result["private"] == "never-print-stdout"


def test_marker_diagnostic_updater_summary_is_bounded_and_allowlisted():
    import json
    assert fixture.updater_result_summary("not-json never-print") == {"status": "invalid"}
    assert fixture.updater_result_summary("x" * (fixture.DIAGNOSTIC_LIMIT + 1)) == {"status": "oversized"}
    assert fixture.updater_result_summary(json.dumps({"reason": [], "source": "never-print",
        "updated": "never-print", "rollback_receipt": {"reason": "never-print"}})) == {}
    assert fixture.updater_result_summary(json.dumps({"reason": "already_current",
        "updated": False, "complete": True, "source": "a"*40, "url": "never-print"})) == {
            "reason": "already_current", "updated": False, "complete": True, "source": "a"*40,
        }
