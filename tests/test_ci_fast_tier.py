"""Black-box contract for Public Product CI routing.

Pushes to a release/<VERSION> integration branch and pull requests to it run
only the fast tier; main, tags, pull requests to main and manual runs always run
the full tier.
"""
import json
import os
import subprocess
from pathlib import Path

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
    standing = yaml.safe_load((WORKFLOWS / "integration-ci.yml").read_text())
    events = standing.get("on", standing.get(True))
    assert standing["name"] == "Standing integration CI"
    assert events["push"]["branches"] == ["integration"]
    assert events["pull_request"]["branches"] == ["main"]
    assert on["pull_request"]["branches"] == ["release/**"]
    assert "workflow_call" in on
    assert standing["permissions"] == {"contents": "read", "actions": "read"}
    product = standing["jobs"]["public-product"]
    assert product["uses"] == "./.github/workflows/public-ci.yml"
    assert "secrets" not in product
    assert "vars.INTEGRATION_CI != 'off'" in product["if"]
    assert "vars.INTEGRATION_CI == 'off'" in product["if"]
    assert "github.event.pull_request.head.repo.full_name != github.repository" in product["if"]
    assert standing["jobs"]["memory"]["uses"] == "./.github/workflows/node-memory.yml"
    assert "github.event_name == 'push'" in standing["jobs"]["memory"]["if"]
    assert not any(key.startswith("paths") for event in on.values() for key in event)
    assert ci["jobs"]["changes"]["if"] == "${{ " + FAST_EXPR + " }}"


def test_every_tier_condition_is_the_same_expression():
    # A second spelling of the tier would let one job run on the wrong tier.
    text = PUBLIC_CI.read_text()
    assert text.count("github.base_ref") == text.count(FAST_EXPR) > len(FAST_JOBS)
    assert text.count("startsWith(github.ref") == 0  # publishing lives in publish-dev-release.yml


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
