"""`bezhands mesh-commands` as a process against a recorded owner API."""
import json
import os
from pathlib import Path
import subprocess
import sys
import threading
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

import pytest

ROOT = Path(__file__).resolve().parents[1]
OWNER, LOCAL, PEER = 'fixture-owner', 'a' * 64, 'b' * 64


@pytest.fixture
def full(tmp_path):
    state = {'routes': {'shell:home-pc': PEER}, 'available': True, 'reason': ''}

    class Handler(BaseHTTPRequestHandler):
        def log_message(self, *args):
            pass

        def reply(self, status, body):
            data = json.dumps(body).encode()
            self.send_response(status)
            self.send_header('Content-Length', str(len(data)))
            self.end_headers()
            self.wfile.write(data)

        def do_GET(self):
            assert self.headers['Authorization'] == 'Bearer ' + OWNER and self.path == '/admin/api/mesh-commands'
            self.reply(200, {'available': state['available'], 'node_id': LOCAL, 'reason': state['reason'], 'routes': [
                {'target': target, 'node_id': peer, 'path': {'kind': 'relay'}, 'delivered': 3, 'fallback': 1, 'unanswered': 0, 'down': False}
                for target, peer in state['routes'].items()]})

    server = ThreadingHTTPServer(('127.0.0.1', 0), Handler)
    threading.Thread(target=server.serve_forever, daemon=True).start()
    (tmp_path / 'gptadmin.env').write_text(f'GPTADMIN_AUTH_MODE=reader\nGPTADMIN_HUB_HOST=127.0.0.1\nGPTADMIN_HUB_PORT={server.server_port}\nCTL_TOKEN={OWNER}\n')
    env = dict(PATH=os.environ['PATH'], HOME=str(tmp_path), GPTADMIN_CONFIG_DIR=str(tmp_path), GPTADMIN_HOME=str(tmp_path), GPTADMIN_ROOT=str(tmp_path))

    def run(*args):
        done = subprocess.run([sys.executable, ROOT / 'cli.py', '--user', 'mesh-commands', *args], env=env, cwd=tmp_path,
                              capture_output=True, text=True, timeout=30)
        assert OWNER not in done.stdout + done.stderr
        return done

    yield state, run
    server.shutdown()
    server.server_close()


def test_status_lists_automatic_route(full):
    _, run = full
    done = run('status')
    assert done.returncode == 0, done.stderr
    assert 'shell:home-pc: через релей; доставлено 3, запасным путём 1' in done.stdout


def test_status_explains_fallback(full):
    state, run = full
    state.update(routes={}, available=False, reason='meshd is not configured')
    done = run('status')
    assert done.returncode == 0, done.stderr
    assert 'WebSocket или HTTPS' in done.stdout and state['reason'] in done.stdout
