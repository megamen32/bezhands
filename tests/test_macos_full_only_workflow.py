"""The macOS acceptance must run when a Full retirement boundary changes."""
from fnmatch import fnmatchcase
from pathlib import Path

import yaml


def test_mac_full_acceptance_covers_retirement_boundaries():
    workflow_path = Path(__file__).resolve().parents[1] / ".github/workflows/macos-full-only.yml"
    workflow = yaml.safe_load(workflow_path.read_text())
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
