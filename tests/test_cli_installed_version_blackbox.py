import http.server
import json
import os
import shutil
import subprocess
import sys
import threading
from pathlib import Path


def test_bezhands_role_help():
    cli = Path(__file__).resolve().parents[1] / 'cli.py'
    for command in ('client', 'server', 'full'):
        help_text = subprocess.check_output([sys.executable, str(cli), command, '--help'], text=True)
        assert help_text.startswith('usage: bezhands ' + command + ' ')
        if command == 'server':
            assert 'Перезапустить Server' in help_text


def test_installed_cli_reports_running_node_version(tmp_path):
    class Handler(http.server.BaseHTTPRequestHandler):
        def do_GET(self):
            assert self.path == '/version'
            self.send_response(200)
            self.end_headers()
            self.wfile.write(json.dumps({'build_version': '1248'}).encode())

        def log_message(self, *_):
            pass

    server = http.server.HTTPServer(('127.0.0.1', 0), Handler)
    thread = threading.Thread(target=server.serve_forever, daemon=True)
    thread.start()
    try:
        home = tmp_path / 'home'
        binary = home / '.local/bin/bezhands'
        binary.parent.mkdir(parents=True)
        shutil.copyfile(Path(__file__).resolve().parents[1] / 'cli.py', binary)
        config = home / '.config/gptadmin/gptadmin.env'
        config.parent.mkdir(parents=True)
        config.write_text(f'HUB_PORT={server.server_port}\n')
        result = subprocess.run(['python3', str(binary), '--user', 'version'],
                                env={**os.environ, 'HOME': str(home)},
                                text=True, capture_output=True, check=True)
        assert 'BezHands 1248' in result.stdout
    finally:
        server.shutdown()
        thread.join()
        server.server_close()


def test_installed_cli_reports_saved_version_offline(tmp_path):
    home = tmp_path / 'home'
    binary = home / '.local/bin/bezhands'
    binary.parent.mkdir(parents=True)
    shutil.copyfile(Path(__file__).resolve().parents[1] / 'cli.py', binary)
    marker = home / '.local/share/gptadmin/gptadmin_installed_build.json'
    marker.parent.mkdir(parents=True)
    marker.write_text(json.dumps({'build_version': 1248}))
    result = subprocess.run(['python3', str(binary), '--user', 'version'],
                            env={**os.environ, 'HOME': str(home)},
                            text=True, capture_output=True, check=True)
    assert 'BezHands 1248' in result.stdout


def test_full_cli_reports_selected_release_despite_legacy_version_marker(tmp_path):
    home = tmp_path / 'home'
    marker = home / '.local/share/gptadmin/gptadmin_installed_build.json'
    marker.parent.mkdir(parents=True)
    marker.write_text(json.dumps({'build_version': 1279}))
    current = tmp_path / 'current'
    cli = Path(__file__).resolve().parents[1] / 'cli.py'
    for version in (1280, 1281):
        slot = tmp_path / str(version)
        slot.mkdir()
        shutil.copyfile(cli, slot / 'cli.py')
        (slot / 'manifest.json').write_text(json.dumps({
            'schema': 'gptadmin.node-package/v1', 'build_version': version,
        }))

    for version in (1280, 1281, 1280):
        pending = tmp_path / 'next'
        pending.symlink_to(str(version))
        os.replace(pending, current)
        result = subprocess.check_output(
            [sys.executable, str(current / 'cli.py'), '--user', 'version'],
            env={**os.environ, 'HOME': str(home), 'GPTADMIN_HOME': str(marker.parent)},
            text=True,
        )
        assert f'BezHands {version}' in result, result



def test_doctor_names_home_cli_only_when_it_wins_path_lookup(tmp_path):
    if not sys.platform.startswith('linux'):
        return
    cli = Path(__file__).resolve().parents[1] / 'cli.py'
    home = tmp_path / 'home'
    legacy = home / '.local/bin/gptadmin'
    managed = tmp_path / 'system/bin/gptadmin'
    for entry in (legacy, managed):
        entry.parent.mkdir(parents=True)
        entry.write_text('#!/bin/sh\nexit 0\n')
        entry.chmod(0o755)
    original = legacy.read_bytes()
    for dirs in ((legacy.parent, managed.parent), (managed.parent, legacy.parent)):
        path = os.pathsep.join(map(str, (*dirs, '/usr/bin', '/bin')))
        result = subprocess.run(
            [sys.executable, str(cli), 'doctor'],
            env={**os.environ, 'GPTADMIN_USER_HOME': str(home),
                 'GPTADMIN_INSTALL_MODE': 'user', 'GPTADMIN_HOME': str(home / 'data'),
                 'GPTADMIN_CONFIG_DIR': str(home / 'config'), 'PATH': path},
            text=True, capture_output=True, check=True,
        )
        assert (f'{legacy} is selected first on PATH' in result.stderr) == (dirs[0] == legacy.parent)
    assert legacy.read_bytes() == original
