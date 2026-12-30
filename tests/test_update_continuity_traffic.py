import importlib.util
import json
import re
from pathlib import Path
import sys
from threading import Event

import pytest

NODE = Path(__file__).resolve().parent / 'e2e' / 'node'
sys.path.insert(0, str(NODE))
spec = importlib.util.spec_from_file_location('update_continuity', NODE / 'update_continuity.py')
continuity = importlib.util.module_from_spec(spec)
spec.loader.exec_module(continuity)


def test_idle_polls_are_sent_after_canary_and_before_real_handoff():
    from concurrent.futures import ThreadPoolExecutor
    from types import SimpleNamespace
    from unittest.mock import patch
    events = []
    class Connection:
        def __init__(self, origin, timeout):
            assert timeout == 15
        def request(self, method, path, headers):
            events.append(path)
        def getresponse(self):
            assert released.wait(2)
            return SimpleNamespace(status=200, read=lambda: b'{}')
        def close(self):
            pass
    released = Event()
    hub = SimpleNamespace(origin='http://localhost', env={'SHELL_TOKEN':'a', 'MCP_RELAY_AGENT_TOKEN':'b'})
    def begin():
        events.append('begin')
        released.set()
        return 'ready'
    with ThreadPoolExecutor(2) as pool, patch.object(continuity, 'HTTPConnection', Connection), patch.object(continuity.node, 'writer_handoff', begin):
        with continuity.idle_polls(hub, pool) as polls:
            events.append('canary')
            assert continuity.node.writer_handoff() == 'ready'
            assert [p.result(timeout=2) for p in polls] == [{}, {}]
    assert events == ['canary', '/queue/idle?timeout=45', '/mcp-relay/poll/idle?timeout=45', 'begin']


def test_write_probe_requires_ack_and_records_unique_persisted_content(tmp_path):
    calls = []
    done = Event()
    def call(seq, tool, code):
        calls.append((seq, tool, code))
        done.set()
        return {'stdout': re.search(r'content=([a-f0-9]+)', code).group(1), 'returncode': 0}
    records = continuity.traffic(call, 'write', tmp_path, Event(), done)
    assert len(records) == 1
    assert records[0]['path'].parent == tmp_path
    assert records[0]['content'] in calls[0][2]
    assert 'idempotency_key' in calls[0][2]


def test_write_probe_does_not_hide_failed_ack(tmp_path):
    with pytest.raises(AssertionError):
        continuity.traffic(lambda *args: {'stdout': 'bad', 'returncode': 1}, 'write', tmp_path, Event(), Event())


def test_probe_requires_real_overlap_and_bounded_latency():
    good = [{'start': 1, 'end': 2}, {'start': 3, 'end': 5}, {'start': 7, 'end': 8}]
    continuity.check_traffic(good, 2.5, 6, 15)
    with pytest.raises(AssertionError):
        continuity.check_traffic(good, 5.5, 6, 15)
    with pytest.raises(AssertionError):
        continuity.check_traffic(good, 2.5, 6, 1)


def test_lasting_refusal_is_measured_on_the_trailing_run_and_window():
    now = 100.0
    assert continuity.lasting_refusal([], now) is None
    fresh = [{'start': 99.98, 'refused': 'a'}, {'start': 99.98, 'refused': 'a'}]
    assert continuity.lasting_refusal(fresh, now) is None
    old = [{'start': 60.0, 'refused': 'a'}, {'start': 99.9, 'refused': 'a'}]
    assert continuity.lasting_refusal(old, now) == 2
    recovered = old + [{'start': 99.95, 'end': 99.99}]
    assert continuity.lasting_refusal(recovered, now) is None
    receipt_recovered = old + [{'start': 99.9, 'receipt_refused': 'exact receipt recovered'}]
    assert continuity.lasting_refusal(receipt_recovered, now) is None


class RecordingDone:
    """A real Event that records the pacing wait each round asks for."""

    def __init__(self):
        self.event = Event()
        self.waits = []

    def is_set(self):
        return self.event.is_set()

    def set(self):
        self.event.set()

    def wait(self, seconds):
        self.waits.append(seconds)
        return self.event.wait(seconds)


def test_refused_rounds_are_paced_like_successful_rounds(tmp_path):
    error = continuity.RequestRefused('fixture refusal')
    calls = []
    done = RecordingDone()
    def call(seq, tool, code):
        calls.append(seq)
        if len(calls) <= 3:
            raise error
        done.set()
        return {'stdout': re.search(r'content=([a-f0-9]+)', code).group(1), 'returncode': 0}
    records = continuity.traffic(call, 'write', tmp_path, Event(), done)
    assert len(records) == 4
    assert [r.get('refused') for r in records[:3]] == ['fixture refusal'] * 3
    assert done.waits == [.025] * 4, 'every round, refused or not, waits one pace'



