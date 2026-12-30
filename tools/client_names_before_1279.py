"""Names under which clients up to 1278 look for a release.

REMOVE_AFTER(1279): delete this file and its two callers. The packages have been
called bezhands-* since 1276, while the updater inside the client went on asking
for gptadmin-*, so no client could install anything newer than 1275. A client of
1279 asks for the present names. One of 1276 to 1278 finds 1279 only by these
copies, and it always goes through 1279, because versions are taken one by one.
"""
from __future__ import annotations

import os
from pathlib import Path

VERSION = 1279
CHECKSUMS = 'gptadmin-checksums.txt'
PACKAGES = {f'gptadmin-{platform}-{arch}-client.{extension}': f'bezhands-{platform}-{arch}-client.{extension}'
            for platform, extension in (('windows', 'zip'), ('macos', 'tar.gz'), ('ubuntu', 'tar.gz'), ('android', 'tar.gz'))
            for arch in ('x64', 'arm64')}


def names(version: int) -> set[str]:
    return {CHECKSUMS, *PACKAGES} if version == VERSION else set()


def write(release: Path, target: Path) -> list[Path]:
    """The same verified packages from `release`, in `target`, under the former names."""
    sums = {}
    for line in (release / 'bezhands-checksums.txt').read_text().splitlines():
        digest, name = line.split()
        sums[Path(name).name] = digest
    written = [target / CHECKSUMS]
    present = {former: name for former, name in PACKAGES.items() if (release / name).is_file()}
    written[0].write_text(''.join(f'{sums[name]}  {former}\n' for former, name in sorted(present.items())))
    for former, name in sorted(present.items()):
        copy = target / former
        copy.unlink(missing_ok=True)
        os.link(release / name, copy)
        written.append(copy)
    return written
