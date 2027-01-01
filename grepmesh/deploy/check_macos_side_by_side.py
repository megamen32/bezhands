#!/usr/bin/env python3
"""Exercise the real registration CLI and generated launchd command on a live companion."""
import json
import os
from pathlib import Path
import plistlib
import runpy
import socket
import subprocess
import sys
import tempfile
import time
import unittest
from unittest.mock import patch
from urllib.request import Request, urlopen


SOURCE = Path(os.environ.get("GREPMESH_TEST_SOURCE", Path(__file__).resolve().parents[2]))
BINARY = Path(os.environ["GREPMESH_TEST_BINARY"]).resolve()
CANARY = "Existing GrepMesh still serves this file"


def rpc(url, method, params):
    request = Request(url, data=json.dumps({
        "jsonrpc": "2.0", "id": 1, "method": method, "params": params,
    }).encode(), headers={"Content-Type": "application/json", "Accept": "application/json"})
    with urlopen(request, timeout=2) as response:
        return json.load(response)


def stop(process):
    if process.poll() is not None:
        return
    process.terminate()
    try:
        process.wait(timeout=5)
    except subprocess.TimeoutExpired:
        process.kill()
        process.wait(timeout=5)


class InstallAlongsideGrepMesh(unittest.TestCase):
    def setUp(self):
        self.home = Path(self.enterContext(tempfile.TemporaryDirectory(prefix="grepmesh-mac-"))).resolve()
        self.env = {
            "HOME": str(self.home),
            "PATH": f"{BINARY.parent}{os.pathsep}{os.defpath}",
            "XDG_CONFIG_HOME": str(self.home / "config"),
            "XDG_STATE_HOME": str(self.home / "state"),
            "XDG_CACHE_HOME": str(self.home / "cache"),
            "GPTADMIN_USER_HOME": str(self.home),
            "GPTADMIN_INSTALL_MODE": "user",
            "GPTADMIN_HOME": str(self.home / "bezhands"),
            "GPTADMIN_CONFIG_DIR": str(self.home / "bezhands-config"),
        }
        self.config_dir = Path(self.env["GPTADMIN_CONFIG_DIR"])
        self.config_dir.mkdir()
        self.files = self.home / "files"
        self.files.mkdir()
        self.canary = self.files / "canary.txt"
        self.canary.write_text(CANARY + "\n")
        with socket.socket() as reservation:
            reservation.bind(("127.0.0.1", 0))
            self.port = reservation.getsockname()[1]
        self.bind = f"127.0.0.1:{self.port}"
        self.url = f"http://{self.bind}/mcp"
        self.config = {
            "bind": self.bind, "host_id": "standalone", "root": str(self.files),
            "roots": {"proof": [str(self.files)]}, "peers": [],
            "ocr": {"enabled": False}, "stt": {"enabled": False}, "userio": {"enabled": False},
        }
        self.standalone = self.write_json(self.home / "standalone" / "config.json", self.config)
        self.original = self.standalone.read_bytes()
        log_path = self.home / "grepmesh.log"
        with log_path.open("w") as log:
            self.process = subprocess.Popen(
                [str(BINARY), "--config", str(self.standalone)],
                cwd=self.home, env=self.env, stdout=log, stderr=log,
            )
        self.addCleanup(stop, self.process)
        deadline = time.monotonic() + 12
        while self.process.poll() is None and time.monotonic() < deadline:
            try:
                response = rpc(self.url, "initialize", {
                    "protocolVersion": "2025-06-18", "capabilities": {},
                    "clientInfo": {"name": "bezhands-ci", "version": "1"},
                })
            except OSError:
                time.sleep(0.05)
                continue
            self.assertEqual(response["result"]["serverInfo"]["name"], "grepmesh")
            self.assert_serves_file(self.url)
            return
        self.fail(f"standalone GrepMesh did not start: {log_path.read_text()[-2000:]}")

    @staticmethod
    def write_json(path, value):
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_text(json.dumps(value) + "\n")
        return path

    def assert_serves_file(self, url):
        response = rpc(url, "tools/call", {"name": "read_text", "arguments": {
            "host": "standalone", "path": str(self.canary), "start_line": 1, "end_line": 1,
        }})
        result = response["result"]
        self.assertFalse(result.get("isError"), result)
        value = json.loads(result["content"][0]["text"])
        self.assertEqual(value["chunks"][0]["lines"][0]["text"], CANARY)
        self.assertIsNone(self.process.poll())

    def test_registration_preserves_existing_grepmesh(self):
        entry = {"name": "GrepMesh", "url": self.url, "transport": "streamable-http", "enabled": True}
        supervisor = self.write_json(self.config_dir / "mcp-supervisor.json", [
            {"ref": "GrepMesh", **entry}, {"ref": "unrelated"},
        ])
        registry = self.write_json(self.config_dir / "mcp.json", {
            "mcpServers": {"search-my-mesh": entry, "unrelated": {"enabled": False}},
        })
        agent = {"agent_id": "GrepMesh", **entry, "cwd": str(self.home)}
        system_agent = self.write_json(self.config_dir / "mcp-agents.d" / "grepmesh.json", agent)
        user_agent = self.write_json(
            self.home / ".config/gptadmin/mcp-agents.d/grepmesh.json", agent,
        )
        original = {path: path.read_bytes() for path in (supervisor, registry, system_agent, user_agent)}

        for _ in range(2):
            result = subprocess.run(
                [sys.executable, str(SOURCE / "grepmesh/deploy/install_gptadmin.py"),
                 "--config-dir", str(self.config_dir), "--runtime-home", str(self.home)],
                cwd=self.home, env=self.env, capture_output=True, text=True, timeout=10,
            )
            self.assertEqual(result.returncode, 0, result.stderr)
            self.assertEqual(
                {path: path.read_bytes() for path in original}, original,
                "installer overwrote existing GrepMesh registration",
            )
            registered = json.loads(registry.read_text())["mcpServers"]
            self.assert_serves_file(registered["search-my-mesh"]["url"])
            self.assertEqual(self.standalone.read_bytes(), self.original)

    def test_competing_launchd_job_stops_on_occupied_port(self):
        config = self.write_json(self.config_dir / "grepmesh.json", {
            **self.config, "host_id": "bundled",
        })
        binary = self.home / "bezhands/bin/grepmesh-mcp"
        binary.parent.mkdir(parents=True)
        binary.symlink_to(BINARY)
        # Generate the artifact without loading a launchd job on the host.
        with patch.dict(os.environ, self.env, clear=True), patch.object(sys, "platform", "darwin"):
            runpy.run_path(str(SOURCE / "cli.py"))["write_grepmesh_unit"](True, {})
        plist, = (self.home / "Library/LaunchAgents").glob("*.grepmesh.plist")
        job = plistlib.loads(plist.read_bytes())
        launch = subprocess.run(
            job["ProgramArguments"], cwd=self.home, env=self.env,
            capture_output=True, text=True, timeout=15,
        )
        self.assertEqual(launch.returncode, 0, "busy port caused a retryable launchd exit: " + launch.stderr)
        self.assertIn(f"GrepMesh not started: {self.bind} is already in use", launch.stderr)
        self.assertTrue(job["RunAtLoad"])
        self.assertEqual(job["KeepAlive"], {"SuccessfulExit": False})
        self.assertEqual(json.loads(config.read_text())["host_id"], "bundled")
        self.assert_serves_file(self.url)


if __name__ == "__main__":
    unittest.main(verbosity=2)