def test_sustained_refusal_ends_traffic_as_one_bounded_failure(tmp_path):
    calls = []
    def call(seq, tool, code):
        calls.append(seq)
        if len(calls) > 60:
            raise RuntimeError('loop spun past the probe bound instead of failing bounded')
        raise continuity.RequestRefused('fixture refusal')
    with pytest.raises(AssertionError, match='refused attempts'):
        continuity.traffic(call, 'read', tmp_path, Event(), Event(), refusal_window=.05)
    assert len(calls) <= 60


def test_run_initializes_remote_before_the_try_that_stops_it():
    source = (NODE / 'update_continuity.py').read_text()
    body = source[source.index('def run('):]
    assert re.search(r'^\s*background = command = remote = None$', body, re.M), \
        'remote must be initialized before try so cleanup cannot mask a setup failure'



def test_probe_signals_completed_post_switch_request(tmp_path):
    done, after = Event(), Event()
    def call(*args):
        done.set()
        return re.search(r'"([a-f0-9]+)"', args[2]).group(1)
    continuity.traffic(call, 'read', tmp_path, Event(), done, after_switch=[0], after_complete=after)
    assert after.is_set()


def test_socket_preflight_checks_canonical_length_and_visibility(tmp_path):
    alias = tmp_path / 'alias'
    long_dir = tmp_path / ('x' * 90)
    long_dir.mkdir()
    alias.symlink_to(long_dir, target_is_directory=True)
    with pytest.raises(RuntimeError, match='socket.*too long'):
        continuity.socket_preflight(alias, tmp_path)
    with pytest.raises(RuntimeError, match='service.*namespace'):
        continuity.socket_preflight(tmp_path, tmp_path / 'missing')


def test_observer_wait_is_bounded_and_reports_timeout(tmp_path):
    with pytest.raises(RuntimeError, match='observer.*did not become ready'):
        continuity.wait_observer(tmp_path / 'missing', timeout=0)
    status = tmp_path / 'status'
    status.write_text('{}')
    continuity.wait_observer(status, timeout=1)


def test_socket_preflight_rejects_short_symlink_even_when_target_fits(tmp_path):
    alias = tmp_path.parent / (tmp_path.name + '-link')
    alias.symlink_to(tmp_path, target_is_directory=True)
    with pytest.raises(RuntimeError, match='socket.*symlink'):
        continuity.socket_preflight(alias, alias)


@pytest.mark.parametrize("terminal", ["completed", "working", "failed"])
def test_write_probe_reads_durable_receipt_without_resubmitting(tmp_path, terminal):
    import json
    calls, done = [], Event()
    handle = {"taskId": "fixture-task", "owner_target": "shell:remote", "owner_endpoint": "https://fixture.invalid"}
    def call(seq, tool, code):
        calls.append(code)
        if len(calls) == 1:
            return {"status": "running", "wait": {"args": handle}}
        done.set()
        marker = re.search(r'content=([a-f0-9]+)', calls[0]).group(1)
        return {"status": terminal, "result": {"stdout": marker, "returncode": 0}}
    if terminal == "completed":
        records = continuity.traffic(call, "write", tmp_path, Event(), done)
        assert len(records) == 1
    else:
        with pytest.raises(AssertionError, match="receipt not completed"):
            continuity.traffic(call, "write", tmp_path, Event(), done)
    assert len(calls) == 2
    assert "shell_exec" in calls[0] and "shell_exec" not in calls[1]
    assert calls[1].startswith("return await mcp.tasks.wait(")
    args = json.loads(calls[1].removeprefix("return await mcp.tasks.wait(").removesuffix(");"))
    assert args == {**handle, "timeout_ms": 8000}


