#!/usr/bin/env python3
"""Fail when a REMOVE_AFTER(1279) or REMOVE_AFTER(YYYY-MM-DD) mark has run out.

The mark sits in a comment next to replaced code and says what replaces it.
It names the last version, or the last day, that may still carry the code.
Without arguments the working tree is checked; a commit may be named instead.
"""
import datetime
import re
import subprocess
import sys

MARK = re.compile(r"REMOVE_AFTER\(([^)]*)(\)?)")
WARN_DAYS = 14
VERSION = re.compile(r"[1-9][0-9]{3}")
# Text about the mark is not a mark: documentation, this script and its test.
SKIP = [":!*.md", ":!*check_remove_after*"]


def parse_date(text):
    try:
        return datetime.date.fromisoformat(text) if len(text) == 10 else None
    except ValueError:
        return None


def status(text, today, version):
    """'invalid', 'expired', 'soon' or 'ok' for the text inside the mark."""
    if VERSION.fullmatch(text):
        last = int(text)
        return "expired" if version > last else "soon" if version == last else "ok"
    date = parse_date(text)
    if date is None:
        return "invalid"
    if date < today:
        return "expired"
    return "soon" if (date - today).days <= WARN_DAYS else "ok"


def findings(grep_lines, today, version):
    """(status, line) for every mark in `path:line:text` rows that needs attention."""
    found = [(status(text, today, version) if closed else "invalid", line)
             for line in grep_lines for text, closed in MARK.findall(line)]
    return [item for item in found if item[0] != "ok"]


def failed(found):
    return any(kind in ("expired", "invalid") for kind, _ in found)


def main():
    commit = sys.argv[1:2]
    grep = subprocess.run(["git", "grep", "-nIF", "REMOVE_AFTER(", *commit, "--", ".", *SKIP],
                          capture_output=True, encoding="utf-8", errors="replace")
    shown = subprocess.run(["git", "show", f"{commit[0] if commit else ''}:VERSION"],
                           capture_output=True, encoding="utf-8", errors="replace")
    if grep.returncode > 1 or not VERSION.fullmatch(shown.stdout.strip()):
        print(f"REMOVE_AFTER marks were not checked: {(grep.stderr + shown.stderr).strip() or 'bad VERSION'}")
        return 1
    today = datetime.datetime.now(datetime.timezone.utc).date()
    found = findings(grep.stdout.splitlines(), today, int(shown.stdout))
    for kind, line in found:
        print(f"{kind}: {line}")
    if not failed(found):
        return 0
    print("Remove the old code, or move its term and say why in the pull request.")
    return 1


if __name__ == "__main__":
    sys.exit(main())
