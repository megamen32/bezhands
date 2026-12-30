"""Clients of 1276 to 1278 find 1279 only by the former file names. REMOVE_AFTER(1279)"""
import hashlib

import pytest

from tools import client_names_before_1279 as former

# What the published 1278 client asks for, read from its requests.
ASKED_BY_1278 = {'gptadmin-checksums.txt'} | {
    f'gptadmin-{system}-{arch}-client.' + ('zip' if system == 'windows' else 'tar.gz')
    for system in ('ubuntu', 'macos', 'windows', 'android') for arch in ('x64', 'arm64')}


def test_only_1279_carries_the_former_names():
    assert former.names(1279) == ASKED_BY_1278
    assert former.names(1278) == former.names(1280) == set()


@pytest.fixture
def release(tmp_path):
    lines = []
    for name in sorted(former.PACKAGES.values()):
        (tmp_path / name).write_bytes(name.encode())
        lines.append(f'{hashlib.sha256(name.encode()).hexdigest()}  build/{name}')
    (tmp_path / 'bezhands-checksums.txt').write_text('\n'.join(lines) + '\n')
    return tmp_path


def test_copies_are_the_verified_packages(release):
    written = former.write(release, release)
    assert {path.name for path in written} == ASKED_BY_1278
    sums = dict(line.split()[::-1] for line in (release / 'gptadmin-checksums.txt').read_text().splitlines())
    assert set(sums) == ASKED_BY_1278 - {'gptadmin-checksums.txt'}
    for name, digest in sums.items():
        assert hashlib.sha256((release / name).read_bytes()).hexdigest() == digest
        assert (release / name).read_bytes().decode() == name.replace('gptadmin', 'bezhands')
    assert former.write(release, release) == written  # a repeated publication run finds them in place