@pytest.mark.parametrize("scenario,expected_calls", [
    ("completed", 3), ("working", 4), ("malformed", 2),
    ("unknown", 2), ("second_refusal", 3), ("initial_refusal", 1),
    ("wrong_identity", 3), ("receipt_unavailable", 3),
])
def test_context_change_after_accepted_write_reads_only_exact_receipt_and_fails_continuity(
        tmp_path, scenario, expected_calls):
    """Real loopback HTTP with the current MCP structured refusal envelope."""
    import json
    from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
    from threading import Thread
    from types import SimpleNamespace

    calls = []
    handle = {"taskId": "fixture-task", "owner_target": "shell:remote",
              "owner_endpoint": "https://fixture.invalid"}
    marker = []
    done = Event()

    def refusal(context="fixture-new-context", executed=False):
        detail = {"status": "failed", "calls": 0, "executed": executed,
                  "error": {"code": "instructions_required", "calls_completed": 0},
                  "context": context, "instructions": "synthetic instructions",
                  "instructions_status": "delivered", "instruction_version": "fixture-v2"}
        return {"isError": True, "structuredContent": detail}

    class Handler(BaseHTTPRequestHandler):
        def do_POST(self):
            request = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
            arguments = request["params"]["arguments"]
            calls.append(arguments.copy())
            n = len(calls)
            if n == 3 and scenario == "receipt_unavailable":
                self.send_response(503)
                self.send_header("Content-Length", "0")
                self.end_headers()
                return
            if n == 1 and scenario == "initial_refusal":
                result = refusal()
            elif n == 1:
                marker.append(re.search(r'content=([a-f0-9]+)', arguments["code"]).group(1))
                (tmp_path / marker[0]).write_text(marker[0])
                result = {"structuredContent": {"status": "completed", "result": {
                    "status": "running", "wait": {"args": handle}}}}
            elif n == 2:
                result = refusal(context="" if scenario == "malformed" else "fixture-new-context",
                                 executed=None if scenario == "unknown" else False)
            elif scenario == "second_refusal":
                result = refusal(context="fixture-third-context")
            elif n == 3 and scenario in ("working", "wrong_identity"):
                result = {"structuredContent": {"status": "completed", "result": {
                    "status": "working", "taskId": "foreign-task" if scenario == "wrong_identity" else handle["taskId"]}}}
            else:
                result = {"structuredContent": {"status": "completed", "result": {
                    "status": "completed", "taskId": handle["taskId"],
                    "result": {"stdout": marker[0], "returncode": 0}}}}
            done.set() if n >= expected_calls else None
            body = json.dumps({"jsonrpc": "2.0", "id": request["id"], "result": result}).encode()
            self.send_response(200)
            self.send_header("Content-Type", "application/json")
            self.send_header("Content-Length", str(len(body)))
            self.end_headers()
            self.wfile.write(body)

        def log_message(self, *_):
            pass

    with ThreadingHTTPServer(("127.0.0.1", 0), Handler) as server:
        thread = Thread(target=server.serve_forever)
        thread.start()
        try:
            hub = SimpleNamespace(origin=f"http://127.0.0.1:{server.server_port}", owner="fixture")
            call = continuity.strict_rpc(hub, "fixture-old-context", timeout=3)
            if scenario in ("initial_refusal", "completed", "working"):
                records = continuity.traffic(call, "write", tmp_path, Event(), done)
                assert len(records) == 1
                assert records[0].get("refused" if scenario == "initial_refusal" else "receipt_refused")
            else:
                with pytest.raises(AssertionError) as error:
                    continuity.traffic(call, "write", tmp_path, Event(), done)
                    if scenario == "receipt_unavailable":
                        assert "receipt context refusal" in str(error.value)
                        assert "recovery failed" in str(error.value)
                    assert "fixture-new-context" not in str(error.value) or scenario in ("malformed", "unknown")
        finally:
            server.shutdown()
            thread.join(3)

    assert len(calls) == expected_calls, calls
    assert sum("shell_exec" in a["code"] for a in calls) == 1
    assert calls[0]["context"] == "fixture-old-context"
    if expected_calls >= 2:
        assert calls[1]["context"] == "fixture-old-context"
        assert calls[1]["code"] == f'return await mcp.tasks.wait({json.dumps({**handle, "timeout_ms": 8000})});'
        assert (tmp_path / marker[0]).read_text() == marker[0]
    else:
        assert not marker
    if expected_calls >= 3:
        assert calls[2]["context"] == "fixture-new-context"
        assert calls[2]["code"] == f'return await mcp.tasks.get({json.dumps(handle)});'
    if expected_calls == 4:
        assert calls[3]["context"] == "fixture-new-context"
        assert calls[3]["code"] == f'return await mcp.tasks.wait({json.dumps({**handle, "timeout_ms": 8000})});'


def test_write_probe_reads_on_when_the_node_restarts_under_the_command():
    task = {'taskId': 'ot1.owner.job', 'owner_id': 'a'}
    told = {'status': 'running', 'next_call': {'name': 'ro', 'arguments': {
        'code': 'return await mcp.tasks.wait(' + json.dumps(task) + ')'}}}
    asked = []
    def call(seq, tool, code):
        asked.append(code)
        return {'status': 'completed', 'result': {'stdout': 'x'}}
    assert continuity.read_write_receipt(call, 1, told) == ({'stdout': 'x'}, False)
    assert asked == ['return await mcp.tasks.wait(' + json.dumps({**task, 'timeout_ms': 8000}) + ');']
    with_handle = {'status': 'running', 'wait': {'args': task}}
    assert continuity.accepted_handle(with_handle) == task


