#!/usr/bin/env python3
"""Run the standalone Hub against retained and legacy authority settings."""

import os
from pathlib import Path
import subprocess
import sys
import tempfile


def refuses(binary, mode, retained, reason):
    with tempfile.TemporaryDirectory(prefix="hub-authority-") as directory:
        root = Path(directory)
        if retained:
            (root / "ordered-control.json").write_text("{}")
        env = {
            "PATH": os.environ.get("PATH", ""),
            "HOME": directory,
            "GPTADMIN_CONFIG_DIR": directory,
            "GPTADMIN_ADDR": "127.0.0.1:0",
            "GPTADMIN_MESH_MODE": mode,
        }
        try:
            run = subprocess.run([binary], env=env, capture_output=True, timeout=5)
        except subprocess.TimeoutExpired as exc:
            raise AssertionError(f"Hub kept serving with {mode=} {retained=}") from exc
        assert run.returncode != 0 and reason in run.stderr, run.stderr.decode(errors="replace")


if __name__ == "__main__":
    hub = str(Path(sys.argv[1]).resolve())
    refuses(hub, "off", True, b"retained ordered authority")
    refuses(hub, "ordered", False, b"ordered authority has been retired")
    refuses(hub, "raft", False, b"ordered authority has been retired")
    print("Hub refused retained and explicitly configured former authority")
