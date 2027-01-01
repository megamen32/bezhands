#!/usr/bin/env python3
"""The native Full updater must refuse ordered state before changing the service."""
import os
from pathlib import Path
import subprocess
import sys
import tempfile


def refuses(binary, mode, retained, reason):
    with tempfile.TemporaryDirectory(prefix="native-authority-") as directory:
        root = Path(directory)
        config = root / ".config" / "gptadmin"
        config.mkdir(parents=True)
        env_content = f"GPTADMIN_INSTALL_ROLE=node\nGPTADMIN_MESH_MODE={mode}\n"
        (config / "gptadmin.env").write_text(env_content)
        if retained:
            (config / "ordered-control.json").write_text("{}")
        run = subprocess.run(
            [binary, "--user", "update", "--force", "--pkg-all", str(root / "absent.tar.gz")],
            env={"PATH": os.defpath, "HOME": directory}, capture_output=True, timeout=5,
        )
        assert run.returncode != 0 and reason in run.stderr, run.stderr.decode(errors="replace")
        assert (config / "gptadmin.env").read_text() == env_content
        assert not (root / ".local").exists(), "updater touched the installation"


if __name__ == "__main__":
    cli = str(Path(sys.argv[1]).resolve(strict=True))
    refuses(cli, "ordered", False, b"ordered authority has been retired")
    refuses(cli, "off", True, b"retained ordered authority")
    print("Native Full update refused ordered state without touching the service")
