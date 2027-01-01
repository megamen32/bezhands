"""Exercise the native Full updater across the Linux service-name transition."""
import hashlib
import json
import os
from pathlib import Path
import socket
import subprocess
import sys
import tarfile
import time
from urllib.error import URLError
from urllib.request import urlopen


OLD = "gptadmin-hub.service"
NEW = "bezhands-full.service"
OLD_TIMER = "gptadmin-auto-update.timer"
NEW_TIMER = "bezhands-update.timer"
UNIT_DIR = Path("/etc/systemd/system")
UNITS = (
    OLD, NEW, OLD_TIMER, NEW_TIMER,
    "gptadmin-auto-update.service", "bezhands-update.service",
    "gptadmin-scheduled-update.service", "bezhands-scheduled-update.service",
)


def systemctl(*args, check=True):
    return subprocess.run(("systemctl", *args), check=check, text=True, capture_output=True)


def bundle(root, label, version, cli, node):
    folder = root / label
    folder.mkdir()
    package = folder / "bezhands-ubuntu-x64-full.tar.gz"
    with tarfile.open(package, "w:gz") as archive:
        archive.add(cli, arcname="./bin/bezhands")
        archive.add(node.resolve(strict=True), arcname="./bin/gptadmin-node")
    matrix = {
        "schema": "gptadmin.release-matrix/v2",
        "build_version": version,
        "git_commit": "a" * 40,
        "artifacts": [
            {
                "file": package.name,
                "size": package.stat().st_size,
                "sha256": hashlib.sha256(package.read_bytes()).hexdigest(),
                "platform": "ubuntu", "arch": "x64", "edition": "full",
            },
        ],
    }
    (folder / "bezhands-release-matrix.json").write_text(json.dumps(matrix))
    return package


def read_version(port):
    try:
        with urlopen(f"http://127.0.0.1:{port}/version", timeout=1) as response:
            value = json.load(response)
            return response.status == 200 and value.get("ok") is True
    except (OSError, URLError, ValueError):
        return False


def transition(cli, env, port, package, fault):
    assert read_version(port), "baseline must serve before the transition"
    with subprocess.Popen(
        [str(cli), "--system", "update", "--pkg-hub", str(package)],
        env=env, text=True, stdout=subprocess.PIPE, stderr=subprocess.STDOUT,
    ) as update:
        statuses = []
        deadline = time.monotonic() + 120
        try:
            while update.poll() is None:
                if time.monotonic() >= deadline:
                    raise TimeoutError("native update did not finish")
                statuses.append(read_version(port))
                time.sleep(0.02)
            output, _ = update.communicate()
        finally:
            if update.poll() is None:
                update.kill()
        print(output, flush=True)
        if fault:
            assert update.returncode != 0 and "Откатено к прежнему состоянию" in output, output
        else:
            assert update.returncode == 0, output
    assert len(statuses) >= 2, "did not sample live traffic during the transition"
    assert read_version(port), "the consumer did not recover"
    return statuses.count(False), len(statuses)


def verify_restored():
    systemctl("is-active", OLD, OLD_TIMER)
    systemctl("is-enabled", OLD, OLD_TIMER)
    assert not (UNIT_DIR / OLD).is_symlink()
    assert not os.path.lexists(UNIT_DIR / NEW)
    assert not os.path.lexists(UNIT_DIR / NEW_TIMER)


def verify_upgraded():
    systemctl("is-active", NEW, NEW_TIMER)
    systemctl("is-enabled", NEW, NEW_TIMER)
    for old, new in ((OLD, NEW), (OLD_TIMER, NEW_TIMER)):
        assert (UNIT_DIR / old).readlink() == Path(new)
        for prop in ("Id", "ActiveState"):
            assert systemctl("show", "-p", prop, "--value", old).stdout == systemctl(
                "show", "-p", prop, "--value", new,
            ).stdout
    assert int(systemctl("show", "-p", "MainPID", "--value", NEW).stdout) > 0


def run(root):
    assert __debug__ and os.geteuid() == 0
    assert os.environ.get("RUNNER_ENVIRONMENT") == "github-hosted"
    assert Path("/proc/1/comm").read_text().strip() == "systemd"
    for unit in UNITS:
        state = systemctl("show", "-p", "LoadState", "--value", unit, check=False)
        assert state.stdout.strip() == "not-found", (unit, state.stdout, state.stderr)
    legacy, candidate, node = (root / name for name in ("legacy", "candidate", "node"))
    previous = bundle(root, "previous", 1280, legacy, node)
    good = bundle(root, "good", 1281, candidate, node)
    bad = bundle(root, "fault", 1281, candidate, Path("/usr/bin/false"))
    env = {
        **os.environ,
        "GPTADMIN_HOME": str(root / "opt"),
        "GPTADMIN_CONFIG_DIR": str(root / "etc"),
        "GPTADMIN_CLI_PATH": str(root / "installed" / "bezhands"),
        "GPTADMIN_LOG_DIR": str(root / "logs"),
        "GPTADMIN_HEALTH_TIMEOUT_S": "12",
    }
    with socket.socket() as sock:
        sock.bind(("127.0.0.1", 0))
        port = sock.getsockname()[1]
    try:
        setup = subprocess.run(
            [str(legacy), "--system", "setup", "--silent", "--role", "full",
             "--hub-port", str(port), "--pkg-hub", str(previous)],
            check=True, env=env, text=True, capture_output=True, timeout=120,
        )
        print(setup.stdout, flush=True)
        verify_restored()
        installed_node = root / "opt" / "bin" / "gptadmin-node"
        expected = hashlib.sha256(node.read_bytes()).digest()
        rollback = transition(candidate, env, port, bad, fault=True)
        verify_restored()
        assert hashlib.sha256(installed_node.read_bytes()).digest() == expected
        upgrade = transition(candidate, env, port, good, fault=False)
        verify_upgraded()
        print(f"rollback failed requests / total: {rollback}; update: {upgrade}", flush=True)
        assert rollback[0] == upgrade[0] == 0, "systemd transition interrupted live consumer requests"
    except subprocess.CalledProcessError as error:
        print(error.stdout, error.stderr, flush=True)
        raise
    finally:
        subprocess.run(["journalctl", "--no-pager", "-n", "30", "-u", OLD, "-u", NEW], check=False)
        for unit in UNITS:
            systemctl("disable", "--now", unit, check=False)
            (UNIT_DIR / unit).unlink(missing_ok=True)
        systemctl("daemon-reload")


if __name__ == "__main__":
    run(Path(sys.argv[1]).resolve())
