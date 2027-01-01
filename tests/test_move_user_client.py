"""A system install takes over the client that already runs for the user."""

from __future__ import annotations

import fcntl
import json
import os
from pathlib import Path
from types import SimpleNamespace

import pytest

import cli

HUB = "https://hub.example"
IDENTITY = {"server_id": "machine", "public_key": "key", "fingerprint": "print"}


@pytest.fixture
def machine(monkeypatch, tmp_path):
    """One computer: a user client on it, and an empty place for the system one."""
    home, etc = tmp_path / "home", tmp_path / "etc"
    config = home / ".config" / "gptadmin"
    config.mkdir(parents=True)
    (config / "gptadmin.env").write_text(
        f"INSTALL_HUB=false\nINSTALL_SHELLMCP=true\nHUB_URL={HUB}\nSHELL_NAME=notebook\nSHELLMCP_TOKEN=token\n"
        f"SHELLMCP_TRANSPORT=polling\nGPTADMIN_HOME={home}/.local\nSHELLMCP_SERVICE_SCOPE=user\n")
    (config / "shellmcp_ed25519").write_text("private")
    (config / "shellmcp_ed25519.pub").write_text("public")
    (config / "shellmcp_identity.json").write_text(json.dumps(IDENTITY))
    (config / "mcp-relay.token").write_text("relay\n")
    (config / "mcp-supervisor.json").write_text(json.dumps([
        {"ref": "plain", "command": "/bin/plain"}, {"ref": "named", "command": "/bin/named", "user": "other"}, {"ref": "far", "url": "https://far.example"}]))
    monkeypatch.setenv("SUDO_USER", "me")
    monkeypatch.setattr(cli, "IS_USER_INSTALL", False)
    monkeypatch.setattr(cli, "INSTALL_SCOPE", "system")
    monkeypatch.setattr(cli, "ETC_DIR", etc)
    for name, file in {"ENV_FILE": "gptadmin.env", "MCP_TOKEN_FILE": "mcp-relay.token", "MCP_CONFIG_FILE": "mcp.json", "MCP_SUPERVISOR_CONFIG": "mcp-supervisor.json"}.items():
        monkeypatch.setattr(cli, name, etc / file)
    monkeypatch.setattr(cli.pwd, "getpwnam", lambda name: SimpleNamespace(pw_name=name, pw_uid=os.getuid(), pw_dir=str(home)))
    monkeypatch.setattr(cli.atexit, "register", lambda work: None)
    calls = []
    monkeypatch.setattr(cli._MovedClient, "service", lambda self, action: calls.append(("user", action)) or True)
    for name in ("svc_daemon_reload", "svc_autoupdate_enable_start", "svc_autoupdate_disable_stop"):
        monkeypatch.setattr(cli, name, lambda *_a, _name=name, **_k: calls.append((_name,)))
    monkeypatch.setattr(cli.time, "sleep", lambda _s: None)
    return SimpleNamespace(home=home, config=config, etc=etc, calls=calls)


def found(**args):
    return cli._user_client_to_move(SimpleNamespace(**{"hub_url": None, **args}), True)


def test_the_machine_keeps_its_name_key_and_server(machine) -> None:
    client = found()
    assert client.settings() == {"HUB_URL": HUB, "SHELL_NAME": "notebook", "SHELLMCP_TOKEN": "token", "SHELLMCP_TRANSPORT": "polling"}
    client.copy()
    for name in ("shellmcp_ed25519", "shellmcp_ed25519.pub", "shellmcp_identity.json", "mcp-relay.token"):
        assert (machine.etc / name).read_text() == (machine.config / name).read_text()
        assert (machine.etc / name).stat().st_mode & 0o777 == 0o600


def test_child_servers_do_not_become_root(machine) -> None:
    found().copy()
    servers = {server["ref"]: server.get("user") for server in json.loads((machine.etc / "mcp-supervisor.json").read_text())}
    assert servers == {"plain": "me", "named": "other", "far": None}


@pytest.mark.parametrize("line", ["INSTALL_HUB=true", "INSTALL_SHELLMCP=false"])
def test_only_a_plain_client_is_taken_over(machine, line: str) -> None:
    env = machine.config / "gptadmin.env"
    env.write_text(env.read_text() + line + "\n")
    assert found() is None


def test_nothing_to_take_over(machine, monkeypatch) -> None:
    (machine.config / "gptadmin.env").unlink()
    assert found() is None
    monkeypatch.delenv("SUDO_USER")
    assert found() is None


def test_another_server_is_refused(machine) -> None:
    assert found(hub_url=HUB + "/")
    with pytest.raises(SystemExit):
        found(hub_url="https://other.example")


def test_a_setting_cannot_carry_a_command(machine) -> None:
    env = machine.config / "gptadmin.env"
    env.write_text(env.read_text() + "SHELL_NAME=$(id)\n")
    with pytest.raises(SystemExit):
        found()


def test_a_link_is_not_followed(machine, tmp_path) -> None:
    key = machine.config / "shellmcp_ed25519"
    key.unlink()
    key.symlink_to("/etc/hostname")
    with pytest.raises(OSError):
        found().copy()


