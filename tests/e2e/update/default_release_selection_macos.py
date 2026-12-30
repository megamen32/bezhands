"""Observe an installed Mac updater selecting the next v<N>, without installing it."""
import json
import os
from pathlib import Path
import platform
import subprocess
import sys
import tempfile

from full_updates_itself import Releases, REPOSITORY


def main():
    if (sys.platform != "darwin" or not __debug__ or os.geteuid() == 0
            or os.environ.get("GITHUB_ACTIONS") != "true"
            or os.environ.get("RUNNER_ENVIRONMENT") != "github-hosted"):
        raise SystemExit("Requires a disposable GitHub-hosted Mac")
    arch = {"x86_64": "amd64", "arm64": "arm64"}[platform.machine()]
    name = f"bezhands-full-darwin-{arch}.tar.gz"
    updater = Path(__file__).resolve().parents[3] / "scripts/gptadmin_node_macos_autoupdate.py"
    with tempfile.TemporaryDirectory(prefix="mac-default-release-") as directory:
        root = Path(directory)
        installed = {"build_version": 1274, "git_commit": "3" * 40, "platform": "darwin", "arch": arch}
        target = {**installed, "build_version": 1275, "git_commit": "5" * 40}
        (root / "state.json").write_text(json.dumps(installed))
        (root / "autoupdate.json").write_text('{"enabled":true}')
        package = root / "fixture.tar.gz"
        package.write_bytes(b"deliberately corrupt fixture, never installed")
        releases = Releases(root)
        for row in (installed, target):
            releases.publish(row["build_version"], row, package, "9" * 64)
        releases.index = [
            {"tag_name": tag, "name": f"Bez Hands {tag}", "draft": False, "prerelease": False,
             "published_at": "2026-12-29T00:00:00Z", "assets": []}
            for tag in releases.rows
        ]
        run = subprocess.run(
            [sys.executable, "-B", updater], capture_output=True, text=True, timeout=60,
            env=dict(os.environ, SSL_CERT_FILE=str(releases.certificate), NO_PROXY="*",
                     GPTADMIN_NODE_MACOS_ROOT=str(root), GPTADMIN_NODE_MACOS_PLIST=str(root / "absent.plist")),
        )
        expected = f"github.com{REPOSITORY}/releases/download/v1275/{name}"
        assert run.returncode == 0 and expected in releases.seen, (run.stderr, releases.seen)
        assert json.loads((root / "last-check.json").read_text())["problem"] == "release asset digest mismatch"
        assert json.loads((root / "state.json").read_text()) == installed
        print("PASS macOS: Full without a channel chose v1275 and refused its corrupt fixture")


if __name__ == "__main__":
    main()
