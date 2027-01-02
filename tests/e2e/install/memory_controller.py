#!/usr/bin/env python3
"""Exercise Full against a DietPi-shaped cgroup v2 without memory.

Run on Linux: python3 tests/e2e/install/memory_controller.py /path/to/gptadmin-node
Optional --emulator qemu-aarch64-static executes an ARM64 Node on an x86 host.
All mounts and installation paths are private to a disposable user namespace.
"""
import argparse
import os
from pathlib import Path
import socket
import subprocess
import tempfile

ROOT = Path(__file__).resolve().parents[3]
DIAGNOSTIC = "cgroup v2 memory controller"

# The machine has cgroup v2, but the memory controller is not advertised at
# the root or in system.slice.  This is not a nonexistent cgroup filesystem.
NAMESPACE = r"""
set -eu
mount --make-rprivate /
mount -t tmpfs tmpfs /sys/fs/cgroup
mkdir -p /sys/fs/cgroup/system.slice/gptadmin-hub.service
case "$1" in
    runtime-missing-service|runtime-malformed|runtime-invalid-explicit)
        printf 'cpuset cpu io memory pids\n' > /sys/fs/cgroup/cgroup.controllers ;;
    *)  printf 'cpuset cpu io pids\n' > /sys/fs/cgroup/cgroup.controllers ;;
esac
printf 'cpu pids\n' > /sys/fs/cgroup/system.slice/cgroup.controllers
printf 'cpu pids\n' > /sys/fs/cgroup/system.slice/gptadmin-hub.service/cgroup.controllers
case "$1" in
    runtime-malformed|runtime-invalid-explicit)
        printf 'cpu memory pids\n' > /sys/fs/cgroup/system.slice/gptadmin-hub.service/cgroup.controllers
        if [ "$1" = runtime-malformed ]; then value=not-a-limit; else value=max; fi
        printf '%s\n' "$value" > /sys/fs/cgroup/system.slice/memory.max ;;
esac
printf 'max 100000\n' > /sys/fs/cgroup/system.slice/cpu.max
printf 'max 100000\n' > /sys/fs/cgroup/system.slice/gptadmin-hub.service/cpu.max
mount -t tmpfs tmpfs /opt
if [ "${1#runtime}" != "$1" ]; then
    shift
    mount -t tmpfs tmpfs /proc
    mkdir -p /proc/self
    printf '0::/system.slice/gptadmin-hub.service\n' > /proc/self/cgroup
    set +e
    "$@"
    code=$?
    set -e
    test ! -e /sys/fs/cgroup/system.slice/gptadmin-hub.service/hub || exit 99
    test ! -e /sys/fs/cgroup/system.slice/gptadmin-hub.service/work || exit 99
    exit "$code"
fi
shift
exec "$@"
"""


def invoke(mode, command, env):
    user_namespace = [] if os.geteuid() == 0 else ["--user", "--map-root-user"]
    return subprocess.run(
        ["unshare", *user_namespace, "--mount", "--fork",
         "sh", "-c", NAMESPACE, "fixture", mode, *command],
        env=env, text=True, capture_output=True, timeout=60,
    )


