"""The standalone-client guard must not veto an existing native Full role."""
import os
from pathlib import Path
import subprocess
import sys
import tempfile

ROOT = Path(__file__).resolve().parents[1]
SCRIPT = ROOT / "deploy/install.sh"
REFUSAL = "BezHands full (hub and client) is already installed on this Mac."


def _bootstrap_probe(script, role, action, saved_client=False):
    # Execute the real bootstrap; every network call is replaced by a failing
    # marker and every writable location is private scratch.
    with tempfile.TemporaryDirectory() as scratch:
        root = Path(scratch)
        home = root / "home"
        agents = home / "Library/LaunchAgents"
        node = home / "Library/Application Support/GPTAdmin/Node"
        agents.mkdir(parents=True)
        node.mkdir(parents=True)
        (agents / "com.gptadmin.node.plist").touch()
        (node / "node.env.json").write_text("{}")
        config = root / "config"
        if saved_client:
            config.mkdir()
            (config / "gptadmin.env").write_text("INSTALL_HUB=false\nINSTALL_SHELLMCP=true\n")
        tools = root / "tools"
        tools.mkdir()
        (tools / "uname").write_text('#!/bin/sh\n[ "$1" = -s ] && echo Darwin || echo arm64\n')
        (tools / "curl").write_text('#!/bin/sh\nprintf "download-boundary\\n" >> "$REQUESTS"\nexit 22\n')
        for helper in tools.iterdir():
            helper.chmod(0o700)
        requests = root / "requests"
        env = {
            "PATH": f"{tools}:{Path(sys.executable).parent}:{os.defpath}",
            "HOME": str(home),
            "LC_ALL": "C",
            "GPTADMIN_USER_HOME": str(home),
            "GPTADMIN_HOME": str(root / "install"),
            "GPTADMIN_CONFIG_DIR": str(config),
            "GPTADMIN_CLI_PATH": str(root / "bin/bezhands"),
            "GPTADMIN_NODE_BIN": str(root / "absent"),
            "GPTADMIN_INSTALL_MODE": "user",
            "GPTADMIN_INSTALL_ACTION": action,
            "GPTADMIN_INSTALL_ROLE": role,
            "GPTADMIN_INSTALL_SILENT": "1",
            "CLI_URL": "https://fixture.invalid/cli",
            "RELEASES_URL": "https://fixture.invalid/release",
            "PKG_ALL_URL": "https://fixture.invalid/full",
            "PKG_HUB_URL": "https://fixture.invalid/full",
            "PKG_SHELLMCP_URL": "https://fixture.invalid/client",
            "REQUESTS": str(requests),
            "TMPDIR": scratch,
        }
        run = subprocess.run(["bash", "-s"], input=script, env=env, text=True, capture_output=True, timeout=10)
        return run.returncode, run.stdout + run.stderr, requests.exists()


def test_mac_native_full_allows_only_non_client_bootstrap():
    script = SCRIPT.read_text()
    for role, action, saved_client in (("client", "setup", False), ("executor", "update", False), ("", "update", True), ("full", "update", True)):
        status, output, downloaded = _bootstrap_probe(script, role, action, saved_client)
        assert status and REFUSAL in output and not downloaded, (role, action, output)
    for action in ("setup", "update", "reinstall"):
        status, output, downloaded = _bootstrap_probe(script, "full", action)
        assert status and REFUSAL not in output and downloaded, (action, output)


def test_mac_full_cli_refuses_only_standalone_setup(monkeypatch):
    import contextlib
    import io
    import runpy
    from types import SimpleNamespace
    import unittest

    monkeypatch.setenv("LC_ALL", "C")
    cli = runpy.run_path(str(ROOT / "cli.py"), run_name="mac_full_guard_fixture")
    install = cli["_run_install_command"]
    state = install.__globals__

    class ReachedInstallBoundary(Exception):
        pass

    def stop_before_mutation():
        raise ReachedInstallBoundary

    state["_mac_full_installation"] = lambda: Path("/synthetic/full")
    state["env_read"] = lambda: {}
    state["need_root"] = stop_before_mutation
    check = unittest.TestCase()

    for args in (
        SimpleNamespace(func=state["setup_interactive"], role="client"),
        SimpleNamespace(func=state["setup_interactive"], role="executor"),
        SimpleNamespace(func=state["setup_interactive"], role=None, shellmcp=True),
    ):
        output = io.StringIO()
        with contextlib.redirect_stdout(output), contextlib.redirect_stderr(output):
            with check.assertRaises(SystemExit):
                install(args)
        assert REFUSAL in output.getvalue()

    for role in ("full", "node"):
        with check.assertRaises(ReachedInstallBoundary):
            install(SimpleNamespace(func=state["setup_interactive"], role=role))
    # Both update and native join activation reach their pre-existing handlers.
    for command in ("cmd_update", "_activate_user_join"):
        with check.assertRaises(ReachedInstallBoundary):
            install(SimpleNamespace(func=state[command]))
