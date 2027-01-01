import importlib.util
import json
import threading
from http.server import BaseHTTPRequestHandler, HTTPServer
from pathlib import Path

import pytest

SCRIPT = Path(__file__).resolve().parents[1] / 'scripts/gptadmin_node_macos_manage.py'


@pytest.fixture
def manager():
    spec = importlib.util.spec_from_file_location('macos_manage', SCRIPT)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


@pytest.fixture
def full(tmp_path):
    """A folder of a Full and its local health answer."""
    answer = {'ok': True}

    class Health(BaseHTTPRequestHandler):
        def do_GET(self):
            self.send_response(200)
            self.end_headers()
            self.wfile.write(json.dumps(answer).encode())

        def log_message(self, *_args):
            pass

    server = HTTPServer(('127.0.0.1', 0), Health)
    threading.Thread(target=server.serve_forever, daemon=True).start()
    (tmp_path / 'node.env.json').write_text(json.dumps({'SHELL_NAME': 'my-mac', 'GPTADMIN_HUB_PORT': str(server.server_port)}))
    yield tmp_path, answer
    server.shutdown()


def test_the_service_gets_the_name_the_key_and_the_user_of_this_full(manager, full, monkeypatch):
    monkeypatch.setenv('NO_PROXY', '127.0.0.1')
    root, answer = full
    with pytest.raises(manager.NodeError):
        manager.root_service_command(root, 'install', 501)
    answer['connection_rights'] = {'key': 'public-key'}
    program = str(root / 'current/bin/gptadmin-node')
    assert manager.root_service_command(root, 'install', 501) == [
        program, 'root-service', 'install', '--machine', 'my-mac', '--key', 'public-key', '--uid', '501']
    assert manager.root_service_command(root, 'remove', 501) == [program, 'root-service', 'remove']


def test_without_a_terminal_macos_asks_at_the_screen(manager, tmp_path, monkeypatch):
    ran = []
    monkeypatch.setattr(manager, 'roots', lambda: (tmp_path / 'Application Support', None))
    monkeypatch.setattr(manager.sys.stdin, 'isatty', lambda: False, raising=False)
    monkeypatch.setattr(manager.subprocess, 'run', lambda command, **_kw: ran.append(command))
    manager.cmd_root_service(type('Args', (), {'action': 'remove'}))
    assert ran[0][:2] == ['/usr/bin/osascript', '-e']
    assert ran[0][2] == f"do shell script \"'{tmp_path}/Application Support/current/bin/gptadmin-node' root-service remove\" with administrator privileges"