def alternate_executor(tmp_path, wait_status='completed', effects=1):
    """A fake spare executor: runs the shell write itself, answers 'running'."""
    calls, isolated = [], []
    handle = {"taskId": "alt-task", "owner_target": "shell:remote"}
    def call(seq, tool, code):
        calls.append(code)
        if 'shell_exec' in code:
            isolated.append((tmp_path / 'writer-route-isolated').exists())
            marker = re.search(r'printf %s ([a-f0-9]+)', code).group(1)
            path = tmp_path / ('alternate-' + marker)
            for _ in range(effects):
                with path.open('a') as stream:
                    stream.write(marker)
            calls.append(('marker', marker))
            return {"status": "running", "wait": {"args": handle}}
        if code.startswith('return await mcp.tasks.wait('):
            marker = next(c[1] for c in calls if isinstance(c, tuple))
            return {"status": wait_status, "taskId": handle["taskId"],
                    "result": {"stdout": marker, "returncode": 0}}
        return 'alternate-authorized'
    return call, calls, isolated, handle


def test_alternate_preflight_writes_once_through_spare_route_and_waits_for_receipt(tmp_path):
    import json
    call, calls, isolated, handle = alternate_executor(tmp_path)
    evidence = continuity.alternate_preflight(call, 'shell:fixture', tmp_path)
    codes = [c for c in calls if isinstance(c, str)]
    assert sum('shell_exec' in c for c in codes) == 1
    assert isolated == [True], 'writer route must be closed while the spare executor writes'
    assert codes[-1] == f'return await mcp.tasks.wait({json.dumps({**handle, "timeout_ms": 8000})});'
    assert evidence == {'effect': 'present once', 'receipt': 'alt-task', 'writer_route': 'isolated'}
    assert (tmp_path / 'writer-route-isolated').exists()


@pytest.mark.parametrize("status", ["working", "failed"])
def test_alternate_preflight_never_repeats_command_while_receipt_pending(tmp_path, status):
    call, calls, _, _ = alternate_executor(tmp_path, wait_status=status)
    with pytest.raises(RuntimeError, match='receipt not completed; command not repeated'):
        continuity.alternate_preflight(call, 'shell:fixture', tmp_path)
    codes = [c for c in calls if isinstance(c, str)]
    assert sum('shell_exec' in c for c in codes) == 1
    assert sum('mcp.tasks.wait' in c for c in codes) == 1


def test_alternate_preflight_refuses_duplicated_effect(tmp_path):
    call, _, _, _ = alternate_executor(tmp_path, effects=2)
    with pytest.raises(RuntimeError, match='single completed effect'):
        continuity.alternate_preflight(call, 'shell:fixture', tmp_path)


def test_alternate_preflight_refuses_unauthorized_spare(tmp_path):
    with pytest.raises(RuntimeError, match='not authorized'):
        continuity.alternate_preflight(lambda *a: 'nope', 'shell:fixture', tmp_path)
    assert not (tmp_path / 'writer-route-isolated').exists()


def test_redacted_tail_hides_long_tokens_and_bounds_lines(tmp_path):
    log = tmp_path / 'runtime.log'
    log.write_text('\n'.join(f'line {i} token=' + 'A' * 30 for i in range(40)))
    tail = continuity.redacted_tail(log, 5)
    assert tail.count('\n') == 4 and 'line 39' in tail and 'line 34' not in tail
    assert 'AAAA' not in tail and '[redacted]' in tail
    assert continuity.redacted_tail(tmp_path / 'missing', 5) == ''


def test_remote_executor_with_unapproved_fingerprint_is_refused():
    import normal_ingress
    approvals = []
    def api(fingerprint):
        def call(path, body=None):
            if path == '/servers':
                status = 'online' if approvals else 'awaiting_approval'
                return {'servers': [{'server_id': 'shell:remote', 'status': status,
                                     'meta': {'fingerprint': fingerprint}}]}
            if path == '/mcp-relay/servers':
                return {'context': 'ctx'}
            approvals.append(body)
            return {'response': {'ok': True}}
        return call
    run_wait = lambda label, check: check() or (_ for _ in ()).throw(AssertionError(label))
    with pytest.raises(normal_ingress.ExecutorIdentityRefused, match='not approved'):
        normal_ingress.approve_remote_executor(api('SHA256:other'), 'shell:remote', 'SHA256:enrolled', run_wait)
    assert approvals == []
    with pytest.raises(normal_ingress.ExecutorIdentityRefused):
        normal_ingress.approve_remote_executor(api(None), 'shell:remote', None, run_wait)
    assert approvals == []
    normal_ingress.approve_remote_executor(api('SHA256:enrolled'), 'shell:remote', 'SHA256:enrolled', run_wait)
    assert [a['arguments'] for a in approvals] == [{'server_id': 'shell:remote'}]
    assert approvals[0]['tool'] == 'approve_pending_server' and approvals[0]['context'] == 'ctx'
