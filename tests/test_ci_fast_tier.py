"""Black-box contract for Public Product CI routing.

Pushes to a release/<VERSION> integration branch and pull requests to it run
only the fast tier; main, tags, pull requests to main and manual runs always run
the full tier.
"""
import json
import os
import shlex
import sys
import subprocess
from pathlib import Path

import pytest
import yaml

ROOT = Path(__file__).resolve().parents[1]
OVERLAY = ROOT / ".gitpublic/public/.github/workflows"
WORKFLOWS = OVERLAY if OVERLAY.is_dir() else ROOT / ".github/workflows"
PUBLIC_CI = WORKFLOWS / "public-ci.yml"
FAST_EXPR = "startsWith(github.base_ref || github.event_name == 'push' && github.ref_name, 'release/')"
FAST_JOBS = {"new-source-size", "go-unit-tests-linux", "public-python"}


def _ci():
    return yaml.safe_load(PUBLIC_CI.read_text())


def _gate(results, full_tier, route="fast"):
    step = next(step for step in _ci()["jobs"]["ci-gate"]["steps"]
                if step.get("name") == "Require every public product gate of the selected tier")
    needs = {name: {"result": result} for name, result in results.items()}
    if needs.get("changes", {}).get("result") == "success":
        needs["changes"]["outputs"] = {"tier": route}
    env = {"PATH": os.environ.get("PATH", "/usr/bin:/bin"), "FULL_TIER": full_tier,
           "RESULTS": json.dumps(needs)}
    return subprocess.run(["bash", "-c", step["run"]], env=env, capture_output=True, timeout=30).returncode == 0


def _all(result):
    return dict.fromkeys(set(_ci()["jobs"]["ci-gate"]["needs"]), result)


def test_release_branches_trigger_ci_and_main_stays_full():
    ci = _ci()
    on = ci.get("on", ci.get(True))
    assert on["push"]["branches"] == ["main", "release/**"]
    assert on["pull_request"]["branches"] == ["main", "release/**"]
    assert not any(key.startswith("paths") for event in on.values() for key in event)
    assert ci["jobs"]["changes"]["if"] == "${{ " + FAST_EXPR + " }}"


def test_every_tier_condition_is_the_same_expression():
    # A second spelling of the tier would let one job run on the wrong tier.
    text = PUBLIC_CI.read_text()
    assert text.count("github.base_ref") == text.count(FAST_EXPR) > len(FAST_JOBS)
    assert text.count("startsWith(github.ref") == 1  # the dev channel publisher


def test_every_release_only_job_is_skipped_on_the_fast_tier():
    jobs = _ci()["jobs"]
    roots = {name for name, job in jobs.items() if not job.get("needs")} - FAST_JOBS - {"changes"}
    for name in roots:
        assert jobs[name]["if"] == "${{ !" + FAST_EXPR + " }}", name
    for name in FAST_JOBS:
        assert FAST_EXPR not in str(jobs[name].get("if", "")), name


def test_gate_table():
    fast_ok = {**_all("skipped"), **dict.fromkeys(FAST_JOBS | {"changes"}, "success")}
    full_ok = {**_all("success"), "changes": "skipped"}
    cases = [
        (full_ok, "true", True),
        (_all("success"), "true", False),                          # no classifier on full
        ({**full_ok, "public-python": "skipped"}, "true", False),
        (_all("success"), "false", False),                         # fast tier must not run release jobs
        (fast_ok, "false", True),
        (fast_ok, "true", False),                                  # full tier never accepts skips
        ({**fast_ok, "changes": "failure"}, "false", False),
        ({**fast_ok, "public-python": "failure"}, "false", False),
        ({**fast_ok, "go-unit-tests-linux": "skipped"}, "false", False),
        ({**fast_ok, "node-artifact": "failure"}, "false", False),
        ({**fast_ok, "node-artifact": "cancelled"}, "false", False),
        (_all("success"), "", False),                              # unknown tier fails closed
    ]
    for results, tier, accepted in cases:
        assert _gate(results, tier) is accepted, (tier, results)
    docs = {**_all("skipped"), "changes": "success"}
    assert not _gate(docs, "false", "")
    assert not _gate({**docs, "changes": "failure"}, "false", "docs")
    assert not _gate({**docs, "public-python": "success"}, "false", "docs")


