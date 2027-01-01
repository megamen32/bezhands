"""Black-box contract for Public Product CI routing.

Pushes to a release/<VERSION> integration branch and pull requests to it run
only the fast tier; main, tags, pull requests to main and manual runs always run
the full tier.
"""
import json
import os
import subprocess
from pathlib import Path

import pytest
import yaml

ROOT = Path(__file__).resolve().parents[1]
OVERLAY = ROOT / ".gitpublic/public/.github/workflows"
WORKFLOWS = OVERLAY if OVERLAY.is_dir() else ROOT / ".github/workflows"
PUBLIC_CI = WORKFLOWS / "public-ci.yml"
FAST_EXPR = "startsWith(github.base_ref || github.event_name == 'push' && github.ref_name, 'release/')"
FAST_ONLY = {"changes", "go-cross-compile-platforms"}
FAST_JOBS = {"new-source-size", "go-unit-tests-linux", "public-python", "go-cross-compile-platforms"}
MAC_JOBS = {"node-artifact", "macos-release-packages", "macos-build"}
WIN_JOBS = {"windows-shellmcp"}


def _ci():
    return yaml.safe_load(PUBLIC_CI.read_text())


def _gate(results, full_tier, route="fast", *, windows="false", darwin="false"):
    step = next(step for step in _ci()["jobs"]["ci-gate"]["steps"]
                if step.get("name") == "Require every public product gate of the selected tier")
    needs = {name: {"result": result} for name, result in results.items()}
    if needs.get("changes", {}).get("result") == "success":
        needs["changes"]["outputs"] = {"tier": route, "windows": windows, "darwin": darwin}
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
    full_ok = {**_all("success"), **dict.fromkeys(FAST_ONLY, "skipped")}
    cases = [
        (full_ok, "true", True),
        (_all("success"), "true", False),                          # no classifier on full
        ({**full_ok, "public-python": "skipped"}, "true", False),
        (_all("success"), "false", False),                         # fast tier must not run release jobs
        (fast_ok, "false", True),
        ({**fast_ok, "go-cross-compile-platforms": "failure"}, "false", False),
        ({**fast_ok, "go-cross-compile-platforms": "skipped"}, "false", False),
        ({**full_ok, "macos-build": "skipped"}, "true", False),
        ({**full_ok, "go-cross-compile-platforms": "success"}, "true", False),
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
    for windows, darwin in (("false", "true"), ("true", "false"), ("true", "true")):
        required = (WIN_JOBS if windows == "true" else set()) | (MAC_JOBS if darwin == "true" else set())
        routed = {**fast_ok, **dict.fromkeys(required, "success")}
        assert _gate(routed, "false", windows=windows, darwin=darwin)
        for job in MAC_JOBS | WIN_JOBS:
            wrong = "skipped" if job in required else "success"
            assert not _gate({**routed, job: wrong}, "false", windows=windows, darwin=darwin)
    assert not _gate(fast_ok, "false", windows="")
    assert not _gate(fast_ok, "false", darwin="unknown")
    docs = {**_all("skipped"), "changes": "success"}
    assert not _gate(docs, "false", "")
    assert not _gate({**docs, "changes": "failure"}, "false", "docs")
    assert not _gate({**docs, "public-python": "success"}, "false", "docs")
    assert not _gate({**docs, "go-cross-compile-platforms": "success"}, "false", "docs")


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


def test_fast_tier_cross_compiles_go_without_native_platform_runners():
    jobs = _ci()["jobs"]
    cross = jobs["go-cross-compile-platforms"]
    assert cross["runs-on"] == "ubuntu-latest"
    assert {(p["goos"], p["goarch"]) for p in cross["strategy"]["matrix"]["include"]} == {
        ("windows", "amd64"), ("darwin", "amd64"), ("darwin", "arm64"),
    }
    compile_step = next(step for step in cross["steps"] if "Compile Go modules" in step.get("name", ""))
    assert compile_step["env"] == {
        "GOOS": "${{ matrix.goos }}", "GOARCH": "${{ matrix.goarch }}", "CGO_ENABLED": "0",
    }
    assert "go build ./..." in compile_step["run"]
    assert "go test" not in compile_step["run"]
    assert jobs["macos-build"]["runs-on"] == "macos-26-intel"
    assert jobs["windows-shellmcp"]["runs-on"] == "windows-latest"
    assert jobs["macos-build"]["needs"] == ["macos-release-packages", "node-artifact"]
    for name, target in [("windows-shellmcp", "windows"), ("macos-release-packages", "darwin"),
                         ("node-artifact", "darwin")]:
        assert "!" + FAST_EXPR in jobs[name]["if"]
        assert f"changes.outputs.{target} == 'true'" in jobs[name]["if"]


@pytest.mark.parametrize(("before", "after", "event", "expected"), [
    ({}, {"go-hub/fix.go": "package hub", "docs/MACOS.md": "# Mac"}, "pull_request", (False, False)),
    ({}, {"go-hub/fix_windows_amd64.go": "package hub"}, "pull_request", (True, False)),
    ({}, {"deploy/windows-gui/setup.nsi": ""}, "pull_request", (True, False)),
    ({}, {"deploy/macos-gui/agent.plist": ""}, "pull_request", (False, True)),
    ({"go-hub/fix.go": "//go:build darwin\n\npackage hub"}, {}, "pull_request", (False, True)),
    ({"tools/fix_darwin.go": "package main"}, {"tools/fix_windows.go": "package main"},
     "pull_request", (True, True)),
    ({}, {"go-hub/other.go": "//go:build !windows && !darwin\n\npackage hub"},
     "pull_request", (False, False)),
    ({}, {"go-hub/fix_windows.go": "package hub"}, "push", (False, False)),
])
def test_native_routing_uses_the_pull_request_diff(tmp_path, before, after, event, expected):
    def git(*args):
        return subprocess.check_output(["git", "-C", str(tmp_path), *args], text=True).strip()

    def commit(files):
        git("rm", "-qrf", "--ignore-unmatch", ".")
        for path, content in files.items():
            dest = tmp_path / path
            dest.parent.mkdir(parents=True, exist_ok=True)
            dest.write_text(content)
        git("add", ".")
        git("-c", "user.name=CI", "-c", "user.email=ci@example.invalid",
            "commit", "-qm", "snapshot", "--allow-empty")
        return git("rev-parse", "HEAD")

    git("init", "-q")
    base, head = commit(before), commit(after)
    output = tmp_path / "outputs"
    step = next(step for step in _ci()["jobs"]["changes"]["steps"]
                if step.get("id") == "platforms")
    env = dict(os.environ, BASE=base, HEAD=head, EVENT=event, TIER="fast",
               GITHUB_OUTPUT=str(output), GITHUB_WORKSPACE=str(ROOT))
    subprocess.run(["bash", "-c", step["run"]], cwd=tmp_path, env=env,
                   check=True, capture_output=True, timeout=15)
    assert dict(line.split("=", 1) for line in output.read_text().splitlines()) == {
        key: str(flag).lower() for key, flag in zip(("windows", "darwin"), expected)
    }


def test_full_checks_survive_a_skipped_transitive_platform_classifier():
    jobs = _ci()["jobs"]
    for name in (
        "macos-build", "node-runtime-acceptance", "release-platform-android", "desktop-installers",
    ):
        job = jobs[name]
        # GitHub implicitly applies success(), including skipped ancestors.
        # Override it, but still refuse failed/skipped direct artifact producers.
        assert "!cancelled()" in job["if"], name
        needs = job["needs"]
        for upstream in ([needs] if isinstance(needs, str) else needs):
            assert f"needs.{upstream}.result == 'success'" in job["if"], name
