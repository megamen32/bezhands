"""Black-box contract for the two Public Product CI tiers.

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
FAST_JOBS = {"new-source-size", "go-unit-tests-linux", "go-cross-compile-platforms", "platform-change-detect", "public-python"}


def _ci():
    return yaml.safe_load(PUBLIC_CI.read_text())


def _gate(results, full_tier, go_changed=None):
    step = next(step for step in _ci()["jobs"]["ci-gate"]["steps"]
                if step.get("name") == "Require every public product gate of the selected tier")
    payload = {name: {"result": result} for name, result in results.items()}
    if go_changed is not None:
        payload["platform-change-detect"]["outputs"] = {"go_changed": go_changed}
    env = {"PATH": os.environ.get("PATH", "/usr/bin:/bin"), "FULL_TIER": full_tier,
           "RESULTS": json.dumps(payload)}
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
    assert text.count("startsWith(github.ref") == 0  # publishing lives in publish-dev-release.yml


def test_every_release_only_job_is_skipped_on_the_fast_tier():
    jobs = _ci()["jobs"]
    roots = {name for name, job in jobs.items() if not job.get("needs")} - FAST_JOBS
    for name in roots:
        assert jobs[name]["if"] == "${{ !" + FAST_EXPR + " }}", name
    for name in FAST_JOBS - {"go-cross-compile-platforms"}:
        assert FAST_EXPR not in str(jobs[name].get("if", "")), name
    assert jobs["go-cross-compile-platforms"]["if"] == "${{ " + FAST_EXPR + " }}"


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
        ({**fast_ok, **dict.fromkeys({"node-artifact", "macos-release-packages", "macos-build", "windows-shellmcp"}, "success")}, "false", True),
    ]
    for results, tier, accepted in cases:
        changed = "true" if results.get("macos-build") == "success" else None
        assert _gate(results, tier, changed) is accepted, (tier, results)


def test_fast_tier_cross_compiles_go_without_native_platform_runners():
    jobs = _ci()["jobs"]
    cross = jobs["go-cross-compile-platforms"]
    assert cross["runs-on"] == "ubuntu-latest"
    assert cross["strategy"]["matrix"]["goos"] == ["windows", "darwin"]
    compile_step = next(step for step in cross["steps"] if "Compile every Go module" in step.get("name", ""))
    assert "go build ./..." in compile_step["run"]
    assert "go test" not in compile_step["run"]
    assert jobs["macos-build"]["runs-on"] == "macos-26-intel"
    assert jobs["windows-shellmcp"]["runs-on"] == "windows-latest"
    assert "platform-change-detect.outputs.go_changed == 'true'" in jobs["macos-build"]["if"]
    assert "platform-change-detect.outputs.go_changed == 'true'" in jobs["windows-shellmcp"]["if"]


def test_platform_native_checks_stay_mandatory_on_full_tier():
    jobs = _ci()["jobs"]
    for name in ("macos-build", "windows-shellmcp"):
        assert "!" + FAST_EXPR in jobs[name]["if"]
