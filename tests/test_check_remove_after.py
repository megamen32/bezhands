import datetime
import os
import subprocess
import sys
from pathlib import Path

SCRIPT = Path(__file__).resolve().parents[1] / "scripts" / "check_remove_after.py"
sys.path.insert(0, str(SCRIPT.parent))
import check_remove_after as check  # noqa: E402

TODAY = datetime.date(2027, 3, 1)


def test_parse_date_accepts_only_a_full_iso_date():
    assert check.parse_date("2027-03-01") == TODAY
    assert [check.parse_date(text) for text in ("", "soon", "20270301", "2027-02-30")] == [None] * 4


def test_status_changes_the_day_after_the_date():
    dates = ("2027-02-28", "2027-03-01", "2027-03-15", "2027-03-16", "v2")
    assert [check.status(date, TODAY, 1279) for date in dates] == ["expired", "soon", "soon", "ok", "invalid"]


def test_status_fails_in_the_version_after_the_named_one():
    marks = ("1278", "1279", "1280", "0999", "12790")
    assert [check.status(mark, TODAY, 1279) for mark in marks] == ["expired", "soon", "ok", "invalid", "invalid"]


def test_findings_report_only_marks_that_need_attention():
    old, fresh = "a.rs:1:// REMOVE_AFTER(2027-01-01): old", "b.py:2:# REMOVE_AFTER(2028-01-01): new"
    assert check.findings([old, fresh, "c.py:3:nothing"], TODAY, 1279) == [("expired", old)]


def test_a_mark_without_a_closing_parenthesis_is_reported():
    lines = ["a.rs:1:// REMOVE_AFTER(2027-01-01: use New", "b.py:2:# REMOVE_AFTER(2028-01-01", "c.go:3:// REMOVE_AFTER(1290"]
    assert check.findings(lines, TODAY, 1279) == [("invalid", line) for line in lines]


def test_a_warning_alone_does_not_fail():
    assert not check.failed([("soon", "a")])
    assert check.failed([("soon", "a"), ("invalid", "b")])


def repository(path, version="1279"):
    env = {key: value for key, value in os.environ.items() if not key.startswith("GIT_")}

    def git(*args):
        subprocess.run(["git", "-c", "user.name=t", "-c", "user.email=t@example.invalid", *args],
                       cwd=path, check=True, env=env)

    def run(*args):
        return subprocess.run([sys.executable, str(SCRIPT), *args], cwd=path, capture_output=True,
                              text=True, env=env)
    git("init", "-q")
    (path / "VERSION").write_text(version + "\n")
    return git, run


def test_command_blocks_an_expired_mark_in_a_real_repository(tmp_path):
    git, run = repository(tmp_path)
    (tmp_path / "README.md").write_text("REMOVE_AFTER(2020-01-01): example\n")
    old = tmp_path / "old.go"
    for mark, code in (("2999-01-01", 0), ("2020-01-01", 1), ("1279", 0), ("1278", 1)):
        old.write_text(f"// REMOVE_AFTER({mark}): use New\n")
        git("add", ".")
        result = run()
        assert result.returncode == code, result.stdout
        assert ("expired: old.go:1:" in result.stdout) == bool(code)


def test_a_named_commit_is_checked_instead_of_the_working_tree(tmp_path):
    git, run = repository(tmp_path, "1280")
    (tmp_path / "old.go").write_text("// REMOVE_AFTER(1279): use New\n")
    git("add", ".")
    git("commit", "-qm", "old")
    (tmp_path / "old.go").write_text("clean\n")
    (tmp_path / "VERSION").write_text("1279\n")
    git("add", ".")
    assert [run().returncode, run("HEAD").returncode] == [0, 1]


def test_a_check_that_could_not_run_fails(tmp_path):
    git, run = repository(tmp_path)
    git("add", ".")
    result = run("no-such-commit")
    assert result.returncode == 1 and "were not checked" in result.stdout
