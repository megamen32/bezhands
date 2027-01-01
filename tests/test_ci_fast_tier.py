"""Black-box contract for the two Public Product CI tiers.

Pushes to a release/<VERSION> integration branch and pull requests to it run
only the fast tier; main, tags, admitted PRs to main, standing batches and
manual runs run the full tier.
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


def _gate(results, full_tier):
    step = next(step for step in _ci()["jobs"]["ci-gate"]["steps"]
                if step.get("name") == "Require every public product gate of the selected tier")
    env = {"PATH": os.environ.get("PATH", "/usr/bin:/bin"), "FULL_TIER": full_tier,
           "RESULTS": json.dumps({name: {"result": result} for name, result in results.items()})}
    return subprocess.run(["bash", "-c", step["run"]], env=env, capture_output=True, timeout=30).returncode == 0


def _all(result):
    return dict.fromkeys(set(_ci()["jobs"]["ci-gate"]["needs"]), result)


def test_release_branches_trigger_ci_and_main_stays_full():
    ci = _ci()
    on = ci.get("on", ci.get(True))
    assert on["push"]["branches"] == ["main", "release/**"]
    assert on["pull_request"]["branches"] == ["main", "release/**"]


def test_every_tier_condition_is_the_same_expression():
    # A second spelling of the tier would let one job run on the wrong tier.
    text = PUBLIC_CI.read_text()
    assert text.count("github.base_ref") == text.count(FAST_EXPR) > len(FAST_JOBS)
    assert text.count("startsWith(github.ref") == 1  # the dev channel publisher


def test_every_release_only_job_is_skipped_on_the_fast_tier():
    jobs = _ci()["jobs"]
    roots = {name for name, job in jobs.items() if not job.get("needs")} - FAST_JOBS
    for name in roots:
        assert jobs[name]["if"].endswith("&& !" + FAST_EXPR + " }}"), name
    for name in FAST_JOBS:
        assert FAST_EXPR not in str(jobs[name].get("if", "")), name


def test_gate_table():
    fast_ok = {**_all("skipped"), **dict.fromkeys(FAST_JOBS, "success")}
    cases = [
        (_all("success"), "true", True),
        (_all("success"), "false", False),                         # fast tier must not run release jobs
        (fast_ok, "false", True),
        (fast_ok, "true", False),                                  # full tier never accepts skips
        ({**fast_ok, "public-python": "failure"}, "false", False),
        ({**fast_ok, "go-unit-tests-linux": "skipped"}, "false", False),
        ({**fast_ok, "node-artifact": "failure"}, "false", False),
        ({**fast_ok, "node-artifact": "cancelled"}, "false", False),
        (_all("success"), "", False),                              # unknown tier fails closed
    ]
    for results, tier, accepted in cases:
        assert _gate(results, tier) is accepted, (tier, results)


def test_standing_integration_reuses_the_product_and_memory_checks():
    standing = yaml.safe_load((WORKFLOWS / "integration-ci.yml").read_text())
    assert standing["name"] == "Standing integration CI"
    assert standing.get("on", standing.get(True)) == {"push": {"branches": ["integration"]}}
    assert standing["concurrency"]["cancel-in-progress"] is False
    jobs = standing["jobs"]
    assert {job["uses"] for job in jobs.values()} == {
        "./.github/workflows/public-ci.yml", "./.github/workflows/node-memory.yml"
    }
    assert all("secrets" not in job for job in jobs.values())

    for filename in ("public-ci.yml", "node-memory.yml"):
        workflow = yaml.safe_load((WORKFLOWS / filename).read_text())
        assert "workflow_call" in workflow.get("on", workflow.get(True))
        for name, job in workflow["jobs"].items():
            condition = job.get("if", "")
            if not job.get("needs") or name in {"new-source-size", "go-unit-tests-linux", "ci-gate"}:
                assert "vars.INTEGRATION_CI == 'off'" in condition, (filename, name)
                assert "github.event.pull_request.head.repo.full_name != github.repository" in condition
            if "write" in job.get("permissions", {}).values():
                assert "github.workflow == 'Public Product CI'" in condition
                assert "github.event_name == 'workflow_dispatch'" in condition
                assert "startsWith(github.ref, 'refs/heads/release/')" in condition
