"""The published Actions entrypoints are the standing dispatcher's contract."""
import os
from pathlib import Path
import shutil
import subprocess

import pytest
import yaml


ROOT = Path(__file__).resolve().parents[1]
WORKFLOWS = ROOT / ".github" / "workflows"
PR_ADMISSION = (
    "(github.event_name != 'pull_request' || "
    "github.event.pull_request.head.repo.full_name != github.repository || "
    "github.base_ref != 'main' || vars.INTEGRATION_CI == 'off')"
)


def workflow(name):
    path = WORKFLOWS / f"{name}.yml"
    assert path.is_file(), f"no {path.name} for the standing dispatcher"
    return yaml.safe_load(path.read_text())


def triggers(definition):
    return definition.get("on", definition.get(True))


def condition(job_or_step):
    return " ".join(job_or_step.get("if", "").split())


def test_dispatcher_push_calls_only_read_only_product_and_memory_checks():
    batch = workflow("integration-ci")
    assert batch["name"] == "Standing integration CI"
    assert triggers(batch) == {"push": {"branches": ["integration"]}}
    assert batch["concurrency"] == {
        "group": "project-integration-${{ github.repository }}",
        "cancel-in-progress": False,
    }
    assert {job["uses"] for job in batch["jobs"].values()} == {
        "./.github/workflows/public-ci.yml", "./.github/workflows/node-memory.yml",
    }
    for job in batch["jobs"].values():
        assert not job.get("secrets")
        called = workflow(Path(job["uses"]).stem)
        assert "workflow_call" in triggers(called)
        available = job.get("permissions", batch["permissions"])
        assert all(level == "read" for level in available.values())
        for declared in [called, *called["jobs"].values()]:
            for scope, level in declared.get("permissions", {}).items():
                assert level == available.get(scope) == "read"
    assert batch["name"] not in triggers(workflow("publish-node-release"))["workflow_run"]["workflows"]


@pytest.mark.parametrize("name", ["public-ci", "node-memory"])
def test_direct_pr_entry_jobs_keep_release_prs_forks_and_rollback(name):
    definition = workflow(name)
    assert "pull_request" in triggers(definition)
    assert "workflow_dispatch" in triggers(definition)
    for job in definition["jobs"].values():
        guard = condition(job)
        # Jobs without an upstream runner or overriding the implicit success()
        # must block before a runner is allocated on a same-repo PR to main.
        if not job.get("needs") or any(fn in guard for fn in ("always()", "cancelled()", "failure()")):
            assert PR_ADMISSION in guard


def git(repo, *args):
    return subprocess.check_output(["git", "-C", str(repo), *args], text=True).strip()


@pytest.fixture
def candidate(tmp_path):
    git(tmp_path, "init", "-q", "-b", "main")
    git(tmp_path, "config", "user.email", "test@example.invalid")
    git(tmp_path, "config", "user.name", "Standing Integration Test")
    git(tmp_path, "commit", "-qm", "base", "--allow-empty")
    git(tmp_path, "update-ref", "refs/remotes/origin/main", "HEAD")
    git(tmp_path, "switch", "-qc", "integration")
    return tmp_path


def run_step(repo, step, **env):
    return subprocess.run(
        ["bash", "-e", "-o", "pipefail", "-c", step["run"]], cwd=repo,
        env={**os.environ, "GITHUB_REF": "refs/heads/integration", **env},
        capture_output=True, text=True,
    )


def test_size_gate_compares_the_batch_to_main_not_the_previous_batch(candidate):
    steps = workflow("public-ci")["jobs"]["new-source-size"]["steps"]
    step = next(s for s in steps if s.get("name") == "Check added source files against base")
    tools = candidate / "tools"
    tools.mkdir()
    shutil.copyfile(ROOT / "tools" / "ci_test_shards.py", tools / "ci_test_shards.py")
    (candidate / "new.go").write_text("package too_big\n" + "// oversized\n" * 600)
    git(candidate, "add", "new.go")
    git(candidate, "commit", "-qm", "oversize file")
    result = run_step(candidate, step, PR_BASE="", PUSH_BASE="a" * 40)
    assert result.returncode == 1
    assert "new.go: 601 physical lines (maximum 600)" in result.stdout, result.stderr


@pytest.mark.parametrize("relevant", [True, False])
def test_batch_memory_selection_preserves_the_pr_path_filter(candidate, relevant):
    memory = workflow("node-memory")
    paths = triggers(memory)["pull_request"]["paths"]
    path = candidate / (paths[0] if relevant else "README.md")
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_text("changed\n")
    git(candidate, "add", ".")
    git(candidate, "commit", "-qm", "candidate changes")
    steps = memory["jobs"]["measure"]["steps"]
    scope = next((s for s in steps if s.get("id") == "scope"), None)
    assert scope is not None, "memory check must remain path-scoped for a batch"
    for path in paths:
        assert path in scope["run"]
    assert "github.ref == 'refs/heads/integration'" in condition(scope)
    for step in steps[steps.index(scope) + 1:]:
        assert "steps.scope.outputs.required != 'false'" in condition(step)
    output = candidate / "step-output"
    output.touch()
    result = run_step(candidate, scope, GITHUB_OUTPUT=str(output))
    assert result.returncode == 0, result.stderr
    assert output.read_text() == ("" if relevant else "required=false\n")
