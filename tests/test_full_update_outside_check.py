"""A Full update must not leave a build that is healthy but lets nobody in.

Before the switch the manager remembers whether a login and a harmless command
to this machine's own client worked through the common address, and repeats both
after it. A refusal that is new takes the ordinary rollback; a refusal that was
already there before the update rolls nothing back.
"""
import json
import os
import threading
from contextlib import ExitStack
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


class StandInHub:
    """A Hub over real HTTP: green /healthz and /version, a login and a command.

    `refusing` names what each build refuses, so the same refusal can be new
    after the switch or already there before it.
    """

    def __init__(self):
        hub = self
        self.commit = OLD
        self.refusing = {}
        self.login_attempts = 0

        class Handler(BaseHTTPRequestHandler):
            def send_json(self, status, payload):
                data = json.dumps(payload).encode()
                self.send_response(status)
                self.send_header('Content-Type', 'application/json')
                self.send_header('Content-Length', str(len(data)))
                self.end_headers()
                self.wfile.write(data)

            def do_GET(self):
                if self.path == '/healthz':
                    self.send_json(200, {'ok': True})
                elif self.path == '/version':
                    self.send_json(200, {'git_commit': hub.commit})
                else:
                    self.send_error(404)

            def do_POST(self):
                raw = self.rfile.read(int(self.headers.get('Content-Length') or 0))
                if self.path == LOGIN_PATH:
                    hub.login_attempts += 1
                    if 'login' in hub.refusing.get(hub.commit, ()):
                        self.send_json(200, {'refused': True})  # The Hub renders its login page again.
                        return
                    self.send_response(302)
                    self.send_header('Location', '/admin/')
                    self.send_header('Content-Length', '0')
                    self.end_headers()
                    return
                body = json.loads(raw or b'{}')
                if self.path == DRAIN_PATH:
                    self.send_json(200, {'draining': body.get('action') == 'begin', 'ready_to_stop': True})
                elif self.path == UPDATE_TURN_PATH:
                    self.send_json(200, {'ok': True})
                elif self.path == SHELL_EXEC_PATH:
                    if 'command' in hub.refusing.get(hub.commit, ()):
                        self.send_json(403, {'status': 'failed', 'error': 'refused'})
                        return
                    self.send_json(200, {'status': 'completed', 'stdout': body['cmd'].split()[-1],
                                         'server_id': body['target'], 'returncode': 0})
                else:
                    self.send_error(404)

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


def run_update(layout, hub):
    """Update the installed node to NEW against the stand-in Hub."""
    node.write_env_file(layout.env_file('unit'), {
        'CTL_TOKEN': 'unit-token', 'ADMIN_PASSWORD': 'unit-password', 'SHELL_NAME': 'unit',
        'GPTADMIN_HUB_HOST': '127.0.0.1', 'GPTADMIN_HUB_PORT': str(hub.port), 'PUBLIC_ORIGIN': hub.origin})
    args = SimpleNamespace(name='unit', package='unit.tar.gz', wait_secs=1, require_drain=True,
                           expected_revision=OLD)

    def systemctl(runner, *argv, **kwargs):
        if argv and argv[0] == 'restart':  # The build that starts now answers from now on.
            hub.commit = node.current_target(layout).name.rsplit('-', 1)[0]

    def service_identity(runner, unit):
        return {'pid': 4242, 'active': True,
                'executable': os.path.realpath(node.current_target(layout) / 'bin' / 'gptadmin-node')}

    with ExitStack() as stack:
        for name, value in (('require_root', None), ('require_startable_with_leftovers', None),
                            ('host_arch', 'amd64'), ('check_disk_floor', None), ('verify_elf_binary', None)):
            stack.enter_context(patch.object(node, name, return_value=value))
        stack.enter_context(patch.object(node, 'service_identity', side_effect=service_identity))
        stack.enter_context(patch.object(node, 'systemctl', side_effect=systemctl))
        stack.enter_context(staged_update_package(extract))
        node.cmd_update(args, layout, node.Runner())


@pytest.mark.parametrize('broken', ['login', 'command'])
def test_healthy_build_that_refuses_what_worked_before_is_rolled_back(installed, broken):
    layout, old = installed
    hub = StandInHub()
    hub.refusing = {NEW: {broken}}
    try:
        with patch.object(node, 'OUTSIDE_CHECK_TIMEOUT_SECS', 0.3), \
                patch.object(node, 'OUTSIDE_CHECK_INTERVAL_SECS', 0.05):
            with pytest.raises(node.RuntimeFailure, match='outside check'):
                run_update(layout, hub)
        assert node.current_target(layout).name == old.name
        assert hub.commit == OLD  # the previous build answers again
        assert hub.login_attempts >= 3  # several tries before the rollback
    finally:
        hub.close()


@pytest.mark.parametrize('broken', ['login', 'command'])
def test_refusal_that_existed_before_the_update_rolls_nothing_back(installed, broken):
    layout, old = installed
    hub = StandInHub()
    hub.refusing = {OLD: {broken}, NEW: {broken}}
    try:
        run_update(layout, hub)
        assert node.current_target(layout).name == f'{NEW}-1'
        assert node.current_target(layout).name != old.name
        assert hub.commit == NEW
        # What failed before is never required after: one round proves the probe that worked.
        assert hub.login_attempts == 2
    finally:
        hub.close()
