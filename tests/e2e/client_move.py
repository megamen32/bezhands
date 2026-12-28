#!/usr/bin/env python3
"""Install a user client, then let the system install take it over.

This changes the machine it runs on: it needs a disposable CI runner with sudo.
"""

from __future__ import annotations

import argparse
import json
import os
import subprocess
import sys
import tarfile
import tempfile
import time
from pathlib import Path

HOME = Path.home()
USER_ETC, SYSTEM_ETC = HOME / ".config/gptadmin", Path("/etc/gptadmin")
USER_BINARY, SYSTEM_BINARY = HOME / ".local/share/gptadmin/bin/shellmcp", Path("/opt/gptadmin/bin/shellmcp")
USER_CLI = HOME / ".local/bin/bezhands"
# Nothing listens there. A client without its server keeps running and asks again.
HUB = "https://localhost:9"


def package(folder: Path, name: str, binary: Path) -> Path:
    path = folder / name
    with tarfile.open(path, "w:gz", dereference=True) as archive:
        archive.add(binary, "bin/shellmcp")
    return path


def setup(prefix: list[str], cli: Path, scope: str, archive: Path, *extra: str) -> int:
    command = [*prefix, sys.executable, str(cli), f"--{scope}", "setup", "--silent", "--role", "client", "--no-grepmesh", "--pkg-shellmcp", str(archive), *extra]
    print("$", *command, flush=True)
    return subprocess.run(command, check=False).returncode


def owners(binary: Path) -> list[str]:
    """Users of the processes that run this program."""
    rows = subprocess.run(["ps", "-axo", "user=,command="], check=True, capture_output=True, text=True).stdout.splitlines()
    return [row.split()[0] for row in rows if row.split()[1:2] == [str(binary)]]


def wait(what: str, ready) -> None:
    deadline = time.monotonic() + 40
    while not ready():
        assert time.monotonic() < deadline, what
        time.sleep(0.5)


def read(path: Path) -> str:
    return subprocess.run(["sudo", "cat", str(path)], check=True, capture_output=True, text=True).stdout


def exists(path: Path) -> bool:
    return subprocess.run(["sudo", "test", "-e", str(path)], check=False).returncode == 0


def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--binary", required=True, type=Path, help="native client program")
    parser.add_argument("--cli", required=True, type=Path)
    args = parser.parse_args()
    if os.environ.get("GITHUB_ACTIONS") != "true" or os.geteuid() == 0:
        raise SystemExit("this check installs services: run it on a disposable CI runner as an ordinary user")
    me = subprocess.run(["id", "-un"], check=True, capture_output=True, text=True).stdout.strip()
    if sys.platform == "linux":
        subprocess.run(["sudo", "loginctl", "enable-linger", me], check=True)
        os.environ["XDG_RUNTIME_DIR"] = f"/run/user/{os.getuid()}"
        wait("the user has no service manager", (Path(os.environ["XDG_RUNTIME_DIR"]) / "bus").exists)

    with tempfile.TemporaryDirectory() as directory:
        folder = Path(directory)
        good = package(folder, "client.tar.gz", args.binary)
        broken = package(folder, "broken.tar.gz", Path("/usr/bin/false"))
        USER_CLI.parent.mkdir(parents=True, exist_ok=True)
        USER_CLI.write_bytes(args.cli.read_bytes())
        USER_CLI.chmod(0o755)

        assert setup([], USER_CLI, "user", good, "--hub-url", HUB) == 0, "the user client was not installed"
        wait("the user client does not run", lambda: owners(USER_BINARY) == [me])
        key, identity = (USER_ETC / "shellmcp_ed25519").read_text(), json.loads((USER_ETC / "shellmcp_identity.json").read_text())
        (USER_ETC / "mcp-supervisor.json").write_text(json.dumps([{"ref": "child", "name": "child", "command": "/bin/cat", "enabled": True}]))

        assert setup(["sudo"], args.cli, "system", broken) != 0, "a client that cannot run was accepted"
        wait("the user client did not come back", lambda: owners(USER_BINARY) == [me])
        assert not owners(SYSTEM_BINARY)
        for name in ("gptadmin.env", "shellmcp_ed25519", "mcp-supervisor.json"):
            assert not exists(SYSTEM_ETC / name), f"{name} stayed after a failed move"
        print("a failed move brought the old client back", flush=True)

        assert setup(["sudo"], args.cli, "system", good) == 0, "the client was not moved"
        wait("the system client does not run as root", lambda: owners(SYSTEM_BINARY) == ["root"])
        wait("the old client still runs", lambda: not owners(USER_BINARY))
        assert read(SYSTEM_ETC / "shellmcp_ed25519") == key
        moved = json.loads(read(SYSTEM_ETC / "shellmcp_identity.json"))
        assert {name: moved.get(name) for name in ("server_id", "fingerprint")} == {name: identity.get(name) for name in ("server_id", "fingerprint")}
        assert [child["user"] for child in json.loads(read(SYSTEM_ETC / "mcp-supervisor.json"))] == [me]
        env = dict(line.split("=", 1) for line in read(SYSTEM_ETC / "gptadmin.env").splitlines() if "=" in line)
        assert (env["HUB_URL"], env["SHELLMCP_DEFAULT_USER"]) == (HUB, me)
        print("the client moved with its key, its server and the rights of its children")


if __name__ == "__main__":
    main()
