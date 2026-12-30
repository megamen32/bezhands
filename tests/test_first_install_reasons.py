from __future__ import annotations

import os
import http.server
import json
import subprocess
import sys
import threading
from pathlib import Path

import cli


ROOT = Path(__file__).resolve().parents[1]
CLI = ROOT / "cli.py"


def _fake_command(directory: Path, name: str, body: str) -> Path:
    path = directory / name
    path.write_text(f"#!/bin/sh\n{body}\n")
    path.chmod(0o755)
    return path


def test_first_system_install_rejects_missing_systemd_before_download(tmp_path):
    bin_dir = tmp_path / "bin"
    bin_dir.mkdir()
    systemd_calls = tmp_path / "systemd-calls"
    download_calls = tmp_path / "download-calls"
    _fake_command(bin_dir, "systemctl", f'printf "systemctl %s\\n" "$*" >> {systemd_calls}; exit 1')
    _fake_command(bin_dir, "curl", f'printf "curl %s\\n" "$*" >> {download_calls}; exit 88')

    env = {
        **os.environ,
        "PATH": f"{bin_dir}:{os.environ['PATH']}",
        "GPTADMIN_HOME": str(tmp_path / "home"),
        "GPTADMIN_CONFIG_DIR": str(tmp_path / "config"),
        "GPTADMIN_CLI_PATH": str(tmp_path / "bin" / "bezhands"),
        "GPTADMIN_AUTO_UPDATE": "true",
        "GPTADMIN_INSTALL_MODE": "user",
        "HOME": str(tmp_path / "home"),
        "CLI_URL": "https://example.invalid/bezhands-cli.py",
        "NO_COLOR": "1",
    }
    result = subprocess.run(
        [
            sys.executable,
            str(CLI),
            "--user",
            "setup",
            "--silent",
            "--hub",
            "--tunnel",
            "none",
            "--pkg-hub",
            "https://example.invalid/bezhands-hub.tgz",
        ],
        cwd=ROOT,
        env=env,
        text=True,
        capture_output=True,
        timeout=10,
    )

    assert result.returncode != 0
    assert "systemd is required to install BezHands services" in result.stderr
    assert not download_calls.exists(), "installer attempted a download before systemd preflight"

