"""A Full update must not leave a build that is healthy but lets nobody in.

Before the switch the manager remembers whether a login and a harmless command
to this machine's own client worked through its own listener, and repeats both
after it. A refusal that is new takes the ordinary rollback; a refusal that was
already there before the update rolls nothing back, and neither does an entry
that nobody answers while the new build answers this machine directly.
"""
import json
import os
import threading
from http.server import BaseHTTPRequestHandler, HTTPServer
from types import SimpleNamespace
from unittest.mock import patch

import pytest

from node_update_fixture import staged_update_package
from scripts import gptadmin_node_manage as node

OLD, NEW = 'a' * 40, 'b' * 40
LOGIN_PATH = '/admin/login'
SHELL_EXEC_PATH = '/mcp-relay/shell_exec'
DRAIN_PATH = '/admin/api/node/drain'
UPDATE_TURN_PATH = '/admin/api/node/update-turn'
CONTEXT = 'instructions-read'


class StandInHub:
    """A Hub over real HTTP: green /healthz and /version, a login and a command.

    `refusing[commit]` names the probes a build refuses with an answer and
    `failing[commit]` the ones it fails with HTTP 500, so the same refusal can be
    new after the switch or already there before it. `silent` answers nothing, as
    an address that is down does.
    """

    def __init__(self):
        hub = self
        self.commit = OLD
        self.refusing = {}
        self.failing = {}
        self.silent = False
        self.draining = False
        self.heals_after = None  # a refusal that answers again after this many tries
        self.refusals = 0
        self.login_attempts = 0
        self.commands = []
        self.command_token = None
        self.errors = []

        class Handler(BaseHTTPRequestHandler):
            def send(self, status, payload=None, headers=()):
                data = b'' if payload is None else json.dumps(payload).encode()
                self.send_response(status)
                self.send_header('Content-Type', 'application/json')
                self.send_header('Content-Length', str(len(data)))
                for name, value in headers:
                    self.send_header(name, value)
                self.end_headers()
                self.wfile.write(data)

            def guarded(self, answer):
                try:
                    answer()
                except Exception as error:  # A broken stand-in fails the test; it is not "unreachable".
                    hub.errors.append(repr(error))
                    raise

            def do_GET(self):
                if self.path == '/healthz':
                    self.guarded(lambda: self.send(200, {'ok': True}))
                elif self.path == '/version':
                    self.guarded(lambda: self.send(200, {'git_commit': hub.commit}))
                else:
                    self.send_error(404)

            def do_POST(self):
                raw = self.rfile.read(int(self.headers.get('Content-Length') or 0))
                if not hub.silent:  # Nobody answers: the connection closes without a status.
                    self.guarded(lambda: self.answer(raw))

            def answer(self, raw):
                if self.path == LOGIN_PATH:
                    hub.login_attempts += 1
                    self.probe('login', lambda: self.send(302, headers=[('Location', '/admin/')]),
                               lambda: self.send(200, {'refused': True}))  # the login page again
                elif self.path == DRAIN_PATH:
                    action = json.loads(raw)['action']
                    if action == 'begin':
                        hub.draining = True
                    elif action == 'cancel':
                        hub.draining = False
                    else:
                        assert action == 'status'
                    self.send(200, {'draining': hub.draining, 'ready_to_stop': hub.draining})
                elif self.path == UPDATE_TURN_PATH:
                    self.send(200, {'ok': True})
                elif self.path == SHELL_EXEC_PATH:
                    body = json.loads(raw or b'{}')
                    hub.commands.append(body)
                    if (hub.command_token is not None
                            and self.headers.get('Authorization') != 'Bearer ' + hub.command_token):
                        self.send(403, {'status': 'failed', 'error': 'ctl_auth_denied'})
                        return

                    def run():
                        if body.get('context') != CONTEXT:  # The Hub wants its instructions read first.
                            self.send(428, {'status': 'failed', 'executed': False, 'context': CONTEXT})
                            return
                        self.send(200, {'status': 'completed', 'stdout': body['cmd'].split()[-1],
                                        'server_id': body['target'], 'returncode': 0})
                    self.probe('command', run, lambda: self.send(403, {'status': 'failed', 'error': 'refused'}))
                else:
                    self.send_error(404)

            def probe(self, name, ok, refused):
                """Answer as this build does: failing, refusing, or doing what was asked."""
                if name in hub.failing.get(hub.commit, ()):
                    self.send(500, {'error': name + ' failed'})
                elif (name in hub.refusing.get(hub.commit, ())
                      and (hub.heals_after is None or hub.refusals < hub.heals_after)):
                    hub.refusals += 1
                    refused()
                else:
                    ok()

            def log_message(self, *_args):
                pass

        self.server = HTTPServer(('127.0.0.1', 0), Handler)
        self.port = self.server.server_address[1]
        self.origin = f'http://127.0.0.1:{self.port}'
        self.thread = threading.Thread(target=self.server.serve_forever, daemon=True)
        self.thread.start()

    def close(self):
        self.server.shutdown()
        self.server.server_close()
        self.thread.join(timeout=5)


