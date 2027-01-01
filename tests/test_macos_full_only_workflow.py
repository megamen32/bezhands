"""The macOS acceptance must run when a Full retirement boundary changes."""
from fnmatch import fnmatchcase
import os
from pathlib import Path
import subprocess

import yaml


WORKFLOW_PATH = Path(__file__).resolve().parents[1] / ".github/workflows/macos-full-only.yml"


def test_mac_full_acceptance_covers_retirement_boundaries():
    workflow = yaml.safe_load(WORKFLOW_PATH.read_text())
    events = workflow.get("on", workflow.get(True))
    paths = events["pull_request"]["paths"]
    affected = (
        "go-hub/cmd/gptadmin-node/main.go",
        "go-hub/internal/node/node.go",
        "go-hub/internal/node/macos_legacy_darwin.go",
        "go-hub/internal/hub/macos_legacy_readiness_darwin.go",
        "go-hub/internal/hub/node_membership.go",
        "go-hub/internal/hub/server.go",
        "go-shellmcp/internal/server/macos_legacy_children_darwin.go",
        "go-shellmcp/internal/server/operation_worker_cleanup.go",
        "go-shellmcp/internal/supervisor/macos_legacy_registry_darwin.go",
        "go-shellmcp/runtime/macos_legacy_children_darwin.go",
        "go-shellmcp/workerstorage/entries.go",
        "cli.py",
        "deploy/install.sh",
    )
    missing = [file for file in affected if not any(fnmatchcase(file, pattern) for pattern in paths)]
    assert not missing, f"macOS Full-only acceptance would not run for: {missing}"
    assert not any(fnmatchcase("docs/Home.md", pattern) for pattern in paths)


def test_mac_full_acceptance_fetches_the_exact_event_base_from_a_shallow_checkout(tmp_path):
    def git(cwd, *args):
        return subprocess.run(["git", *args], cwd=cwd, check=True, text=True,
                              capture_output=True).stdout.strip()

    origin = tmp_path / "origin"
    origin.mkdir()
    git(origin, "init", "-b", "release")
    git(origin, "config", "user.name", "CI workflow fixture")
    git(origin, "config", "user.email", "ci@example.invalid")
    git(origin, "config", "core.hooksPath", os.devnull)
    node_path = "go-hub/internal/node/node.go"
    node_file = origin / node_path
    node_file.parent.mkdir(parents=True)
    node_file.write_text("pinned event base\n", encoding="utf-8")
    # This base has already retired the old client, so no macOS build is needed
    # to exercise the Git preflight on Linux.
    node_file.with_name("macos_legacy_darwin.go").touch()
    git(origin, "add", ".")
    git(origin, "commit", "-m", "event base")
    event_base = git(origin, "rev-parse", "HEAD")
    for version in ("one", "two", "three"):
        node_file.write_text(version + "\n", encoding="utf-8")
        git(origin, "commit", "-am", version)

    checkout = tmp_path / "checkout"
    git(tmp_path, "clone", "--depth=2", origin.as_uri(), str(checkout))
    assert git(checkout, "rev-parse", "--is-shallow-repository") == "true"
    initial = subprocess.run(["git", "cat-file", "-e", event_base + "^{commit}"],
                             cwd=checkout, capture_output=True)
    assert initial.returncode != 0, "fixture unexpectedly contains the pinned base"

    workflow = yaml.safe_load(WORKFLOW_PATH.read_text())
    steps = workflow["jobs"]["macos-full-only"]["steps"]
    baseline = next(step["run"] for step in steps if step.get("name") == "Prove the old binary leaves the duplicate running")
    result = subprocess.run(["bash", "-eo", "pipefail", "-c", baseline], cwd=checkout,
                            env={**os.environ, "BASE": event_base, "RUNNER_TEMP": str(tmp_path)},
                            text=True, capture_output=True)
    assert result.returncode == 0, result.stderr
    assert git(checkout, "show", f"{event_base}:{node_path}") == "pinned event base"
    assert not (tmp_path / "full-before").exists()
