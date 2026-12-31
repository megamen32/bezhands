"""The Full updater proves the new build still serves the owner through the common address.

A build whose /healthz is green but which refuses the administrator login or does
not pass a harmless command to this machine's own shell is rolled back by the
ordinary rollback — only when the same login and command worked right before
the update. A silent entry is never a reason to roll back.
"""
import json
import threading
import unittest
import urllib.parse
from contextlib import ExitStack
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from types import SimpleNamespace
from unittest.mock import patch

import pytest
from node_update_fixture import staged_update_package
from scripts import gptadmin_node_manage as manager

OLD = '1' * 40
NEW = '2' * 40
ENV = {'PUBLIC_ORIGIN': 'https://app.example.test', 'ADMIN_PASSWORD': 'unit-password',
       'SHELL_NAME': 'unit-shell', 'CTL_TOKEN': 'unit-only'}
SESSION = 'gptadmin_admin_session=unit-session'
LOGIN = {'Set-Cookie': SESSION + '; Path=/; HttpOnly'}
COMPUTERS_PATH = '/api/v1/cloud-os/shell/computers'
EXEC_PATH = '/api/v1/cloud-os/shell/exec'
COMMAND = {'target': 'shell:unit-shell', 'cmd': 'true', 'timeout': 3}


def answers(*, entry_down=False, health=200, login=302, session=True, shell='unit-shell',
            exec_status=200, completed=True, refuse_first_try=False):
    """How one build answers the common address."""
    tries = []

    def answer(origin, method, path, **options):
        assert origin == ENV['PUBLIC_ORIGIN']
        if entry_down:
            return None, {}, None  # nobody answers
        refusing = refuse_first_try and len(tries) == 1  # every answer of the first try
        if path == '/healthz':
            tries.append(path)
            return health, {}, {'ok': health == 200}
        if path == '/admin/login':
            assert options['form'] == {'password': 'unit-password', 'next': '/admin/'}
            return login, LOGIN if session and not refusing else {}, None
        if path == COMPUTERS_PATH:
            assert options['cookie'] == SESSION
            listed = [{'id': 'shell:unit-shell', 'name': shell}] if shell else []
            return 200, {}, {'computers': listed}
        if path == EXEC_PATH:
            assert options['body'] == COMMAND and options['cookie'] == SESSION
            payload = {'status': 'completed' if completed else 'failed', 'error': None}
            if not completed:
                payload['error'] = 'executor offline'
            return exec_status, {}, payload
        raise AssertionError(path)
    return answer


def common_address(old, new):
    """Answers like the running build; the new one answers once systemd has switched to it."""
    state = SimpleNamespace(build='old', seen=[])

    def request(origin, method, path, **options):
        state.seen.append((state.build, method, path))
        return (old if state.build == 'old' else new)(origin, method, path, **options)

    def switch(runner, *args, **options):
        if args and args[0] in ('restart', 'start'):
            state.build = 'new'

    state.request, state.switch = request, switch
    return state


def new_build_paths(hub, path):
    return [asked for build, _, asked in hub.seen if build == 'new' and asked == path]


def legacy_update(stack, root, hub):
    """One drained update of instance `one` whose new build is green on /healthz."""
    layout = manager.Layout(opt_root=root / 'opt', config_root=root / 'config')
    old = layout.versions_root() / 'old-1'
    old.mkdir(parents=True)
    (old / 'manifest.json').write_text(json.dumps({'git_commit': OLD}))
    manager.switch_current(layout, old)
    manager.write_env_file(layout.env_file('one'), ENV)

    def extract(package, arch, target):
        target.mkdir()
        manifest = {'git_commit': NEW, 'build_version': 1281}
        (target / 'manifest.json').write_text(json.dumps(manifest))
        return manifest
    for name, value in [('require_root', None), ('resolve_instance_name', 'one'),
                        ('read_admin_token', 'unit-only'), ('origin_from_env', 'http://unit.invalid'),
                        ('update_turn', None), ('host_arch', 'amd64'), ('check_disk_floor', None),
                        ('verify_elf_binary', None), ('drain_begin', True),
                        ('drain_wait_ready', {'ready_to_stop': True}), ('wait_healthy', None)]:
        stack.enter_context(patch.object(manager, name, return_value=value))
    stack.enter_context(staged_update_package(extract))
    stack.enter_context(patch.object(manager, 'systemctl', side_effect=hub.switch))
    stack.enter_context(patch.object(manager, 'outside_request', side_effect=hub.request))
    stack.enter_context(patch.object(manager, 'OUTSIDE_RETRY_SECS', 0))
    stack.enter_context(patch.object(manager, 'drain_cancel', return_value=True))
    printed = stack.enter_context(patch('builtins.print'))
    args = SimpleNamespace(name='one', package='unit.tar.gz', wait_secs=20, require_drain=True,
                           node_public_url=None)
    budget = SimpleNamespace(cleanup=unittest.mock.Mock())
    run = lambda: manager.update_with_budget(args, layout, manager.Runner(), budget)
    return SimpleNamespace(layout=layout, old=old, printed=printed, run=run)