def test_readme_only_pr_routes_to_green_gate_without_product_jobs(tmp_path):
    jobs = _ci()["jobs"]
    skipped = _all("skipped")
    assert _gate({**skipped, "changes": "success"}, "false", "docs"), (
        "a successful docs-only route with no product jobs must satisfy the required gate"
    )
    _git(tmp_path, "init", "-b", "base")
    for key, value in (("user.email", "ci@example.invalid"), ("user.name", "CI")):
        _git(tmp_path, "config", key, value)
    (tmp_path / "README.md").write_text("Before\n")
    _git(tmp_path, "add", ".")
    _git(tmp_path, "commit", "-m", "base")
    base = _git(tmp_path, "rev-parse", "HEAD")
    _git(tmp_path, "switch", "-c", "readme")
    (tmp_path / "README.md").write_text("After\n")
    _git(tmp_path, "commit", "-am", "readme")
    assert _classify(jobs, tmp_path, "push", base) == "docs"
    _git(tmp_path, "switch", "base")
    (tmp_path / "code.go").write_text("package code\n")
    _git(tmp_path, "add", "code.go")
    _git(tmp_path, "commit", "-m", "unrelated code already on base")
    pr_base = _git(tmp_path, "rev-parse", "HEAD")
    _git(tmp_path, "merge", "--no-ff", "readme")
    assert _classify(jobs, tmp_path, "pull_request", pr_base) == "docs"
    for job in FAST_JOBS:
        assert "changes" in jobs[job]["needs"]
        assert "needs.changes.outputs.tier == 'fast'" in jobs[job]["if"]

    # A docs edit must not mask source/CI edits, including executable code
    # living under docs, or a rename from code to a docs extension.
    source = tmp_path / "docs" / "fixture.py"
    source.parent.mkdir()
    source.write_text("pass\n")
    _git(tmp_path, "add", ".")
    _git(tmp_path, "commit", "-m", "fixture")
    assert _classify(jobs, tmp_path, "push", base) == "fast"
    before_rename = _git(tmp_path, "rev-parse", "HEAD")
    _git(tmp_path, "mv", "docs/fixture.py", "docs/fixture.md")
    _git(tmp_path, "commit", "-m", "rename")
    assert _classify(jobs, tmp_path, "pull_request", before_rename) == "fast"
    assert _classify(jobs, tmp_path, "push", "0" * 40) == "fast"


@pytest.mark.parametrize(("path", "expected"), [
    ("README.md", "docs"),
    ("README.ru.md", "docs"),
    ("README.zh.md", "docs"),
    ("AGENTS.md", "docs"),
    ("docs/components/HUB.md", "docs"),
    ("docs/assets/client-hub-machine.svg", "docs"),
    ("go-hub/internal/hub/custom_gpt_instructions.md", "fast"),
    ("go-hub/internal/hub/shared_workflow.md", "fast"),
    ("public/custom-gpt-instructions.md", "fast"),
    ("public/logo.svg", "fast"),
    ("admin-ui/src/logo.png", "fast"),
    ("docs/qa/fixture.md", "fast"),
    ("docs/qa/fixture.svg", "fast"),
    ("docs/replaced-code.json", "fast"),
    ("docs/operation-surfaces.tsv", "fast"),
    ("docs/NETWORK_PROXY.md", "fast"),
    ("unknown.md", "fast"),
])
def test_release_pr_only_skips_source_for_documentation_paths(tmp_path, path, expected):
    _git(tmp_path, "init", "-b", "base")
    for key, value in (("user.email", "ci@example.invalid"), ("user.name", "CI")):
        _git(tmp_path, "config", key, value)
    (tmp_path / "README.md").write_text("Before\n")
    _git(tmp_path, "add", ".")
    _git(tmp_path, "commit", "-m", "base")
    base = _git(tmp_path, "rev-parse", "HEAD")
    (tmp_path / "README.md").write_text("After\n")
    candidate = tmp_path / path
    candidate.parent.mkdir(parents=True, exist_ok=True)
    candidate.write_text("After\n")
    _git(tmp_path, "add", ".")
    _git(tmp_path, "commit", "-m", "mixed change")
    assert _classify(_ci()["jobs"], tmp_path, "pull_request", base) == expected


def test_docs_route_runs_its_real_checks_from_the_checkout():
    # Run the actual workflow-selected pytest arguments using the already
    # installed runner. No network/uv cache needed for the CI contract test.
    step = next(s for s in _ci()["jobs"]["changes"]["steps"]
                if s.get("name") == "Check documentation links, manifest and contributor guidance")
    assert step["if"] == "steps.classify.outputs.tier == 'docs'"
    command = shlex.split(step["run"])
    assert command[:2] == ["uvx", "pytest@9.0.3"]
    result = subprocess.run([sys.executable, "-m", "pytest", *command[2:]],
                            cwd=ROOT, capture_output=True, text=True, timeout=30)
    assert result.returncode == 0, result.stdout + result.stderr


def _git(repo, *args):
    return subprocess.check_output(["git", *args], cwd=repo, text=True).strip()


def _classify(jobs, repo, event, base):
    step = next(step for step in jobs["changes"]["steps"] if step.get("id") == "classify")
    output = repo / ".git" / "ci-output"
    output.write_text("")
    env = {**os.environ, "GITHUB_EVENT_NAME": event,
           "GITHUB_SHA": _git(repo, "rev-parse", "HEAD"),
           "PR_BASE": base, "PUSH_BASE": base, "GITHUB_OUTPUT": str(output)}
    subprocess.run(["bash", "-ec", step["run"]], cwd=repo, env=env, check=True, timeout=30)
    return dict(line.split("=", 1) for line in output.read_text().splitlines())["tier"]
