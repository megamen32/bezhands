"""Black-box contract for the two Public Product CI tiers."""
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
FAST_ONLY = {"go-cross-compile-platforms", "platform-change-detect"}
FAST_JOBS = {"new-source-size", "go-unit-tests-linux", "public-python"} | FAST_ONLY
MAC_JOBS = {"node-artifact", "macos-release-packages", "macos-build"}
WIN_JOBS = {"windows-shellmcp"}


def _ci():
    return yaml.safe_load(PUBLIC_CI.read_text())


def _gate(results, full_tier, platforms=None):
    step = next(step for step in _ci()["jobs"]["ci-gate"]["steps"]
                if step.get("name") == "Require every public product gate of the selected tier")
    payload = {name: {"result": result} for name, result in results.items()}
    if platforms is not None:
        payload["platform-change-detect"]["outputs"] = platforms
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
    assert "workflow_dispatch" in on


def test_every_tier_condition_is_the_same_expression():
    # A second spelling of the tier would let one job run on the wrong tier.
    text = PUBLIC_CI.read_text()
    assert text.count("github.base_ref") == text.count(FAST_EXPR) > len(FAST_JOBS)
    assert text.count("startsWith(github.ref") == 0  # publishing lives in publish-dev-release.yml


def test_every_release_only_root_is_skipped_on_the_fast_tier():
    jobs = _ci()["jobs"]
    roots = {name for name, job in jobs.items() if not job.get("needs")} - FAST_JOBS
    for name in roots:
        assert jobs[name]["if"] == "${{ !" + FAST_EXPR + " }}", name
    for name in FAST_JOBS - FAST_ONLY:
        assert FAST_EXPR not in str(jobs[name].get("if", "")), name
    for name in FAST_ONLY:
        assert jobs[name]["if"] == "${{ " + FAST_EXPR + " }}"


def test_gate_table():
    full_ok = {**_all("success"), **dict.fromkeys(FAST_ONLY, "skipped")}
    assert _gate(full_ok, "true")
    assert not _gate(full_ok, "")
    assert not _gate({**full_ok, "macos-build": "skipped"}, "true")
    assert not _gate({**full_ok, "windows-shellmcp": "skipped"}, "true")
    assert not _gate({**full_ok, "go-cross-compile-platforms": "success"}, "true")

    for native, windows, darwin in [
        (set(), "false", "false"),
        (WIN_JOBS, "true", "false"),
        (MAC_JOBS, "false", "true"),
        (MAC_JOBS | WIN_JOBS, "true", "true"),
    ]:
        outputs = {"windows": windows, "darwin": darwin}
        needed = FAST_JOBS | native
        fast_ok = {**_all("skipped"), **dict.fromkeys(needed, "success")}
        assert _gate(fast_ok, "false", outputs)
        assert not _gate(fast_ok, "false")
        assert not _gate(fast_ok, "false", {**outputs, "windows": "unknown"})
        for name, status in (
            ("public-python", "failure"), ("go-unit-tests-linux", "skipped"),
            ("go-cross-compile-platforms", "failure"), ("go-cross-compile-platforms", "skipped"),
            ("node-artifact", "failure"), ("node-artifact", "cancelled"),
            ("platform-change-detect", "failure"),
            ("windows-shellmcp", "skipped" if windows == "true" else "success"),
            ("macos-build", "skipped" if darwin == "true" else "success"),
        ):
            assert not _gate({**fast_ok, name: status}, "false", outputs), name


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
        assert f"platform-change-detect.outputs.{target} == 'true'" in jobs[name]["if"]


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
    step = next(step for step in _ci()["jobs"]["platform-change-detect"]["steps"]
                if step.get("id") == "diff")
    env = dict(os.environ, BASE=base, HEAD=head, EVENT=event,
               GITHUB_OUTPUT=str(output), GITHUB_WORKSPACE=str(ROOT))
    subprocess.run(["bash", "-c", step["run"]], cwd=tmp_path, env=env,
                   check=True, capture_output=True, timeout=15)
    assert dict(line.split("=", 1) for line in output.read_text().splitlines()) == {
        key: str(flag).lower() for key, flag in zip(("windows", "darwin"), expected)
    }