def demand_missing(result, label, expected):
    combined = result.stdout + result.stderr
    if result.returncode != expected or DIAGNOSTIC not in combined.lower():
        raise AssertionError(
            f"{label}: expected exit {expected} and {DIAGNOSTIC!r}; "
            f"got exit {result.returncode}\n{combined}"
        )
    print(f"{label}: exit={result.returncode}, controller diagnostic present")


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("node", type=Path)
    parser.add_argument("--emulator", default="")
    parser.add_argument("--native-cli", type=Path)
    group = parser.add_mutually_exclusive_group()
    group.add_argument("--runtime-only", action="store_true")
    group.add_argument("--install-only", action="store_true")
    args = parser.parse_args()
    binary = args.node.resolve(strict=True)
    env = os.environ.copy()
    env["GPTADMIN_NODE_BUDGET"] = "1"
    if not args.install_only:
        command = ([args.emulator] if args.emulator else []) + [str(binary)]
        default = env.copy()
        default.pop("GPTADMIN_HUB_MEMORY_MIB", None)
        demand_missing(invoke("runtime-missing-root", command, default), "runtime default budget", 78)
        env["GPTADMIN_HUB_MEMORY_MIB"] = "192"
        demand_missing(invoke("runtime-missing-root", command, env), "runtime explicit 192 MiB", 78)
        demand_missing(invoke("runtime-missing-service", command, env), "runtime missing delegation", 78)
        malformed = invoke("runtime-malformed", command, env)
        if malformed.returncode != 1 or "invalid syntax" not in malformed.stderr:
            raise AssertionError(f"mandatory malformed budget error was hidden: {malformed.returncode} {malformed.stderr}")
        print("runtime malformed parent limit: exit=1, original budget error retained")
        for value in ("0", "1025"):
            invalid_env = dict(env, GPTADMIN_HUB_MEMORY_MIB=value)
            invalid = invoke("runtime-invalid-explicit", command, invalid_env)
            if invalid.returncode != 1 or "must be in 1..1024" not in invalid.stderr:
                raise AssertionError(f"invalid explicit {value} MiB limit was bypassed: {invalid.returncode} {invalid.stderr}")
        print("runtime explicit 0/1025 MiB: both rejected")
    if args.runtime_only:
        return
    with tempfile.TemporaryDirectory(prefix="node-memory-preflight-") as directory:
        root = Path(directory)
        env.update(GPTADMIN_HOME=str(root / "install"), GPTADMIN_CONFIG_DIR=str(root / "config"),
                   GPTADMIN_INSTALL_MODE="system", TMPDIR=str(root), HOME=str(root))
        no_archive = (root / "not-present.tar.gz").as_uri()
        setup = ["python3", str(ROOT / "cli.py"), "setup", "--system", "--silent",
                 "--role", "full", "--tunnel", "none", "--no-grepmesh",
                 "--pkg-hub", no_archive, "--pkg-all", no_archive]
        result = invoke("installer", setup, env)
        demand_missing(result, "ordinary Full setup", 1)
        if (root / "install").exists() or (root / "config").exists():
            raise AssertionError("ordinary setup wrote installation or configuration before preflight")
        with socket.socket() as sock:
            sock.bind(("127.0.0.1", 0))
            port = sock.getsockname()[1]
        managed = ["python3", str(ROOT / "scripts/gptadmin_node_manage.py"), "install",
                   "--name", "fixture", "--bind", f"127.0.0.1:{port}", "--yes",
                   "--package", str(root / "not-present.tar.gz")]
        demand_missing(invoke("installer", managed, env), "managed Full install", 3)
        if args.native_cli:
            native = ([args.emulator] if args.emulator else []) + [
                str(args.native_cli.resolve(strict=True)), "setup", "--system",
                "--silent", "--role", "full", "--pkg-all", no_archive]
            demand_missing(invoke("installer", native, env), "native Full setup", 1)
            if (root / "install").exists() or (root / "config").exists():
                raise AssertionError("native setup wrote installation or configuration before preflight")
        env.update(GPTADMIN_INSTALL_ROLE="full", GPTADMIN_INSTALL_SILENT="1",
                   GPTADMIN_INSTALL_ACTION="setup", GPTADMIN_CLI_PATH=str(root / "bin" / "bezhands"),
                   RELEASES_URL=no_archive)
        bootstrap = ["bash", str(ROOT / "deploy/install.sh")]
        demand_missing(invoke("installer", bootstrap, env), "native Full bootstrap", 1)
        python_bootstrap = dict(env, CLI_URL=(root / "not-present.py").as_uri())
        demand_missing(invoke("installer", bootstrap, python_bootstrap), "Python Full bootstrap", 1)
        if (root / "install").exists() or (root / "config").exists() or (root / "bin").exists():
            raise AssertionError("bootstrap wrote installation or CLI before preflight")
        client_env = dict(env, GPTADMIN_INSTALL_ROLE="client")
        client = invoke("installer", bootstrap, client_env)
        if DIAGNOSTIC in (client.stdout + client.stderr).lower():
            raise AssertionError("the Full-only memory prerequisite blocked standalone Client")
        print("standalone Client: not blocked by Full memory prerequisite")
    print("MISSING_MEMORY_CONTROLLER_PASS")


if __name__ == "__main__":
    main()