@pytest.fixture
def stand_in():
    """Stand-in Hubs over real HTTP; one that broke fails the test."""
    hubs = []

    def start():
        hubs.append(StandInHub())
        return hubs[-1]

    yield start
    for hub in hubs:
        hub.close()
    assert not [error for hub in hubs for error in hub.errors]


@pytest.fixture
def quick():
    """The several tries of the check, in a fraction of a second."""
    with patch.object(node, 'OUTSIDE_CHECK_TIMEOUT_SECS', 0.5), \
            patch.object(node, 'OUTSIDE_CHECK_INTERVAL_SECS', 0.05):
        yield


@pytest.fixture
def installed(tmp_path):
    """One installed Full node that runs OLD."""
    layout = node.Layout(opt_root=tmp_path / 'opt', state_root=tmp_path / 'state', config_root=tmp_path / 'conf',
                         unit_path=tmp_path / 'gptadmin-node@.service')
    layout.versions_root().mkdir(parents=True)
    layout.config('unit').mkdir(parents=True)
    layout.state('unit').mkdir(parents=True)
    old = layout.versions_root() / f'{OLD}-1'
    (old / 'bin').mkdir(parents=True)
    (old / 'bin' / 'gptadmin-node').write_text('previous build')
    (old / 'manifest.json').write_text(json.dumps({'git_commit': OLD, 'build_version': 1279}))
    node.switch_current(layout, old)
    return layout, old


def extract(package, arch, target):
    (target / 'bin').mkdir(parents=True)
    (target / 'bin' / 'gptadmin-node').write_text('candidate build')
    manifest = {'git_commit': NEW, 'build_version': 1280}
    (target / 'manifest.json').write_text(json.dumps(manifest))
    return manifest


def run_update(layout, hub, entry=None, on_switch=lambda: None):
    """Update the installed node to NEW against the stand-in Hub.

    `entry` stands for the common address when it is not the Hub itself.
    """
    node.write_env_file(layout.env_file('unit'), {
        'CTL_TOKEN': 'unit-token', 'ADMIN_PASSWORD': 'unit-password', 'SHELL_NAME': 'unit',
        'GPTADMIN_HUB_HOST': '127.0.0.1', 'GPTADMIN_HUB_PORT': str(hub.port),
        'PUBLIC_ORIGIN': (entry or hub).origin})
    args = SimpleNamespace(name='unit', package='unit.tar.gz', wait_secs=1, require_drain=True,
                           expected_revision=OLD)

    def systemctl(runner, *argv, **kwargs):
        if argv and argv[0] == 'restart':  # The build that starts now answers from now on.
            hub.commit = node.current_target(layout).name.rsplit('-', 1)[0]
            on_switch()

    def service_identity(runner, unit):
        return {'pid': 4242, 'active': True,
                'executable': os.path.realpath(node.current_target(layout) / 'bin' / 'gptadmin-node')}

    with patch.object(node, 'require_root', return_value=None), \
            patch.object(node, 'require_startable_with_leftovers', return_value=None), \
            patch.object(node, 'host_arch', return_value='amd64'), \
            patch.object(node, 'check_disk_floor', return_value=None), \
            patch.object(node, 'verify_elf_binary', return_value=None), \
            patch.object(node, 'service_identity', side_effect=service_identity), \
            patch.object(node, 'systemctl', side_effect=systemctl), \
            staged_update_package(extract):
        node.cmd_update(args, layout, node.Runner())


def assert_rolled_back(layout, old, hub, run):
    """The update fails with the check's reason, and the previous build answers again."""
    with pytest.raises(node.RuntimeFailure, match='outside check failed after the switch.*rolled back to'):
        run()
    assert node.current_target(layout).name == old.name
    assert hub.commit == OLD


def assert_stays_on_new(layout, hub):
    assert node.current_target(layout).name == f'{NEW}-1'
    assert hub.commit == NEW