def receipts(printed):
    return [json.loads(call.args[0]) for call in printed.call_args_list
            if call.args and isinstance(call.args[0], str) and call.args[0].startswith('{')]


def test_green_health_but_refusing_new_build_rolls_back_by_itself(tmp_path):
    hub = common_address(answers(), answers(session=False))
    with ExitStack() as stack:
        update = legacy_update(stack, tmp_path, hub)
        with pytest.raises(manager.RuntimeFailure, match='refuses.*rolled back to'):
            update.run()
        assert manager.current_target(update.layout) == update.old
    assert new_build_paths(hub, '/admin/login') == ['/admin/login'] * manager.OUTSIDE_TRIES
    # The refusal is new: the running build let the same login and command through.
    assert ('old', 'POST', EXEC_PATH) in hub.seen and ('new', 'POST', EXEC_PATH) not in hub.seen


def test_refusal_that_recovers_within_the_tries_is_not_a_rollback(tmp_path):
    hub = common_address(answers(), answers(refuse_first_try=True))
    with ExitStack() as stack:
        update = legacy_update(stack, tmp_path, hub)
        update.run()
        assert manager.current_target(update.layout) != update.old
    assert receipts(update.printed)[-1]['outside'] == 'ok'
    assert len(new_build_paths(hub, '/admin/login')) == 2


@pytest.mark.parametrize('old_answer', [
    answers(session=False),  # The login already refused before the update.
    answers(shell=''),  # This machine's own shell was already missing.
    answers(entry_down=True),  # The entry was already down.
])
def test_refusal_or_silence_that_was_there_before_never_rolls_back(tmp_path, old_answer):
    hub = common_address(old_answer, answers(session=False))
    with ExitStack() as stack:
        update = legacy_update(stack, tmp_path, hub)
        update.run()
        assert manager.current_target(update.layout) != update.old
    assert receipts(update.printed)[-1]['outside'] == 'skipped'
    assert not new_build_paths(hub, '/admin/login')


@pytest.mark.parametrize('new_answer, outside', [
    (answers(entry_down=True), 'unreachable'),  # The entry went down: nobody can tell.
    (answers(health=502), 'unreachable'),
    (answers(exec_status=503), 'unreachable'),
])
def test_silent_entry_after_the_update_never_rolls_back(tmp_path, new_answer, outside):
    hub = common_address(answers(), new_answer)
    with ExitStack() as stack:
        update = legacy_update(stack, tmp_path, hub)
        update.run()
        assert manager.current_target(update.layout) != update.old
    assert receipts(update.printed)[-1]['outside'] == outside
    assert len(new_build_paths(hub, '/healthz')) == 1


@pytest.mark.parametrize('name', ['one', 'primary'])
def test_socket_release_rolls_back_when_the_new_build_refuses_the_owner(tmp_path, name):
    layout = manager.Layout(opt_root=tmp_path / 'opt', state_root=tmp_path / 'state',
                            config_root=tmp_path / 'conf')
    old = layout.versions_root() / 'old'
    old.mkdir(parents=True)
    new = layout.versions_root() / 'new'
    new.mkdir()
    (old / 'manifest.json').write_text(json.dumps({'git_commit': OLD}))
    (new / 'manifest.json').write_text(json.dumps({'git_commit': NEW}))
    manager.switch_current(layout, old)
    hub = common_address(answers(), answers(session=False))
    with ExitStack() as stack:
        for key, value in [('socket_unit_ready_for', True), ('socket_activation_enabled', True),
                           ('reconcile_stale_artifacts', None), ('reconcile_release', {}),
                           ('release_slot', new), ('canary_candidate', {}), ('writer_handoff', {}),
                           ('sync_cpu_budget', None),
                           ('verify_inherited_socket_for', {'pid': 42, 'handoff': {'state': 'idle'}}),
                           ('verify_inherited_socket', {'pid': 42, 'handoff': {'state': 'idle'}}),
                           ('wait_ordered_observer', None)]:
            stack.enter_context(patch.object(manager, key, return_value=value))
        stack.enter_context(patch.object(manager, 'wait_healthy', return_value={'git_commit': NEW}))
        stack.enter_context(patch.object(manager, 'systemctl', side_effect=hub.switch))
        stack.enter_context(patch.object(manager, 'outside_request', side_effect=hub.request))
        stack.enter_context(patch.object(manager, 'OUTSIDE_RETRY_SECS', 0))
        with pytest.raises(manager.RuntimeFailure, match='rolled back.*refuses'):
            manager.update_socket_controller(layout, manager.Runner(), name=name, staging=new,
                                             manifest={'git_commit': NEW}, env=ENV, token='fixture',
                                             budget=SimpleNamespace(cleanup=lambda: None), outside_before='ok')
        assert manager.current_target(layout) == old
    assert len(new_build_paths(hub, '/admin/login')) == manager.OUTSIDE_TRIES


