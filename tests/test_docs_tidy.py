"""Documentation hygiene: links resolve, finished plans are gone."""
import json
import os
import re
import subprocess
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
SKIP_PARTS = {".git", "node_modules", "target", "vendor"}

REMOVED = [
    "docs/ROADMAP.md",
    "docs/ru/ROADMAP.md",
    "docs/cn/ROADMAP.md",
    "docs/PROJECT_PLAN.md",
    "docs/TOPOLOGY_ROADMAP.md",
    "docs/plans",
    "docs/superpowers",
]


def _markdown_files():
    tracked = subprocess.check_output(["git", "ls-files", "-z", "--", "*.md"], cwd=ROOT)
    paths = (Path(os.fsdecode(name)) for name in tracked.split(b"\0") if name)
    return [ROOT / path for path in paths if not SKIP_PARTS.intersection(path.parts)]


def _relative_links(text):
    text = re.sub(r"```.*?```", "", text, flags=re.S)
    text = re.sub(r"`[^`\n]*`", "", text)
    for match in re.finditer(r"\]\(([^)\s]+)\)", text):
        target = match.group(1).split("#")[0]
        if target and not re.match(r"[a-zA-Z][a-zA-Z0-9+.-]*:", target) and not target.startswith("<"):
            yield target


def test_relative_links_in_documents_resolve():
    broken = []
    for path in _markdown_files():
        for target in _relative_links(path.read_text(encoding="utf-8", errors="replace")):
            if not (path.parent / target).resolve().exists():
                broken.append(f"{path.relative_to(ROOT)} -> {target}")
    assert not broken, "\n".join(broken)


def test_finished_plans_are_removed():
    present = [name for name in REMOVED if (ROOT / name).exists()]
    assert not present


def test_docs_manifest_lists_only_existing_files():
    manifest = json.loads((ROOT / "scripts" / "docs-manifest.json").read_text(encoding="utf-8"))
    assert "ROADMAP.md" not in manifest
    assert [name for name in manifest if not (ROOT / "docs" / name).exists()] == []


def test_russian_getting_started_has_no_english_prompt_and_uses_hub_names():
    text = (ROOT / "docs" / "ru" / "GETTING_STARTED.md").read_text(encoding="utf-8")
    assert "Why is OpenChamber" not in text
    assert "Установите Server" not in text