def run_setup(monkeypatch, machine, runtime):
    """The whole setup with the network and the service manager left out."""
    unit = machine.etc / "client.unit"
    monkeypatch.setattr(cli, "UNIT_PATH_SHELLMCP", unit)
    monkeypatch.setattr(cli, "UNIT_PATH_GREPMESH", machine.etc / "grepmesh.unit")
    monkeypatch.setattr(cli, "BIN_DIR", machine.etc / "bin")
    monkeypatch.setattr(cli, "CLI_PATH", machine.etc / "bin" / "bezhands")
    monkeypatch.setattr(cli, "need_root", lambda: None)
    monkeypatch.setattr(cli, "have", lambda _c: True)
    monkeypatch.setattr(cli, "download", lambda *_a: None)
    monkeypatch.setattr(cli, "_role_package_url", lambda url: url)
    monkeypatch.setattr(cli, "_verify_role_install_download", lambda *_a: None)
    monkeypatch.setattr(cli, "install_component_from_pkg", lambda *_a: None)
    monkeypatch.setattr(cli, "write_hub_unit", lambda *_a: None)
    monkeypatch.setattr(cli, "write_shellmcp_unit", lambda *_a: unit.write_text("unit"))
    monkeypatch.setattr(cli, "installed_units", lambda **_k: [("client", unit)] if unit.exists() else [])
    monkeypatch.setattr(cli, "svc_enable_start", lambda *_a: machine.calls.append(("system", "start")))
    monkeypatch.setattr(cli, "svc_disable_stop", lambda *_a: machine.calls.append(("system", "stop")))
    monkeypatch.setattr(cli, "_configure_builtin_grepmesh", lambda *_a: False)
    monkeypatch.setattr(cli, "write_grepmesh_unit", lambda *_a: None)
    monkeypatch.setattr(cli, "maybe_import_and_install_mcp_from_desktop_clients", lambda: None)
    monkeypatch.setattr(cli, "maybe_autoapprove_local_shellmcp", lambda *_a: None)
    monkeypatch.setattr(cli, "auto_configure_ai_mcp_clients", lambda *_a: None)
    monkeypatch.setattr(cli, "_doctor_service_runtime", lambda _l: (runtime, ""))
    backs = []
    monkeypatch.setattr(cli.atexit, "register", backs.append)
    clock = iter(range(0, 10000, 3))
    monkeypatch.setattr(cli.time, "monotonic", lambda: next(clock))
    args = cli.argparse.Namespace(silent=True, role="client", stage_only=False, pkg_all=None, pkg_hub=None, pkg_shellmcp=None, hub_url=None, json=False)
    try:
        cli.setup_interactive(args)
    finally:
        for back in backs:
            back()


def test_setup_moves_the_client(machine, monkeypatch, capsys) -> None:
    run_setup(monkeypatch, machine, "ok")
    services = [call for call in machine.calls if call[0] in ("user", "system")]
    assert services == [("user", "disable"), ("system", "start")]
    env = cli.env_read()
    assert (env["HUB_URL"], env["SHELL_NAME"], env["SHELLMCP_TOKEN"], env["SHELLMCP_DEFAULT_USER"]) == (HUB, "notebook", "token", "me")
    assert (env["SHELLMCP_IDENTITY_DIR"], env["SHELLMCP_SERVICE_SCOPE"]) == (str(machine.etc), "system")
    assert "approve device" not in capsys.readouterr().out
    assert (machine.config / "shellmcp_ed25519").exists()


def test_the_old_client_comes_back_when_the_new_one_fails(machine, monkeypatch) -> None:
    with pytest.raises(RuntimeError, match="does not keep running"):
        run_setup(monkeypatch, machine, "error")
    services = [call for call in machine.calls if call[0] in ("user", "system")]
    assert services == [("user", "disable"), ("system", "start"), ("system", "stop"), ("user", "enable")]
    left = {path.name for path in machine.etc.iterdir()}
    assert left <= {"bin"}, "a second try has to start clean"


@pytest.mark.parametrize("ends", [True, False])
@pytest.mark.parametrize("locale, message, other, timeout", [
    ("en_US.UTF-8", "Waiting for the previous client to finish updating.",
     "Ожидаем, пока прежний клиент завершит обновление.", "The previous client is still updating."),
    ("ru_RU.UTF-8", "Ожидаем, пока прежний клиент завершит обновление.",
     "Waiting for the previous client to finish updating.", "Прежний клиент ещё обновляется."),
])
def test_the_move_waits_for_an_update_of_the_old_client(machine, monkeypatch, capsys, ends: bool,
                                                        locale, message, other, timeout) -> None:
    # The CLI picks the locale at process startup; set the same message selector
    # here instead of inheriting the test runner's locale after importing cli.
    monkeypatch.setattr(cli, "_installer_copy", cli.partial(
        cli._pick_installer_copy, cli._installer_language(None, None, locale)))
    update = os.open(machine.config, os.O_RDONLY)
    fcntl.flock(update, fcntl.LOCK_EX)
    clock = iter(range(0, 10000, 50))
    monkeypatch.setattr(cli.time, "monotonic", lambda: next(clock))
    monkeypatch.setattr(cli.time, "sleep", lambda _s: ends and fcntl.flock(update, fcntl.LOCK_UN))
    client = found()
    try:
        if ends:
            client.stop()
        else:
            with pytest.raises(SystemExit):
                client.stop()
            client.back()
    finally:
        os.close(update)
    assert machine.calls == ([("user", "disable")] if ends else []), "the old client was not touched"
    captured = capsys.readouterr()
    assert captured.out.count(message) == 1
    assert other not in captured.out
    if not ends:
        assert timeout in captured.err