def test_socket_release_without_a_before_answer_asks_nothing(tmp_path):
    layout = manager.Layout(opt_root=tmp_path / 'opt', state_root=tmp_path / 'state',
                            config_root=tmp_path / 'conf')
    old = layout.versions_root() / 'old'
    old.mkdir(parents=True)
    new = layout.versions_root() / 'new'
    new.mkdir()
    (old / 'manifest.json').write_text(json.dumps({'git_commit': OLD}))
    (new / 'manifest.json').write_text(json.dumps({'git_commit': NEW}))
    manager.switch_current(layout, old)
    with ExitStack() as stack:
        for key, value in [('socket_unit_ready_for', True), ('reconcile_stale_artifacts', None),
                           ('reconcile_release', {}), ('release_slot', new), ('canary_candidate', {}),
                           ('writer_handoff', {}), ('sync_cpu_budget', None), ('systemctl', None),
                           ('verify_inherited_socket_for', {'pid': 42, 'handoff': {'state': 'idle'}}),
                           ('wait_ordered_observer', None)]:
            stack.enter_context(patch.object(manager, key, return_value=value))
        stack.enter_context(patch.object(manager, 'wait_healthy', return_value={'git_commit': NEW}))
        request = stack.enter_context(patch.object(manager, 'outside_request'))
        result = manager.update_socket_controller(layout, manager.Runner(), name='one', staging=new,
                                                  manifest={'git_commit': NEW}, env=ENV, token='fixture')
        assert result['ok'] is True and result['outside'] == 'skipped'
        assert manager.current_target(layout) == new
    request.assert_not_called()


def test_update_takes_the_before_answer_once_and_hands_it_to_the_socket_release(tmp_path):
    layout = manager.Layout(opt_root=tmp_path / 'opt', config_root=tmp_path / 'config')
    old = layout.versions_root() / 'old-1'
    old.mkdir(parents=True)
    (old / 'manifest.json').write_text(json.dumps({'git_commit': OLD, 'build_version': 1280}))
    manager.switch_current(layout, old)
    manager.write_env_file(layout.env_file('one'), ENV)
    socket_unit = tmp_path / 'unit.socket'
    socket_unit.touch()

    def extract(package, arch, target):
        target.mkdir()
        manifest = {'git_commit': NEW, 'build_version': 1281}
        (target / 'manifest.json').write_text(json.dumps(manifest))
        return manifest
    hub = common_address(answers(), answers())
    with ExitStack() as stack:
        for name, value in [('require_root', None), ('resolve_instance_name', 'one'),
                            ('read_admin_token', 'unit-only'), ('origin_from_env', 'http://unit.invalid'),
                            ('update_turn', None), ('host_arch', 'amd64'), ('check_disk_floor', None),
                            ('verify_elf_binary', None)]:
            stack.enter_context(patch.object(manager, name, return_value=value))
        stack.enter_context(patch.object(manager, 'socket_unit_path', return_value=socket_unit))
        stack.enter_context(staged_update_package(extract))
        stack.enter_context(patch.object(manager, 'outside_request', side_effect=hub.request))
        controller = stack.enter_context(patch.object(manager, 'update_socket_controller',
                                                      return_value={'ok': True}))
        printed = stack.enter_context(patch('builtins.print'))
        args = SimpleNamespace(name='one', package='unit.tar.gz', wait_secs=20, require_drain=True)
        manager.update_with_budget(args, layout, manager.Runner(), SimpleNamespace(cleanup=lambda: None))
        assert controller.call_count == 1
        assert controller.call_args.kwargs['outside_before'] == 'ok'
        assert receipts(printed) == [{'ok': True}]
    assert hub.seen.count(('old', 'POST', '/admin/login')) == 1


