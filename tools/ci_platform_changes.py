#!/usr/bin/env python3
"""Report the platforms touched between a PR's base and its merge commit."""
import os
import re
import subprocess
import sys
from pathlib import PurePosixPath

PLATFORMS = {
    "windows": (re.compile(r"(?:^|[/_.-])(?:windows|win32|win)(?:$|[/_.-])"),
                {".ps1", ".nsi", ".nsh", ".bat", ".cmd"}),
    "darwin": (re.compile(r"(?:^|[/_.-])(?:darwin|macos|launchd)(?:$|[/_.-])"),
               {".plist", ".swift", ".entitlements", ".pkgproj"}),
}
TAG_LINE = re.compile(rb"^//(?:go:build| \+build)[ \t]+(.*)$", re.MULTILINE)
TAG_TOKEN = re.compile(rb"!?[ \t]*\b(?:windows|darwin)\b")


def path_platforms(path):
    suffix = PurePosixPath(path).suffix
    if suffix in {".md", ".rst", ".adoc"}:
        return set()
    return {platform for platform, (pattern, extensions) in PLATFORMS.items()
            if suffix in extensions or pattern.search(path)}


def source_platforms(source):
    header = re.split(rb"^package\s", source, maxsplit=1, flags=re.MULTILINE)[0]
    return {tag.strip().decode("ascii") for line in TAG_LINE.findall(header)
            for tag in TAG_TOKEN.findall(line) if not tag.startswith(b"!")}


def git(*args):
    return subprocess.check_output(["git", *args])


def collect(base, head):
    changed = set()
    # Disabling rename detection checks both the deleted and added paths.
    fields = git("diff", "--name-status", "-z", "--no-renames", base, head, "--").split(b"\0")
    for status, raw in zip(fields[0:-1:2], fields[1:-1:2]):
        path = os.fsdecode(raw)
        named = path_platforms(path)
        changed.update(named)
        if path.endswith(".go") and not named:
            if status != b"A":
                changed.update(source_platforms(git("show", f"{base}:{path}")))
            if status != b"D":
                changed.update(source_platforms(git("show", f"{head}:{path}")))
        if changed == PLATFORMS.keys():
            break
    return changed


if __name__ == "__main__":
    changed = collect(*sys.argv[1:])
    for platform in PLATFORMS:
        print(f"{platform}={'true' if platform in changed else 'false'}")
