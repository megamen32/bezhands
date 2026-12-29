"""Black-box checks of the macOS system Client installer.

The installer runs on a Mac as root. Here it is sourced with its effects
replaced by recorders, so a wrong archive can be proven to stop it before
anything is installed.
"""
import hashlib
import re
import subprocess
from pathlib import Path

SCRIPT = Path(__file__).resolve().parents[1] / 'extras/os/macos/approval/install-client.sh'

STUBS = r'''
set -u
source "$SCRIPT"
calls="$WORK/calls"
: >"$calls"
preflight() { user=fixture; home="$WORK"; client_arch=arm64; }
fetch() { cp "$WORK/archive" "$2"; }
launchctl() { echo "launchctl $*" >>"$calls"; }
install() { echo "install $*" >>"$calls"; }
mkdir() { echo "mkdir $*" >>"$calls"; command mkdir "$@"; }
main --hub https://hub.example
'''


def run_installer(tmp_path, archive: bytes):
    (tmp_path / 'archive').write_bytes(archive)
    return subprocess.run(['bash', '-c', STUBS], env={'PATH': '/usr/bin:/bin', 'SCRIPT': str(SCRIPT), 'WORK': str(tmp_path),
                          'BEZHANDS_INSTALLER_SOURCE_ONLY': '1', 'TMPDIR': str(tmp_path)},
                          capture_output=True, text=True, timeout=60)


def test_wrong_sha256_stops_the_installer_before_anything_is_installed(tmp_path):
    result = run_installer(tmp_path, b'not the pinned release archive')
    assert result.returncode != 0, result
    assert 'SHA-256' in result.stderr, result.stderr
    calls = (tmp_path / 'calls').read_text()
    assert 'install' not in calls and 'launchctl' not in calls and 'mkdir' not in calls, calls


def test_sha256_check_accepts_only_the_exact_digest(tmp_path):
    archive = tmp_path / 'a.tgz'
    archive.write_bytes(b'archive')
    digest = hashlib.sha256(b'archive').hexdigest()
    check = 'source "$SCRIPT"; verify_sha256 "$1" "$2"'
    env = {'PATH': '/usr/bin:/bin', 'SCRIPT': str(SCRIPT), 'BEZHANDS_INSTALLER_SOURCE_ONLY': '1'}
    ok = subprocess.run(['bash', '-c', check, '-', str(archive), digest], env=env, capture_output=True, text=True)
    bad = subprocess.run(['bash', '-c', check, '-', str(archive), '0' * 64], env=env, capture_output=True, text=True)
    assert ok.returncode == 0, ok.stderr
    assert bad.returncode != 0


def test_archive_is_pinned_to_a_public_release_with_sha256():
    text = SCRIPT.read_text()
    assert re.search(r'^CLIENT_RELEASE=v\d+$', text, re.M)
    assert 'CLIENT_URL=https://github.com/megamen32/bezhands/releases/download\n' in text
    for arch in ('arm64', 'x64'):
        assert re.search(rf'^CLIENT_SHA256_{arch}=[0-9a-f]{{64}}$', text, re.M), arch
    assert 'LaunchDaemons' in text


def test_installer_refuses_a_hub_that_is_not_https(tmp_path):
    (tmp_path / 'archive').write_bytes(b'x')
    result = subprocess.run(['bash', '-c', STUBS.replace('https://hub.example', 'http://hub.example')],
                            env={'PATH': '/usr/bin:/bin', 'SCRIPT': str(SCRIPT), 'WORK': str(tmp_path), 'BEZHANDS_INSTALLER_SOURCE_ONLY': '1'},
                            capture_output=True, text=True, timeout=60)
    assert result.returncode != 0
    assert (tmp_path / 'calls').read_text() == ''
