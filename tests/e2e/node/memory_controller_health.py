#!/usr/bin/env python3
"""Real managed Node on a disposable systemd runner with cgroup v2 memory."""
from contextlib import ExitStack
import json
from pathlib import Path
import secrets
import subprocess
import sys
import tempfile
import time
from urllib.error import URLError
from urllib.request import urlopen

from topology_fixture import Hub


def check(binary, emulator=None):
    unit = "bh-memory-" + secrets.token_hex(8) + ".service"
    with tempfile.TemporaryDirectory(prefix="bh-memory-health-") as directory, ExitStack() as stack:
        hub = Hub(stack, Path(directory), "budget-fixture", binary)
        hub.env.update(GPTADMIN_NODE_BUDGET="1", GPTADMIN_HUB_MEMORY_MIB="192",
                       GOMAXPROCS="1", SHELLMCP_DEFAULT_USER="root")
        cmd = ["systemd-run", "--unit=" + unit, "--collect",
               "--property=Delegate=cpu memory", "--property=MemoryAccounting=yes",
               "--property=MemoryMax=768M", "--property=MemorySwapMax=0",
               "--working-directory=" + str(hub.path)]
        cmd += [f"--setenv={key}={value}" for key, value in hub.env.items()]
        cmd += ([str(emulator)] if emulator else []) + [str(binary)]
        try:
            subprocess.run(cmd, check=True)
            deadline = time.monotonic() + 40
            while True:
                try:
                    with urlopen(hub.origin + "/healthz", timeout=2) as response:
                        body = json.load(response)
                        if response.status == 200 and body.get("ok") is True:
                            break
                except (URLError, TimeoutError):
                    pass
                if time.monotonic() >= deadline:
                    raise AssertionError("real Node did not return health 200")
                time.sleep(0.2)
            result = subprocess.run(["systemctl", "show", unit, "-p", "ControlGroup", "--value"],
                                    text=True, capture_output=True, check=True)
            group = result.stdout.strip()
            if not group.startswith("/"):
                raise AssertionError(f"missing unit cgroup: {group!r}")
            leaf = Path("/sys/fs/cgroup") / group.lstrip("/") / "hub"
            hard = int((leaf / "memory.max").read_text())
            swap = int((leaf / "memory.swap.max").read_text())
            current = int((leaf / "memory.current").read_text())
            if hard != 192 * 1024 * 1024 or swap != 0:
                raise AssertionError(f"unexpected enforced limits: memory.max={hard}, swap.max={swap}")
            print(f"HEALTH_200 memory.max={hard} swap.max={swap} memory.current={current}")
        except Exception:
            subprocess.run(["journalctl", "--no-pager", "-u", unit, "-n", "30"], check=False)
            raise
        finally:
            subprocess.run(["systemctl", "stop", unit], check=False)


if __name__ == "__main__":
    check(Path(sys.argv[1]).resolve(strict=True),
          Path(sys.argv[2]).resolve(strict=True) if len(sys.argv) > 2 else None)