@pytest.mark.parametrize('broken', ['login', 'command'])
def test_healthy_build_that_refuses_what_worked_before_is_rolled_back(installed, stand_in, quick, broken):
    layout, old = installed
    hub = stand_in()
    hub.refusing = {NEW: {broken}}
    assert_rolled_back(layout, old, hub, lambda: run_update(layout, hub))
    assert hub.refusals >= 3  # several tries before the rollback


def test_new_build_that_fails_with_an_error_is_not_mistaken_for_a_silent_entry(installed, stand_in, quick):
    """HTTP 500 from the build itself is not an outage of the entry."""
    layout, old = installed
    hub = stand_in()
    hub.failing = {NEW: {'login'}}
    assert_rolled_back(layout, old, hub, lambda: run_update(layout, hub))


@pytest.mark.parametrize('broken', ['login', 'command'])
def test_refusal_that_existed_before_the_update_rolls_nothing_back(installed, stand_in, broken):
    layout, old = installed
    hub = stand_in()
    hub.refusing = {OLD: {broken}, NEW: {broken}}
    run_update(layout, hub)
    assert_stays_on_new(layout, hub)
    # Only what worked before is asked again: the login one more time, or not at all.
    assert hub.login_attempts == (1 if broken == 'login' else 2)


def test_refusal_that_heals_within_the_tries_rolls_nothing_back(installed, stand_in, quick):
    layout, old = installed
    hub = stand_in()
    hub.refusing, hub.heals_after = {NEW: {'command'}}, 2
    run_update(layout, hub)
    assert_stays_on_new(layout, hub)
    assert hub.refusals == 2  # asked again until it answered


@pytest.mark.parametrize('silent_from', ['before the update', 'after the switch'])
def test_entry_that_nobody_answers_rolls_nothing_back(installed, stand_in, quick, silent_from):
    """An outage of the entry or of another node is not the new build's fault."""
    layout, old = installed
    hub, entry = stand_in(), stand_in()
    entry.silent = silent_from == 'before the update'
    run_update(layout, hub, entry=entry, on_switch=lambda: setattr(entry, 'silent', True))
    assert_stays_on_new(layout, hub)
    # The independent node command works before and after even if the public entry is silent.
    assert [body.get('context') for body in hub.commands] == [None, CONTEXT, None, CONTEXT]
    assert entry.commands == []
    if silent_from == 'before the update':
        assert hub.login_attempts == 0  # an already unavailable login is not required
    else:
        assert hub.login_attempts == 1  # the public login is checked against the new build directly


@pytest.mark.parametrize('answer, verdict', [
    ((302, True), 'ok'), ((200, True), 'ok'), ((200, False), 'refused'), ((401, False), 'refused'),
    ((503, False), 'unreachable'), ((None, False), 'unreachable')])
def test_outside_verdict(answer, verdict):
    assert node.outside_verdict(answer) == verdict


def test_other_hub_token_does_not_hide_broken_updated_node(installed, stand_in, quick):
    layout, old = installed
    hub, entry = stand_in(), stand_in()
    hub.command_token, entry.command_token = 'unit-token', 'other-token'
    hub.refusing = {NEW: {'command'}}
    assert_rolled_back(layout, old, hub, lambda: run_update(layout, hub, entry=entry))
    assert hub.refusals >= 3
    assert entry.commands == []


def test_separate_common_hub_login_and_updated_node_command(installed, stand_in, capsys):
    layout, old = installed
    hub, entry = stand_in(), stand_in()
    hub.command_token, entry.command_token = 'unit-token', 'other-token'
    run_update(layout, hub, entry=entry)
    assert_stays_on_new(layout, hub)
    assert entry.login_attempts == 2
    assert hub.login_attempts == 0
    assert entry.commands == []
    assert [body.get('context') for body in hub.commands] == [None, CONTEXT, None, CONTEXT]
    result = json.loads(capsys.readouterr().out.splitlines()[-1])
    assert result['outside_check']['command'] == {'before': 'ok', 'after': 'ok'}


def test_preexisting_node_command_refusal_is_reported_not_hidden(installed, stand_in, capsys):
    layout, old = installed
    hub, entry = stand_in(), stand_in()
    hub.command_token, entry.command_token = 'unit-token', 'other-token'
    hub.refusing = {OLD: {'command'}, NEW: {'command'}}
    run_update(layout, hub, entry=entry)
    assert_stays_on_new(layout, hub)
    output = capsys.readouterr()
    result = json.loads(output.out.splitlines()[-1])
    assert result['outside_check']['command'] == {'before': 'refused', 'after': 'skipped'}
    assert 'warning:' in output.err and 'command' in output.err and 'skipped' in output.err
    assert 'unit-token' not in output.err and 'other-token' not in output.err