class _NotFound(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        self.send_response(404)
        self.end_headers()

    def log_message(self, *_):
        pass


def test_status_explains_last_service_error_after_http_failure(tmp_path):
    server = http.server.ThreadingHTTPServer(("127.0.0.1", 0), _NotFound)
    thread = threading.Thread(target=server.serve_forever, daemon=True)
    thread.start()
    try:
        home = tmp_path / "home"
        unit = home / ".config" / "systemd" / "user" / "gptadmin-hub.service"
        unit.parent.mkdir(parents=True)
        unit.write_text("[Service]\nExecStart=/bin/false\n")
        config = tmp_path / "config"
        config.mkdir()
        (config / "gptadmin.env").write_text(
            f"INSTALL_HUB=true\nHUB_URL=http://127.0.0.1:{server.server_port}\n"
        )
        fake_bin = tmp_path / "bin"
        fake_bin.mkdir()
        systemctl_body = "\n".join([
            'case "$*" in',
            '  *is-active*) echo activating; exit 3 ;;',
            '  *is-enabled*) echo enabled; exit 0 ;;',
            '  *show*) echo 321; exit 0 ;;',
            '  *) exit 0 ;;',
            'esac',
        ])
        _fake_command(fake_bin, "systemctl", systemctl_body)
        _fake_command(fake_bin, "journalctl", 'echo "Hub failed: delegated cgroup unavailable"')

        env = {
            **os.environ,
            "PATH": f"{fake_bin}:{os.environ['PATH']}",
            "GPTADMIN_INSTALL_MODE": "user",
            "GPTADMIN_USER_HOME": str(home),
            "GPTADMIN_HOME": str(tmp_path / "install"),
            "GPTADMIN_CONFIG_DIR": str(config),
            "GPTADMIN_CLI_PATH": str(tmp_path / "bin" / "bezhands"),
            "GPTADMIN_AUTO_UPDATE": "true",
            "NO_COLOR": "1",
        }
        result = subprocess.run(
            [sys.executable, str(CLI), "--user", "status"],
            cwd=ROOT,
            env=env,
            text=True,
            capture_output=True,
            timeout=10,
        )
    finally:
        server.shutdown()
        thread.join(timeout=5)

    assert result.returncode == 0
    assert "activating" in result.stdout
    assert "HTTP 404" in result.stdout
    assert "Hub failed: delegated cgroup unavailable" in result.stdout
    assert "Next step: run `bezhands logs server`" in result.stdout


def test_browser_missing_message_says_optional():
    message = cli._slot_unavailable_message("browser_use", FileNotFoundError())
    assert "no browser is installed on this machine" in message
    assert "browser_use is optional" in message

class _HealthyWithWarning(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        body = json.dumps({
            "ok": True,
            "node_budget_warning": "Node resource budget disabled: cgroup v1 is in use",
        }).encode()
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def log_message(self, *_):
        pass


def test_status_shows_cgroup_budget_warning(tmp_path):
    server = http.server.ThreadingHTTPServer(("127.0.0.1", 0), _HealthyWithWarning)
    thread = threading.Thread(target=server.serve_forever, daemon=True)
    thread.start()
    try:
        home = tmp_path / "home"
        unit = home / ".config" / "systemd" / "user" / "gptadmin-hub.service"
        unit.parent.mkdir(parents=True)
        unit.write_text("[Service]\nExecStart=/bin/true\n")
        config = tmp_path / "config"
        config.mkdir()
        (config / "gptadmin.env").write_text(
            f"INSTALL_HUB=true\nHUB_URL=http://127.0.0.1:{server.server_port}\n"
        )
        fake_bin = tmp_path / "bin"
        fake_bin.mkdir()
        _fake_command(
            fake_bin,
            "systemctl",
            'case "$*" in *is-active*) echo active ;; *is-enabled*) echo enabled ;; *show*) echo 321 ;; esac',
        )
        env = {
            **os.environ,
            "PATH": f"{fake_bin}:{os.environ['PATH']}",
            "GPTADMIN_INSTALL_MODE": "user",
            "GPTADMIN_USER_HOME": str(home),
            "GPTADMIN_HOME": str(tmp_path / "install"),
            "GPTADMIN_CONFIG_DIR": str(config),
            "GPTADMIN_CLI_PATH": str(tmp_path / "bin" / "bezhands"),
            "GPTADMIN_AUTO_UPDATE": "true",
            "NO_COLOR": "1",
        }
        result = subprocess.run(
            [sys.executable, str(CLI), "--user", "status"],
            cwd=ROOT,
            env=env,
            text=True,
            capture_output=True,
            timeout=10,
        )
    finally:
        server.shutdown()
        thread.join(timeout=5)

    assert result.returncode == 0
    assert "warning: Node resource budget disabled: cgroup v1 is in use" in result.stdout

def test_bootstrap_installer_rejects_missing_systemd_before_download(tmp_path):
    bin_dir = tmp_path / "bin"
    bin_dir.mkdir()
    download_calls = tmp_path / "download-calls"
    _fake_command(bin_dir, "systemctl", "exit 1")
    _fake_command(bin_dir, "curl", f'printf "curl %s\\n" "$*" >> {download_calls}; exit 88')
    env = {
        **os.environ,
        "PATH": f"{bin_dir}:{os.environ['PATH']}",
        "GPTADMIN_INSTALL_MODE": "user",
        "HOME": str(tmp_path / "home"),
        "GPTADMIN_AUTO_UPDATE": "true",
        "CLI_URL": "https://example.invalid/bezhands-cli.py",
        "NO_COLOR": "1",
    }
    result = subprocess.run(
        ["bash", str(ROOT / "deploy/install.sh")],
        cwd=ROOT,
        env=env,
        text=True,
        capture_output=True,
        timeout=10,
    )
    assert result.returncode != 0
    assert "systemd is required to install BezHands services" in result.stderr
    assert not download_calls.exists(), "bootstrap installer attempted a download before systemd preflight"