@pytest.mark.parametrize('answer, verdict', [
    (answers(), 'ok'),
    (answers(session=False), 'refused'),  # The login page again, no session.
    (answers(login=401), 'refused'),
    (answers(health=401), 'refused'),
    (answers(shell=''), 'refused'),  # This machine's own shell is not listed.
    (answers(completed=False), 'refused'),  # The command was not executed.
    (answers(exec_status=403), 'refused'),
    (answers(exec_status=429), 'refused'),
    (answers(health=502), 'unreachable'),  # The entry or the Hub behind it is in trouble.
    (answers(login=500), 'unreachable'),
    (answers(exec_status=503), 'unreachable'),
    (answers(entry_down=True), 'unreachable'),
])
def test_one_verdict_per_answer(answer, verdict):
    with patch.object(manager, 'outside_request', side_effect=answer):
        assert manager.outside_check(ENV) == verdict


@pytest.mark.parametrize('env', [
    {}, {**ENV, 'PUBLIC_ORIGIN': ''}, {**ENV, 'ADMIN_PASSWORD': ''}, {**ENV, 'SHELL_NAME': ' '},
    {**ENV, 'PUBLIC_ORIGIN': 'https://app.example.test/path'},
    {**ENV, 'PUBLIC_ORIGIN': 'https://user:secret@app.example.test'},
    {**ENV, 'PUBLIC_ORIGIN': 'app.example.test'},
])
def test_an_install_without_the_three_settings_asks_nothing(env):
    with patch.object(manager, 'outside_request') as request:
        assert manager.outside_check(env) == 'skipped'
    request.assert_not_called()


class Entry(BaseHTTPRequestHandler):
    """A loopback stand-in for the common address, served by a plain HTTP server."""
    expected = 'unit-password'

    def log_message(self, *args):
        pass

    def answer(self, status, payload=None, cookie=None):
        body = json.dumps(payload or {}).encode()
        self.send_response(status)
        self.send_header('Content-Type', 'application/json')
        self.send_header('Content-Length', str(len(body)))
        if cookie:
            self.send_header('Set-Cookie', cookie)
        self.end_headers()
        self.wfile.write(body)

    def signed_in(self):
        return self.headers.get('Cookie') == 'gptadmin_admin_session=real-session'

    def do_GET(self):
        if self.path == '/healthz':
            return self.answer(200, {'ok': True})
        if self.path == COMPUTERS_PATH:
            if not self.signed_in():
                return self.answer(401, {'error': 'unauthorized'})
            return self.answer(200, {'computers': [{'id': 'shell:unit-shell', 'name': 'unit-shell',
                                                     'status': 'online'}]})
        self.answer(404)

    def do_POST(self):
        raw = self.rfile.read(int(self.headers.get('Content-Length', '0')))
        if self.path == '/admin/login':
            form = urllib.parse.parse_qs(raw.decode())
            if form.get('password') == [self.expected]:
                return self.answer(302, cookie='gptadmin_admin_session=real-session; Path=/; HttpOnly')
            return self.answer(200, {'detail': 'неверный пароль'})
        if self.path == EXEC_PATH:
            if not self.signed_in():
                return self.answer(401, {'error': 'unauthorized'})
            self.server.commands.append(json.loads(raw))
            return self.answer(200, {'status': 'completed', 'server_id': 'shell:unit-shell'})
        self.answer(404)


def test_real_login_and_command_through_a_loopback_entry():
    server = ThreadingHTTPServer(('127.0.0.1', 0), Entry)
    server.commands = []
    threading.Thread(target=server.serve_forever, daemon=True).start()
    env = {**ENV, 'PUBLIC_ORIGIN': f'http://127.0.0.1:{server.server_port}'}
    try:
        assert manager.outside_check(env) == 'ok'
        assert server.commands == [COMMAND]
        Entry.expected = 'changed'
        assert manager.outside_check(env) == 'refused'
        assert server.commands == [COMMAND]
    finally:
        server.shutdown()
        server.server_close()
    # Nobody answers at all: that says nothing about the new build.
    assert manager.outside_check({**env, 'PUBLIC_ORIGIN': 'http://127.0.0.1:1'}) == 'unreachable'
