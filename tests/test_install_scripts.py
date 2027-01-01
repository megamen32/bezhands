"""Static smoke tests for install scripts.

Validates that install scripts exist, have correct shebangs, and reference
the expected download URLs — without actually executing them.
"""

import fcntl
import io
import os
import platform
import pty
import re
import runpy
import shutil
import struct
import subprocess
import sys
import tarfile
import termios
from pathlib import Path
import pytest

ROOT = Path(__file__).resolve().parent.parent
DEPLOY = ROOT / "deploy"
EXPECTED_URL_FRAGMENT = "github.com/megamen32/bezhands"
PUBLIC = 'https://github.com/megamen32/bezhands/releases'

# Shared by the isolated curl executables; no imports from the installer.
FULL_RELEASE = '''#!/usr/bin/env python3
import os, sys, hashlib, json
from pathlib import Path
bundles = [f'bezhands-{platform}-{arch}-{edition}.{ext}'
           for platform, ext in [('windows','zip'), ('ubuntu','tar.gz'), ('macos','tar.gz'), ('android','tar.gz')]
           for arch in ('arm64','x64') for edition in ('full','client')]
nodes = [f'bezhands-full-{platform}-{arch}.tar.gz' for platform in ('linux','darwin') for arch in ('arm64','amd64')]
files = bundles + nodes + [n + '.sha256' for n in nodes] + [
    'bezhands-checksums.txt', 'bezhands-desktop-installers.json', 'bezhands-setup.exe',
    'bezhands-setup.exe.build.json', 'bezhands-setup.exe.sha256', 'bezhands-release-matrix.json']
def release(version, brand='Bez Hands'):
    return dict(tag_name=f'v{version}', name=f'{brand} v{version}', draft=False, prerelease=False,
                assets=[dict(name=name, state='uploaded', size=10) for name in files])
def full_matrix(version, data):
    digest = hashlib.sha256(data).hexdigest()
    return dict(schema='gptadmin.release-matrix/v2', build_version=version, git_commit='a'*40,
                artifacts=[dict(file=name, sha256=digest, size=len(data)) for name in bundles],
                node_artifacts=[dict(file=name, sha256=digest) for name in nodes])
def feed_page(url, tag):
    if url.endswith('/releases/tag/' + tag):
        return f'<include-fragment src="/releases/expanded_assets/{tag}">'
    if url.endswith('/releases/expanded_assets/' + tag):
        return ''.join(f'<a href="/releases/download/{tag}/{name}">' for name in files)
'''

# The native Linux path: the role bundle carries bin/bezhands. The curl stub
# stands in for the release pages, the release matrix and the package itself;
# it runs on the real interpreter while a decoy python3 sits first on PATH.
NATIVE_RELEASE = f'''#!{sys.executable}
import hashlib, json, os, sys
from pathlib import Path
bundles = [f'bezhands-{{platform}}-{{arch}}-{{edition}}.{{ext}}'
           for platform, ext in [('windows','zip'), ('ubuntu','tar.gz'), ('macos','tar.gz'), ('android','tar.gz')]
           for arch in ('arm64','x64') for edition in ('full','client')]
nodes = [f'bezhands-full-{{platform}}-{{arch}}.tar.gz' for platform in ('linux','darwin') for arch in ('arm64','amd64')]
files = bundles + nodes + [n + '.sha256' for n in nodes] + [
    'bezhands-checksums.txt', 'bezhands-desktop-installers.json', 'bezhands-setup.exe',
    'bezhands-setup.exe.build.json', 'bezhands-setup.exe.sha256', 'bezhands-release-matrix.json']
data = Path(os.environ['ARCHIVE']).read_bytes()
digest = '0' * 64 if os.environ.get('CORRUPT') else hashlib.sha256(data).hexdigest()
url = next(x for x in sys.argv[1:] if x.startswith(('https://', 'file://')))
with open(os.environ['REQUESTS'], 'a') as f: f.write(url + '\\n')
if 'raw.githubusercontent.com' in url or 'api.github.com' in url: sys.exit(22)
if url.startswith('file://'):
    body = Path(url[7:]).read_bytes()
elif url.endswith('/releases.atom'):
    entries = ''.join(f'<entry><id>tag:github.com,2008:Repository/1/{{tag}}</id><title>BezHands {{tag}}</title></entry>'
                      for tag in os.environ['PUBLISHED'].split())
    body = ('<feed xmlns="http://www.w3.org/2005/Atom">' + entries + '</feed>').encode()
elif '/releases/tag/' in url or '/releases/expanded_assets/' in url:
    tag = url.rsplit('/', 1)[1]
    if '/releases/tag/' in url:
        body = f'<include-fragment src="/releases/expanded_assets/{{tag}}">'.encode()
    else:
        body = ''.join(f'<a href="/releases/download/{{tag}}/{{name}}">' for name in files).encode()
elif url.endswith('/bezhands-release-matrix.json'):
    version = int(os.environ.get('MATRIX_VERSION', os.environ['PUBLISHED'].split()[0].lstrip('v')))
    body = json.dumps(dict(schema='gptadmin.release-matrix/v2', build_version=version, git_commit='a'*40,
                           artifacts=[dict(file=name, sha256=digest, size=len(data)) for name in bundles],
                           node_artifacts=[dict(file=name, sha256=digest) for name in nodes]), indent=2).encode()
elif url.endswith(('-full.tar.gz', '-client.tar.gz')):
    body = data
else: sys.exit(22)
if '-o' in sys.argv:
    Path(sys.argv[sys.argv.index('-o') + 1]).write_bytes(body)
else:
    sys.stdout.buffer.write(body)
'''


@pytest.fixture(autouse=True)
def _hermetic_managed_node_default(monkeypatch, tmp_path):
    """A real /opt/gptadmin-node install on the test host must not flip installer tests into managed routing."""
    monkeypatch.setenv('LANG', 'en_US.UTF-8')
    monkeypatch.delenv('LC_ALL', raising=False)
    monkeypatch.delenv('LC_MESSAGES', raising=False)
    monkeypatch.setenv('GPTADMIN_NODE_BIN', str(tmp_path / 'no-managed-node-here'))


# The code of the stand-in for the native bezhands: x86-64 Linux assembly that prints its
# arguments separated by single spaces, then a newline, and exits 0 (as --64):
#   mov edi,1; mov ebx,1; 1: mov rsi,[rsp+rbx*8+8]; test rsi,rsi; jz 3f    # stdout; i = 1; argv[i]
#   mov rdx,rsi; 2: cmp byte [rdx],0; je 4f; inc rdx; jmp 2b                # the end of the string
#   4: sub rdx,rsi; mov eax,1; syscall                                       # write(1, argv[i], length)
#   inc rbx; cmp rbx,[rsp]; je 3f                                            # that was the last argument
#   mov byte [rsp-8],' '; lea rsi,[rsp-8]; mov edx,1; mov eax,1; syscall; jmp 1b
#   3: mov byte [rsp-8],'\n'; lea rsi,[rsp-8]; mov edx,1; mov eax,1; syscall
#   mov eax,60; xor edi,edi; syscall                                         # exit(0)
STANDIN_CODE = bytes.fromhex(
    'bf01000000bb01000000488b74dc084885f67438'
    '4889f2803a00740548ffc2ebf6'
    '4829f2b8010000000f05'
    '48ffc3483b1c247418'
    'c64424f820488d7424f8ba01000000b8010000000f05ebbe'
    'c64424f80a488d7424f8ba01000000b8010000000f05'
    'b83c00000031ff0f05')


def _elf_cli():
    """A static x86-64 ELF that prints its arguments stands in for the native bezhands.

    Copying /usr/bin/echo no longer works: Ubuntu 26.04 (the CI image) routes it to a multi-call
    coreutils dispatcher that refuses to run under another name.
    """
    if sys.platform != 'linux' or platform.machine() != 'x86_64':
        pytest.skip('the stand-in for the native CLI is an x86-64 Linux program')
    base, code_at = 0x400000, 64 + 56  # the ELF header and one program header precede the code
    size = code_at + len(STANDIN_CODE)
    elf = struct.pack('<16sHHIQQQIHHHHHH', b'\x7fELF\x02\x01\x01' + b'\0' * 9, 2, 0x3e, 1, base + code_at, 64, 0, 0, 64, 56, 1, 64, 0, 0)
    load = struct.pack('<IIQQQQQQ', 1, 5, 0, base, base, size, size, 0x1000)  # PT_LOAD, read and execute
    return elf + load + STANDIN_CODE


def _native_fixture(tmp_path, archive_members=None, with_native=True, **overrides):
    """Isolated release pages, a decoy python3 and the real installer on the native Linux path."""
    tools = tmp_path / 'tools'
    tools.mkdir(parents=True)
    for name, body in (('curl', NATIVE_RELEASE),
                       ('uname', '#!/bin/sh\n[ "$1" = -s ] && echo Linux || echo x86_64\n'),
                       ('python3', '#!/bin/sh\necho called >> "$PYTHON_CALLED"\nexit 99\n')):
        tool = tools / name
        tool.write_text(body)
        tool.chmod(0o755)
    elf = _elf_cli()
    archive = tmp_path / 'bundle.tar.gz'
    members = {'./bin/bezhands': elf} if with_native else {}
    with tarfile.open(archive, 'w:gz') as tar:
        for name, data in {**members, **(archive_members or {})}.items():
            info = tarfile.TarInfo(name)
            info.size, info.mode = len(data), 0o755
            tar.addfile(info, io.BytesIO(data))
    env = dict(os.environ, PATH=f'{tools}:/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin', HOME=str(tmp_path),
               GPTADMIN_USER_HOME=str(tmp_path), GPTADMIN_HOME=str(tmp_path / 'home'),
               GPTADMIN_CONFIG_DIR=str(tmp_path / 'config'), GPTADMIN_INSTALL_MODE='user',
               GPTADMIN_DOWNLOAD_QUIET='1', PUBLISHED='v1247', ARCHIVE=str(archive),
               REQUESTS=str(tmp_path / 'requests'), PYTHON_CALLED=str(tmp_path / 'python3-was-called'))
    for name in ('RELEASES_URL', 'CLI_URL', 'PKG_ALL_URL', 'PKG_HUB_URL', 'PKG_SHELLMCP_URL', 'GPTADMIN_CLI_PATH',
                 'GPTADMIN_INSTALL_ROLE', 'GPTADMIN_INSTALL_SILENT', 'GPTADMIN_SETUP_HUB_URL', 'GPTADMIN_INSTALL_ACTION'):
        env.pop(name, None)
    env.update(overrides)
    return env, elf


def _install(env, **kwargs):
    kwargs.setdefault('stdin', subprocess.DEVNULL)  # never a terminal
    result = subprocess.run(['bash', str(DEPLOY / 'install.sh')], env=env, capture_output=True, text=True, **kwargs)
    return result, result.stdout + result.stderr


def _requests(tmp_path):
    path = tmp_path / 'requests'
    return path.read_text().splitlines() if path.exists() else []


def _cli(tmp_path):
    return tmp_path / '.local/bin/bezhands'


def _on_a_terminal(env, answer):
    """Run the installer with a real controlling terminal that already holds the answer."""
    master, slave = pty.openpty()
    os.write(master, answer.encode())

    def acquire_terminal():
        os.setsid()
        fcntl.ioctl(0, termios.TIOCSCTTY, 0)

    try:
        result = subprocess.run(['bash', str(DEPLOY / 'install.sh')], env=env, stdin=slave, stdout=subprocess.PIPE,
                                stderr=subprocess.STDOUT, text=True, preexec_fn=acquire_terminal, timeout=120)
        os.close(slave)
        shown = b''
        try:
            while chunk := os.read(master, 4096):
                shown += chunk
        except OSError:
            pass
    finally:
        os.close(master)
    return result, result.stdout + shown.decode(errors='replace')


@pytest.mark.skipif(sys.platform != 'linux', reason='a controlling terminal is Linux-only')
@pytest.mark.parametrize(('answer', 'role'), [('1\n', 'node'), ('2\n', 'executor'), ('client\n', 'executor')])
@pytest.mark.parametrize(('lang', 'prompt', 'client'), [
    ('en_US.UTF-8', 'What would you like to install?', '2) client'),
    ('ru_RU.UTF-8', 'Что установить?', '2) клиент'),
])
def test_fresh_install_asks_the_role_before_any_download(tmp_path, answer, role, lang, prompt, client):
    env, elf = _native_fixture(tmp_path, LANG=lang)
    result, out = _on_a_terminal(env, answer)
    assert prompt in out and '1) full' in out and client in out
    assert bool(re.search(r'[А-Яа-яЁё]', out)) == lang.startswith('ru')
    assert result.returncode == 0, out
    assert _requests(tmp_path)[0].endswith('/releases.atom')
    assert _cli(tmp_path).read_bytes() == elf
    assert f'--user setup --role {role} --pkg-' in out and '--silent' not in out
    assert not (tmp_path / 'python3-was-called').exists()


@pytest.mark.skipif(sys.platform != 'linux', reason='a controlling terminal is Linux-only')
@pytest.mark.parametrize('answer', ['\n', 'q\n', '3\n'])
def test_cancelling_the_role_question_downloads_nothing(tmp_path, answer):
    env, _ = _native_fixture(tmp_path)
    result, out = _on_a_terminal(env, answer)
    assert result.returncode == 2 and 'No changes were made.' in out, out
    assert _requests(tmp_path) == [] and not _cli(tmp_path).exists() and not (tmp_path / 'config').exists()


@pytest.mark.skipif(sys.platform != 'linux', reason='a controlling terminal is Linux-only')
@pytest.mark.parametrize(('answer', 'action'), [('\n', 'update'), ('2\n', 'setup')])
def test_existing_install_asks_update_or_setup_and_never_the_role_again(tmp_path, answer, action):
    env, _ = _native_fixture(tmp_path)
    (tmp_path / 'config').mkdir()
    (tmp_path / 'config/gptadmin.env').write_text('GPTADMIN_INSTALL_ROLE=full\n')
    result, out = _on_a_terminal(env, answer)
    assert 'Update the existing installation' in out and 'What would you like to install?' not in out, out
    assert result.returncode == 0, out
    last = result.stdout.strip().splitlines()[-1]
    assert last.startswith(f'--user {action} ') and last.endswith('bezhands-ubuntu-x64-full.tar.gz'), last
    assert ('--role node --pkg-all' in last) is (action == 'setup'), last


@pytest.mark.skipif(sys.platform != 'linux', reason='setsid is Linux-only')
def test_fresh_install_without_a_terminal_refuses_to_pick_a_role(tmp_path):
    env, _ = _native_fixture(tmp_path)
    result, out = _install(env, stdin=subprocess.DEVNULL, start_new_session=True)
    assert result.returncode == 2, out
    assert 'Set GPTADMIN_INSTALL_ROLE=full' in result.stderr
    assert _requests(tmp_path) == [] and not _cli(tmp_path).exists()


@pytest.mark.skipif(sys.platform != 'linux', reason='setsid is Linux-only')
@pytest.mark.parametrize('silent_env', [False, True])
def test_install_without_tty_and_with_a_role_falls_back_to_silent_setup(tmp_path, silent_env):
    """Docker/cloud-init/agent shells have no controlling terminal: a given role installs silently."""
    env, _ = _native_fixture(tmp_path, GPTADMIN_INSTALL_ROLE='executor', GPTADMIN_SETUP_HUB_URL='https://fixture.example')
    if silent_env:
        env['GPTADMIN_INSTALL_SILENT'] = '1'
    result, out = _install(env, stdin=subprocess.DEVNULL, start_new_session=True)
    assert result.returncode == 0, out
    assert '--user setup --role executor --silent --pkg-shellmcp' in result.stdout
    assert ('No terminal is available. Installing without prompts' in out) is not silent_env
    assert not (tmp_path / 'python3-was-called').exists()


def test_existing_install_updates_with_its_saved_role(tmp_path):
    env, elf = _native_fixture(tmp_path)
    (tmp_path / 'config').mkdir()
    (tmp_path / 'config/gptadmin.env').write_text('GPTADMIN_INSTALL_ROLE=client\nHUB_URL=https://hub.example\n')
    result, out = _install(env, stdin=subprocess.DEVNULL, start_new_session=True)
    assert result.returncode == 0, out
    assert '--user update --pkg-shellmcp' in result.stdout and '--role' not in result.stdout
    assert _requests(tmp_path)[-1].endswith('/v1247/bezhands-ubuntu-x64-client.tar.gz')
    assert _cli(tmp_path).read_bytes() == elf
    assert not (tmp_path / 'python3-was-called').exists()


@pytest.mark.parametrize(('role', 'bundle', 'flag'), [
    ('client', 'bezhands-ubuntu-x64-client.tar.gz', '--pkg-shellmcp'),
    ('full', 'bezhands-ubuntu-x64-full.tar.gz', '--pkg-all')])
def test_native_cli_update_hands_a_mirror_to_the_cli_without_downloading(tmp_path, role, bundle, flag):
    env, elf = _native_fixture(tmp_path, RELEASES_URL='https://mirror.example/v9')
    (tmp_path / 'config').mkdir()
    (tmp_path / 'config/gptadmin.env').write_text(f'GPTADMIN_INSTALL_ROLE={role}\n')
    _cli(tmp_path).parent.mkdir(parents=True)
    _cli(tmp_path).write_bytes(elf)
    _cli(tmp_path).chmod(0o755)
    result, out = _install(env)
    assert result.returncode == 0, out
    assert result.stdout.strip() == f'--user update {flag} https://mirror.example/v9/{bundle}', out
    assert _requests(tmp_path) == []


@pytest.mark.parametrize(('role', 'package_var', 'bundle', 'flag'), [
    ('executor', 'PKG_SHELLMCP_URL', 'bezhands-ubuntu-x64-client.tar.gz', '--pkg-shellmcp'),
    ('node', 'PKG_HUB_URL', 'bezhands-ubuntu-x64-full.tar.gz', '--pkg-all')])
def test_role_bundle_from_a_mirror_needs_no_release_feed(tmp_path, role, package_var, bundle, flag):
    env, elf = _native_fixture(tmp_path, GPTADMIN_INSTALL_ROLE=role, GPTADMIN_SETUP_HUB_URL='https://example.invalid',
                               **{package_var: f'https://mirror.example/{bundle}'})
    result, out = _install(env)
    assert result.returncode == 0, out
    assert _requests(tmp_path) == [f'https://mirror.example/bezhands-release-matrix.json', f'https://mirror.example/{bundle}']
    assert _cli(tmp_path).read_bytes() == elf and not (tmp_path / '.local/bin/gptadmin').exists()
    assert f'--user setup --role {role} --silent {flag}' in result.stdout and result.stdout.rstrip().endswith(bundle)


def test_bootstrap_selects_the_highest_release_tag_and_then_runs_the_installed_cli(tmp_path):
    env, elf = _native_fixture(tmp_path, GPTADMIN_INSTALL_ROLE='full', PUBLISHED='v1247 v1248 node-v1188-bf482efe9972')
    result, out = _install(env)
    assert result.returncode == 0, out
    pinned = PUBLIC + '/download/v1248'
    assert _requests(tmp_path) == [PUBLIC + '.atom', PUBLIC + '/tag/v1248', PUBLIC + '/expanded_assets/v1248',
                                   pinned + '/bezhands-release-matrix.json', pinned + '/bezhands-ubuntu-x64-full.tar.gz']
    assert _cli(tmp_path).read_bytes() == elf
    assert '--user setup --role node --silent --pkg-all' in result.stdout
    os.unlink(tmp_path / 'requests')
    result, out = _install(env)
    assert result.returncode == 0, out
    assert _requests(tmp_path) == [] and result.stdout.strip().endswith('--user setup --role node --silent')


def test_pinned_release_url_skips_the_feed(tmp_path):
    env, _ = _native_fixture(tmp_path, GPTADMIN_INSTALL_ROLE='client', RELEASES_URL=PUBLIC + '/download/v1247')
    result, out = _install(env)
    assert result.returncode == 0, out
    assert _requests(tmp_path) == [PUBLIC + '/download/v1247/bezhands-release-matrix.json',
                                   PUBLIC + '/download/v1247/bezhands-ubuntu-x64-client.tar.gz']
    assert '--role executor --silent --pkg-shellmcp' in result.stdout


def test_bootstrap_refuses_an_unverified_bundle_and_keeps_the_cli(tmp_path):
    env, _ = _native_fixture(tmp_path, GPTADMIN_INSTALL_ROLE='client', CORRUPT='1')
    entry = _cli(tmp_path)
    entry.parent.mkdir(parents=True)
    entry.write_text('#!/usr/bin/env python3\n')
    result, out = _install(env)
    assert result.returncode != 0 and 'sha256 mismatch' in result.stderr, out
    assert entry.read_text() == '#!/usr/bin/env python3\n'
    assert not list(entry.parent.glob('bezhands.new.*'))


def test_bundle_without_the_native_cli_is_refused(tmp_path):
    env, _ = _native_fixture(tmp_path, GPTADMIN_INSTALL_ROLE='client',
                             archive_members={'./bin/bezhands': b'#!/usr/bin/env python3\n', './cli/gptadmin.py': b''})
    result, out = _install(env)
    assert result.returncode != 0 and 'has no native bezhands' in result.stderr, out
    assert not _cli(tmp_path).exists() and not (tmp_path / 'python3-was-called').exists()


def test_older_bundle_without_the_native_program_is_refused(tmp_path):
    """A release that predates the native program is refused; nothing falls back to Python."""
    env, _ = _native_fixture(tmp_path, GPTADMIN_INSTALL_ROLE='client', with_native=False,
                             archive_members={'./bin/shellmcp': b'#!/bin/sh\n', './cli/gptadmin.py': b'#!/usr/bin/env python3\n'})
    result, out = _install(env)
    assert result.returncode != 0 and 'carries no native bezhands' in out, out
    assert not (tmp_path / 'python3-was-called').exists() and not _cli(tmp_path).exists()


def test_explicit_cli_url_keeps_the_python_installer(tmp_path):
    env, _ = _native_fixture(tmp_path, GPTADMIN_INSTALL_ROLE='client', CLI_URL='file:///nowhere/gptadmin.py')
    result, out = _install(env)
    assert (tmp_path / 'python3-was-called').exists() and result.returncode == 99, out
    assert '--pkg-shellmcp' not in result.stdout and not _cli(tmp_path).exists()


def test_install_sh_checks_openable_tty_not_device_node():
    content = (DEPLOY / "install.sh").read_text()
    assert "tty_usable(){ [ -t 0 ] || { : </dev/tty; } 2>/dev/null; }" in content
    assert "[ -r /dev/tty ]" not in content
    assert "no TTY available" not in content


def test_install_sh_exists():
    assert (DEPLOY / "install.sh").exists(), "deploy/install.sh not found"


def test_install_sh_has_shebang():
    content = (DEPLOY / "install.sh").read_text()
    assert content.startswith("#!/usr/bin/env bash") or content.startswith("#!/bin/bash"), \
        "install.sh missing bash shebang"


def test_install_sh_has_set_strict():
    content = (DEPLOY / "install.sh").read_text()
    assert "set -euo pipefail" in content or "set -e" in content, \
        "install.sh should use set -e for fail-fast"


def test_install_sh_references_download_url():
    content = (DEPLOY / "install.sh").read_text()
    assert EXPECTED_URL_FRAGMENT in content, \
        f"install.sh should reference {EXPECTED_URL_FRAGMENT}"


def test_role_install_cannot_bypass_release_verification(tmp_path, monkeypatch):
    import pytest
    cli = runpy.run_path(str(ROOT / 'cli.py'), run_name='installer_test')
    monkeypatch.setenv('GPTADMIN_UPDATE_SKIP_MANIFEST', '1')
    archive = tmp_path / 'client.tar.gz'
    archive.write_bytes(b'not a verified release')
    with pytest.raises((SystemExit, ValueError)):
        cli['_verify_role_install_download'](
            'https://github.com/megamen32/bezhands/releases/download/v1246/client.tar.gz', archive)


def test_bootstrap_replaces_file_and_symlink_and_cleans_temp(tmp_path):
    elf = _elf_cli()
    for symlink, system, arch, package in ((False, 'Linux', 'x86_64', 'ubuntu-x64'),
                                           (True, 'Linux', 'aarch64', 'ubuntu-arm64'),
                                           (False, 'Darwin', 'x86_64', 'macos-x64'),
                                           (True, 'Darwin', 'arm64', 'macos-arm64')):
        case = tmp_path / f'{system}-{arch}-{"link" if symlink else "file"}'
        env, _ = _native_fixture(case, GPTADMIN_INSTALL_ACTION='update', GPTADMIN_INSTALL_ROLE='full',
                                 FAKE_OS=system, FAKE_ARCH=arch, archive_members={'./cli/gptadmin.py': b'#!/bin/sh\nexit 0\n'})
        (case / 'tools/uname').write_text('#!/bin/sh\nif [ "$1" = -s ]; then echo "$FAKE_OS"; else echo "$FAKE_ARCH"; fi\n')
        if system == 'Darwin':  # the macOS bootstrap still runs on Python
            (case / 'tools/python3').unlink()
        entry = case / 'bin/bezhands'
        entry.parent.mkdir()
        slot = case / 'old-cli'
        slot.write_text('rollback')
        env['GPTADMIN_CLI_PATH'] = str(entry)
        entry.symlink_to(slot) if symlink else entry.write_text('old executable')
        result = subprocess.run(['bash', str(DEPLOY / 'install.sh')], env=env, check=True, capture_output=True, text=True)
        assert f'bezhands-{package}-full.tar.gz' in result.stdout + '\n'.join(_requests(case))
        if system == 'Linux':
            assert entry.read_bytes() == elf and '--user update --pkg-all' in result.stdout
        else:
            assert f'bezhands-{package}-full.tar.gz' in result.stdout and entry.read_text().startswith('#!/bin/sh')
        assert not entry.is_symlink()
        assert slot.read_text() == 'rollback'
        assert not list(entry.parent.glob('bezhands.new.*'))
    case = tmp_path / 'directory-at-the-cli-path'
    env, _ = _native_fixture(case, GPTADMIN_INSTALL_ROLE='client')
    entry = case / 'bin/bezhands'
    entry.mkdir(parents=True)  # nothing can be installed there; the temporary file must not remain.
    env['GPTADMIN_CLI_PATH'] = str(entry)
    result = subprocess.run(['bash', str(DEPLOY / 'install.sh')], env=env, capture_output=True, text=True)
    assert result.returncode != 0 and entry.is_dir()
    assert not list(entry.parent.glob('bezhands.new.*'))


MANAGED_RELEASES = 'https://mirror.example/releases'


def _managed_node_fixture(tmp_path, manifest_commit='a' * 40, matrix_commit=None, node_artifacts='1'):
    """Fake host layout, release feed and Node package for managed-routing tests."""
    import io
    import json
    import tarfile
    tools = tmp_path / 'tools'
    tools.mkdir()
    for name, body in (
            ('uname', '#!/bin/sh\n[ "$1" = -s ] && echo Linux || echo x86_64\n'),
            ('id', '#!/bin/sh\necho 0\n')):
        tool = tools / name
        tool.write_text(body)
        tool.chmod(0o755)
    curl = tools / 'curl'
    curl.write_text(FULL_RELEASE + f'''
url = next(x for x in sys.argv[1:] if x.startswith('https://'))
class Sink:
    def __init__(self, path): self.path = path
    def write_text(self, text): self.path.write_text(text) if self.path else sys.stdout.write(text)
    def write_bytes(self, data): self.path.write_bytes(data) if self.path else sys.stdout.buffer.write(data)
out = Sink(Path(sys.argv[sys.argv.index('-o') + 1]) if '-o' in sys.argv else None)
with open(os.environ['REQUESTS'], 'a') as handle: handle.write(url + '\\n')
repository = 'https://github.com/megamen32/bezhands'
releases = os.environ.get('RELEASES_URL', repository + '/releases/download/v' + os.environ.get('MANAGED_RELEASE', '1260'))
matrix = {{'schema': 'gptadmin.release-matrix/v2', 'git_commit': os.environ['MATRIX_COMMIT'],
           'build_version': int(os.environ.get('MANAGED_MATRIX_VERSION', '1260'))}}
package_url = os.environ.get('GPTADMIN_NODE_PACKAGE_URL', releases + '/bezhands-full-linux-amd64.tar.gz')
_entry = {{'file': 'bezhands-full-linux-amd64.tar.gz', 'platform': 'linux', 'arch': 'amd64'}}
if os.environ.get('MATRIX_SUM') != 'absent':
    _entry['sha256'] = 'f' * 64 if os.environ.get('MATRIX_SUM') == 'wrong' else hashlib.sha256(Path(os.environ['ARCHIVE']).read_bytes()).hexdigest()
if os.environ.get('NODE_ARTIFACTS') == '1':
    matrix['node_artifacts'] = [_entry]
elif os.environ.get('NODE_ARTIFACTS') == 'malformed':
    matrix['node_artifacts'] = 'bezhands-full-linux-amd64.tar.gz'
elif os.environ.get('NODE_ARTIFACTS') == 'arm64-only':
    matrix['node_artifacts'] = [{{'file': 'bezhands-full-linux-arm64.tar.gz', 'platform': 'linux', 'arch': 'arm64'}}]
published = os.environ.get('PUBLISHED', '').split()
if published and url.startswith('https://api.github.com/') and not os.environ.get('API_DOWN'):
    out.write_text(json.dumps([release(int(version)) for version in published]))
elif published and url == repository + '/releases.atom':
    out.write_text('<feed xmlns="http://www.w3.org/2005/Atom">' + ''.join(
        f'<entry><id>tag:github.com,2008:Repository/123/v{{version}}</id><title>Bez Hands v{{version}}</title></entry>'
        for version in published) + '</feed>')
elif published and ('/releases/tag/v' in url or '/releases/expanded_assets/v' in url):
    out.write_text(feed_page(url, url.rsplit('/', 1)[1]))
elif url == repository + '/releases.atom':
    out.write_text('<feed xmlns="http://www.w3.org/2005/Atom">'
                   '<entry><id>tag:github.com,2008:Repository/123/node-v1188-bf482efe9972</id><title>GPTAdmin Node 1188</title></entry>'
                   '<entry><id>tag:github.com,2008:Repository/123/v1260</id><title>Bez Hands v1260</title></entry>'
                   '</feed>')
elif feed_page(url, 'v1260'):
    out.write_text(feed_page(url, 'v1260'))
elif url == releases + '/bezhands-release-matrix.json':
    if not os.environ.get('RELEASES_URL'):
        complete = full_matrix(matrix['build_version'], Path(os.environ['ARCHIVE']).read_bytes())
        matrix['artifacts'] = complete['artifacts']
        matrix['node_artifacts'] += [item for item in complete['node_artifacts'] if item['file'] != _entry['file']]
    out.write_text(json.dumps(matrix))
elif url == package_url:
    out.write_bytes(Path(os.environ['ARCHIVE']).read_bytes())
elif url == package_url + '.sha256':
    digest = '0' * 64 if os.environ.get('WRONG_SUM') else hashlib.sha256(Path(os.environ['ARCHIVE']).read_bytes()).hexdigest()
    out.write_text(digest + '  bezhands-full-linux-amd64.tar.gz\\n')
else:
    sys.exit(22)
''')
    curl.chmod(0o755)
    helper = ('import os, sys\n'
              'with open(os.environ["CAPTURE"], "a") as handle:\n'
              '    handle.write("\\n".join(sys.argv[1:]) + "\\n")\n'
              '    handle.write("unbuffered=%s\\n" % bool(sys.stdout.write_through or sys.stdout.line_buffering))\n')
    archive = tmp_path / 'node-pkg.tar.gz'
    with tarfile.open(archive, 'w:gz') as tar:
        for name, data in (
                ('manifest.json', json.dumps({'git_commit': manifest_commit, 'platform': 'linux', 'build_version': 1248}).encode()),
                ('scripts/gptadmin_node_manage.py', helper.encode()),
                ('scripts/gptadmin_node_probe.py', b''), ('scripts/gptadmin_node_autoupdate.py', b''),
                ('scripts/gptadmin_dns_sweb.py', b''), ('cli.py', b'')):
            info = tarfile.TarInfo(name)
            info.size = len(data)
            tar.addfile(info, io.BytesIO(data))
    binary = tmp_path / 'node/bin/gptadmin-node'
    binary.parent.mkdir(parents=True)
    binary.write_text('#!/bin/sh\n')
    binary.chmod(0o755)
    return dict(os.environ, PATH=f'{tools}:{os.environ["PATH"]}', HOME=str(tmp_path),
                GPTADMIN_CONFIG_DIR=str(tmp_path / 'config'), GPTADMIN_HOME=str(tmp_path / 'home'),
                GPTADMIN_CLI_PATH=str(tmp_path / 'bin/gptadmin'), GPTADMIN_NODE_BIN=str(binary),
                GPTADMIN_DOWNLOAD_QUIET='1', RELEASES_URL=MANAGED_RELEASES,
                ARCHIVE=str(archive), REQUESTS=str(tmp_path / 'requests'), CAPTURE=str(tmp_path / 'capture'),
                MATRIX_COMMIT=matrix_commit or manifest_commit, NODE_ARTIFACTS=node_artifacts)


@pytest.mark.parametrize("legacy_env", [False, True])
def test_invalid_install_action_leaves_existing_install_untouched(tmp_path, legacy_env):
    env = _managed_node_fixture(tmp_path)
    cli = Path(env['GPTADMIN_CLI_PATH'])
    # Stable original CLI must not be overwritten before dispatch validation.
    cli.parent.mkdir()
    cli.write_bytes(b'old-cli')
    if legacy_env:
        config = Path(env['GPTADMIN_CONFIG_DIR'])
        config.mkdir()
        (config / 'gptadmin.env').write_text('FIXTURE_MODE=1\n')
    env['GPTADMIN_INSTALL_ACTION'] = 'unrecognized'
    result = subprocess.run(['bash', str(DEPLOY / 'install.sh')], env=env, capture_output=True, text=True)
    assert result.returncode != 0
    assert 'Unknown GPTADMIN_INSTALL_ACTION' in result.stderr
    assert cli.read_bytes() == b'old-cli'
    assert not Path(env['REQUESTS']).exists()
    assert not Path(env['CAPTURE']).exists()


def test_managed_node_routes_to_guarded_site_upgrade(tmp_path):
    env = _managed_node_fixture(tmp_path)
    """A managed unified Node host must upgrade via the guarded helper, never set up a split copy."""
    result = subprocess.run(['bash', str(DEPLOY / 'install.sh')], env=env, capture_output=True, text=True)
    assert result.returncode == 0, result.stdout + result.stderr
    assert (tmp_path / 'requests').read_text().splitlines() == [
        MANAGED_RELEASES + '/bezhands-release-matrix.json',
        MANAGED_RELEASES + '/bezhands-full-linux-amd64.tar.gz',
        MANAGED_RELEASES + '/bezhands-full-linux-amd64.tar.gz.sha256',
    ]
    args = (tmp_path / 'capture').read_text().splitlines()
    assert len(args) == 6 and args[0] == 'site-upgrade' and args[1] == '--package' and args[3] == '--target-revision'
    assert args[2].endswith('/bezhands-full-linux-amd64.tar.gz') and args[4] == 'a' * 40
    assert args[5] == 'unbuffered=True'  # the guard's step lines must stream live to systemd
    assert not (tmp_path / 'bin/gptadmin').exists() and not (tmp_path / 'home').exists()


def test_managed_node_default_resolves_full_tag_before_matrix(tmp_path):
    env = _managed_node_fixture(tmp_path)
    del env['RELEASES_URL']
    result = subprocess.run(['bash', str(DEPLOY / 'install.sh')], env=env, capture_output=True, text=True)
    public = 'https://github.com/megamen32/bezhands/releases'
    pinned = public + '/download/v1260'
    assert (tmp_path / 'requests').read_text().splitlines() == [
        public + '.atom', public + '/tag/v1260', public + '/expanded_assets/v1260',
        pinned + '/bezhands-release-matrix.json',
        pinned + '/bezhands-full-linux-amd64.tar.gz',
        pinned + '/bezhands-full-linux-amd64.tar.gz.sha256',
    ]
    assert result.returncode == 0, result.stdout + result.stderr
    assert (tmp_path / 'capture').read_text().splitlines()[0] == 'site-upgrade'
    assert not (tmp_path / 'bin/gptadmin').exists() and not (tmp_path / 'home').exists()


@pytest.mark.parametrize(('installed', 'published', 'chosen'), [
    (1273, '1278 1277 1276', 1276), (1276, '1278 1277 1276', 1277),
    (1277, '1277 1276', 1277), (1279, '1277 1276', 1277), (None, '1278 1277 1276', 1278)])
def test_managed_node_moves_one_release_at_a_time(tmp_path, installed, published, chosen):
    import json
    env = _managed_node_fixture(tmp_path)
    download = f'https://github.com/megamen32/bezhands/releases/download/v{chosen}'
    del env['RELEASES_URL']
    # The fake network serves only this release; the installer has to choose it.
    env.update(PUBLISHED=published, MANAGED_RELEASE=str(chosen), MANAGED_MATRIX_VERSION=str(chosen))
    if installed:
        (tmp_path / 'node/manifest.json').write_text(json.dumps({'build_version': installed}))
    result = subprocess.run(['bash', str(DEPLOY / 'install.sh')], env=env, capture_output=True, text=True)
    assert result.returncode == 0, result.stdout + result.stderr
    assert download + '/bezhands-release-matrix.json' in (tmp_path / 'requests').read_text().splitlines()
    assert (tmp_path / 'capture').read_text().splitlines()[0] == 'site-upgrade'
    waits = installed and chosen < max(map(int, published.split()))
    assert ('Run this command again' in result.stdout) == bool(waits)


def test_managed_node_default_refuses_wrong_full_matrix_before_package(tmp_path):
    env = _managed_node_fixture(tmp_path)
    del env['RELEASES_URL']
    env['MANAGED_MATRIX_VERSION'] = '1188'
    result = subprocess.run(['bash', str(DEPLOY / 'install.sh')], env=env, capture_output=True, text=True)
    public = 'https://github.com/megamen32/bezhands/releases'
    assert result.returncode != 0
    assert 'matrix does not match the selected Full release version' in result.stderr
    assert (tmp_path / 'requests').read_text().splitlines() == [
        public + '.atom', public + '/tag/v1260', public + '/expanded_assets/v1260',
        public + '/download/v1260/bezhands-release-matrix.json']
    assert not (tmp_path / 'capture').exists()


def test_managed_node_preserves_explicit_package_and_release_urls(tmp_path):
    env = _managed_node_fixture(tmp_path)
    override = 'https://mirror.example/other-node-package.tar.gz'
    env['GPTADMIN_NODE_PACKAGE_URL'] = override
    result = subprocess.run(['bash', str(DEPLOY / 'install.sh')], env=env, capture_output=True, text=True)
    assert result.returncode == 0, result.stdout + result.stderr
    assert (tmp_path / 'requests').read_text().splitlines() == [
        MANAGED_RELEASES + '/bezhands-release-matrix.json', override, override + '.sha256']
    assert (tmp_path / 'capture').read_text().splitlines()[0] == 'site-upgrade'


def test_managed_node_with_split_marker_reports_mixed_layout(tmp_path):
    """A managed Node next to split-install markers must fail closed before any download."""
    env = _managed_node_fixture(tmp_path)
    (tmp_path / 'home').mkdir()
    result = subprocess.run(['bash', str(DEPLOY / 'install.sh')], env=env, capture_output=True, text=True)
    assert result.returncode == 1
    assert 'both a split BezHands installation and a managed full installation' in result.stderr
    assert 'They must be upgraded together.' in result.stderr
    assert not (tmp_path / 'requests').exists()


@pytest.mark.parametrize('node_artifacts', ['0', 'malformed'])
def test_managed_node_refuses_release_without_node_artifacts_list(tmp_path, node_artifacts):
    """No usable node_artifacts list: no package is selected, so the helper can never run."""
    env = _managed_node_fixture(tmp_path, node_artifacts=node_artifacts)
    result = subprocess.run(['bash', str(DEPLOY / 'install.sh')], env=env, capture_output=True, text=True)
    assert result.returncode == 1 and 'node_artifacts' in result.stderr, result.stdout + result.stderr
    assert (tmp_path / 'requests').read_text().splitlines() == [MANAGED_RELEASES + '/bezhands-release-matrix.json']
    assert not (tmp_path / 'capture').exists()


def test_managed_node_checksum_mismatch_stops_before_helper(tmp_path):
    """A package whose sha256 file disagrees must abort instead of handing over."""
    env = _managed_node_fixture(tmp_path)
    env['WRONG_SUM'] = '1'
    result = subprocess.run(['bash', str(DEPLOY / 'install.sh')], env=env, capture_output=True, text=True)
    assert result.returncode == 1 and 'sha256 mismatch' in result.stderr
    assert (tmp_path / 'requests').read_text().splitlines() == [
        MANAGED_RELEASES + '/bezhands-release-matrix.json',
        MANAGED_RELEASES + '/bezhands-full-linux-amd64.tar.gz',
        MANAGED_RELEASES + '/bezhands-full-linux-amd64.tar.gz.sha256',
    ]
    assert not (tmp_path / 'capture').exists()


@pytest.mark.parametrize(('matrix_sum', 'message'), [
    ('wrong', 'matrix sha256'),
    ('absent', 'matrix sha256'),
    ('sidecar', 'sha256 mismatch'),
])
def test_managed_node_digest_binds_matrix_sidecar_and_package(tmp_path, matrix_sum, message):
    """The executed helper is bound to matrix sha256 == sidecar == package; any gap aborts before the helper."""
    env = _managed_node_fixture(tmp_path)
    if matrix_sum == 'sidecar':
        env['WRONG_SUM'] = '1'   # matrix is right, sidecar lies
    else:
        env['MATRIX_SUM'] = matrix_sum
    result = subprocess.run(['bash', str(DEPLOY / 'install.sh')], env=env, capture_output=True, text=True)
    assert result.returncode == 1 and message in result.stderr, result.stderr
    assert not (tmp_path / 'capture').exists()


def test_managed_node_rejects_manifest_matrix_commit_mismatch(tmp_path):
    """Package manifest and release matrix must agree on the built commit."""
    env = _managed_node_fixture(tmp_path, manifest_commit='b' * 40, matrix_commit='a' * 40)
    result = subprocess.run(['bash', str(DEPLOY / 'install.sh')], env=env, capture_output=True, text=True)
    assert result.returncode == 1 and 'does not match' in result.stderr
    assert not (tmp_path / 'capture').exists()


def test_managed_node_matrix_without_host_node_artifact_exits_before_package_download(tmp_path):
    """A matrix without a linux/<arch> node_artifacts entry must fail before any package download."""
    env = _managed_node_fixture(tmp_path, node_artifacts='arm64-only')
    result = subprocess.run(['bash', str(DEPLOY / 'install.sh')], env=env, capture_output=True, text=True)
    assert result.returncode == 1 and 'release lists no node package for linux/amd64' in result.stderr
    assert (tmp_path / 'requests').read_text().splitlines() == [MANAGED_RELEASES + '/bezhands-release-matrix.json']


def test_android_installer_configures_github_self_repair():
    """Android must use the public GitHub client bundle and the unified self-repair path."""
    content = (DEPLOY / "install_android.sh").read_text()
    assert "bezhands-android-arm64-client.tar.gz" in content
    assert "SHELLMCP_AUTO_UPDATE=0" in content
    assert "SHELLMCP_SELF_REPAIR_DISABLE=0" in content
    assert "SHELLMCP_LEGACY_MANIFEST_UPDATE=0" in content
    assert "raw.githubusercontent.com/megamen32/bezhands/main/deploy/install_android.sh" in content


def test_android_installer_reuses_existing_shellmcp_credentials():
    """Rerunning Android install must not rotate the stored agent credential."""
    content = (DEPLOY / "install_android.sh").read_text()
    assert '"$ENV_FILE"' in content
    assert 'SHELLMCP_TOKEN=$(read_existing_env SHELLMCP_TOKEN)' in content
    assert 'HUB_URL=$(read_existing_env HUB_URL)' in content


def test_android_installer_persists_explicit_hub_dns_server():
    """Android must preserve the resolver used by the Hub transport."""
    content = (DEPLOY / "install_android.sh").read_text()
    assert 'SHELLMCP_HUB_DNS_SERVER=${SHELLMCP_HUB_DNS_SERVER:-1.1.1.1:53}' in content
    assert 'SHELLMCP_HUB_DNS_SERVER=$SHELLMCP_HUB_DNS_SERVER' in content
    assert 'SHELLMCP_HUB_RESOLVE_TO=${SHELLMCP_HUB_RESOLVE_TO:-}' in content
    assert 'SHELLMCP_HUB_RESOLVE_TO=$SHELLMCP_HUB_RESOLVE_TO' in content


def test_install_win_exists():
    """Windows install script should exist in deploy/ or public/."""
    p1 = DEPLOY / "install_win.ps1"
    p2 = ROOT / "public" / "install_win.ps1"
    assert p1.exists() or p2.exists(), "install_win.ps1 not found in deploy/ or public/"


@pytest.mark.skipif(not shutil.which('pwsh'), reason='requires PowerShell')
def test_windows_maintenance_resolves_complete_release(tmp_path):
    build = runpy.run_path(str(ROOT / 'tools/build-windows-installer.py'))
    script = tmp_path / 'maintenance.ps1'
    script.write_text(build['maintenance_script'](
        (DEPLOY / 'install_win.ps1').read_text(encoding='utf-8-sig'),
        (DEPLOY / 'windows-gui/maintenance.ps1').read_text(encoding='utf-8-sig')),
        encoding='utf-8-sig')
    subprocess.run(['pwsh', '-NoProfile', '-File', ROOT / 'tests/e2e/install/windows_release_resolution.ps1',
                    '-Installer', script], check=True)


def test_install_win_has_powershell_syntax():
    """Windows installer should use iwr/Invoke-WebRequest."""
    for p in [DEPLOY / "install_win.ps1", ROOT / "public" / "install_win.ps1"]:
        if p.exists():
            content = p.read_text()
            assert "iwr" in content or "Invoke-WebRequest" in content, \
                "install_win.ps1 should use iwr or Invoke-WebRequest"
            return
    assert False, "install_win.ps1 not found"


def test_cli_has_version():
    """VERSION file should exist and be non-empty."""
    v = ROOT / "VERSION"
    assert v.exists(), "VERSION file not found"
    assert v.read_text().strip(), "VERSION file is empty"


def test_cli_setup_completion_does_not_print_raw_bearer_credentials():
    """Setup completion must keep the AdminPassword/OAuth boundary secret-safe."""
    content = (ROOT / "cli.py").read_text(encoding="utf-8")
    assert "API-Ключ (Bearer)" not in content
    assert "вставьте ключ" not in content
    assert 'became.bezrabotnyi.com/api.json' not in content


def test_install_completion_uses_product_auth_vocabulary():
    """The installer quickstart must not teach operators legacy credential names."""
    content = (DEPLOY / "install.sh").read_text(encoding="utf-8")
    assert "CTL_TOKEN" not in content
    assert "AdminPassword/OAuth" in content


def test_cli_bootstrap_runs_without_optional_cryptography_dependency():
    """A curl-installed CLI must reach setup even on stock Python.

    ``-S`` skips site-packages, matching the Ubuntu user-install failure mode
    where no project dependencies have been installed yet.
    """
    result = subprocess.run(
        [sys.executable, "-S", str(ROOT / "cli.py"), "--help"],
        check=False,
        capture_output=True,
        text=True,
    )
    assert result.returncode == 0, result.stderr


def test_node_dispatch_runs_without_site_packages_or_optional_python_dependencies():
    """The real Node CLI dispatch chain uses the Python standard library only."""
    result = subprocess.run(
        [sys.executable, "-S", str(ROOT / "cli.py"), "node", "--help"],
        check=False,
        capture_output=True,
        text=True,
    )
    assert result.returncode == 0, result.stderr
    assert "install" in result.stdout and "status" in result.stdout


def test_installed_node_cli_uses_managed_helper_without_touching_rollback(tmp_path):
    namespace = runpy.run_path(str(ROOT / 'cli.py'), run_name='gptadmin_test')
    select = namespace['_node_manager']
    slot = tmp_path / 'versions' / 'old'
    neighbor = slot / 'scripts' / 'gptadmin_node_manage.py'
    neighbor.parent.mkdir(parents=True)
    neighbor.write_text('old slot')
    (slot / 'cli.py').touch()
    entry = tmp_path / 'bin' / 'gptadmin'
    entry.parent.mkdir()
    entry.symlink_to(slot / 'cli.py')
    managed = tmp_path / 'lib' / 'gptadmin_node_manage.py'
    managed.parent.mkdir()
    managed.write_text('public helper')
    select.__globals__.update(CLI_PATH=entry, NODE_MANAGED_HELPER=managed,
                              INSTALL_DIR=tmp_path / 'install')
    assert select(entry) == managed
    assert select(slot / 'cli.py') == neighbor  # explicit portable bootstrap
    managed.unlink()
    assert select(entry) == neighbor  # clean bootstrap before helper exists
    assert entry.is_symlink() and neighbor.read_text() == 'old slot'


def test_openapi_schema_exists():
    """OpenAPI schema should be available for Custom GPT import."""
    p = ROOT / "public" / "openapi.yaml"
    assert p.exists(), "public/openapi.yaml not found"
    content = p.read_text()
    assert "openapi: 3.1.0" in content, "public/openapi.yaml should use OpenAPI 3.1.0"
    assert 'version: "1.0.0"' in content, "public/openapi.yaml should use a stable semver info.version"


def test_userscript_installable_url():
    """The userscript should be servable (file exists in public/)."""
    p = ROOT / "public" / "mcp-bridge.user.js"
    assert p.exists(), "public/mcp-bridge.user.js not found"


def test_cli_installs_zero_downtime_handover_components_on_system_linux():
    """System Linux installs must materialize the standby unit and handover helper."""
    content = (ROOT / "cli.py").read_text(encoding="utf-8")
    assert "gptadmin-hub-standby.service" in content
    assert "gptadmin-handover" in content
    assert "GPTADMIN_HANDOVER_DRAIN_SECONDS" in content
    assert "UNIT_PATH_HUB_STANDBY.write_text" in content


def test_handover_helper_requires_managed_nginx_upstream():
    """Zero-downtime switching must fail closed when nginx is not managed by GPTAdmin."""
    content = (ROOT / "cli.py").read_text(encoding="utf-8")
    assert "managed nginx upstream missing" in content
    assert "nginx -t; systemctl reload nginx" in content


def test_linux_cli_materializes_handover_helper_and_standby(tmp_path):
    """Linux branch must define and actually write both handover components."""
    if not sys.platform.startswith("linux"):
        return
    import runpy
    ns = runpy.run_path(str(ROOT / "cli.py"), run_name="gptadmin_install_contract")
    assert callable(ns.get("_write_handover_helper"))
    write_hub = ns["write_hub_unit"]
    g = write_hub.__globals__
    g["BIN_DIR"] = tmp_path / "bin"
    g["UNIT_PATH_HUB"] = tmp_path / "gptadmin-hub.service"
    g["UNIT_PATH_HUB_STANDBY"] = tmp_path / "gptadmin-hub-standby.service"
    g["IS_USER_INSTALL"] = False
    g["env_read"] = lambda: {}
    g["process_hardening_for_env"] = lambda _env: ""
    g["render_unit_with_hardening"] = lambda text, _hardening: text
    g["BIN_DIR"].mkdir(parents=True)
    write_hub(True, False)
    helper = g["BIN_DIR"] / "gptadmin-handover"
    assert helper.exists() and helper.stat().st_mode & 0o111
    assert g["UNIT_PATH_HUB_STANDBY"].exists()
    standby = g["UNIT_PATH_HUB_STANDBY"].read_text()
    assert "ExecStart=/usr/bin/env GPTADMIN_HUB_HOST=127.0.0.1 GPTADMIN_HUB_PORT=19001 HUB_PORT=19001" in standby
    assert "DRAIN_SECONDS=${GPTADMIN_HANDOVER_DRAIN_SECONDS:-65}" in helper.read_text()


def test_linux_node_install_writes_delegated_budget_unit(tmp_path):
    if not sys.platform.startswith("linux"):
        return
    import runpy
    ns = runpy.run_path(str(ROOT / "cli.py"), run_name="gptadmin_node_unit_contract")
    write_hub = ns["write_hub_unit"]
    g = write_hub.__globals__
    g["UNIT_PATH_HUB"] = tmp_path / "gptadmin-hub.service"
    g["IS_USER_INSTALL"] = False
    g["env_read"] = lambda: {"GPTADMIN_INSTALL_ROLE": "node"}
    g["process_hardening_for_env"] = lambda _env: ""
    write_hub(True, False)
    unit = g["UNIT_PATH_HUB"].read_text()
    assert f"ExecStart={g['BIN_DIR']}/gptadmin-node" in unit
    assert "Delegate=cpu memory" in unit
    assert "Environment=GPTADMIN_NODE_BUDGET=1" in unit
    g["IS_USER_INSTALL"] = True
    write_hub(True, False)
    unit = g["UNIT_PATH_HUB"].read_text()
    assert "Delegate=cpu memory" in unit
    assert "Environment=GPTADMIN_NODE_BUDGET=1" in unit


def test_android_installer_fails_closed_without_registered_hub_credential():
    source = (DEPLOY / "install_android.sh").read_text(encoding="utf-8")
    assert "unregistered random credential" in source
    assert "openssl rand -hex 16" not in source


def test_android_installer_takes_newest_release_with_its_package(tmp_path):
    """GitHub "Latest" and even the highest number may be Node-only; dev builds are not for phones."""
    bindir = tmp_path / 'bin'
    bindir.mkdir()
    curl = bindir / 'curl'
    curl.write_text("""#!/usr/bin/env bash
printf '%s\\n' "$*" >> "$REQUESTS"
case "$*" in *api.github.com*)
  for row in node-v1301-aaaaaaaaaaaa:bezhands-android-arm64-client.tar.gz v1300:bezhands-full-linux-amd64.tar.gz \\
      v999:bezhands-android-arm64-client.tar.gz v1278-dev.1-aaaaaaaaaaaa:bezhands-android-arm64-client.tar.gz \\
      v1277:bezhands-android-arm64-client.tar.gz v1276:bezhands-android-arm64-client.tar.gz; do
    printf '    "tag_name": "%s",\\n        "name": "%s",\\n' "${row%%:*}" "${row#*:}"
  done ;;
*) exit 22 ;; esac
""")
    curl.chmod(0o755)
    env = {'PATH': f"{bindir}:{os.environ['PATH']}", 'PREFIX': str(tmp_path), 'HOME': str(tmp_path / 'home'),
           'REQUESTS': str(tmp_path / 'requests'), 'HUB_URL': 'https://hub.example',
           'SHELLMCP_TOKEN': 'fixture-token-0123456789', 'SHELLMCP_NAME': 'phone'}
    result = subprocess.run(['bash', str(DEPLOY / 'install_android.sh')], env=env, capture_output=True, text=True)
    assert result.returncode == 22, result.stderr
    assert '/releases/download/v1277/bezhands-android-arm64-client.tar.gz' in \
        (tmp_path / 'requests').read_text().splitlines()[-1]


def test_android_install_registers_agent_device_without_replacing_slot(tmp_path):
    import json
    import tarfile

    prefix = tmp_path / "termux"
    bin_dir = prefix / "bin"
    bin_dir.mkdir(parents=True)
    provider = bin_dir / "agent-device"
    provider.write_text("#!/bin/sh\nexit 0\n")
    provider.chmod(0o755)
    bundle = tmp_path / "android-client.tar.gz"
    with tarfile.open(bundle, "w:gz") as archive:
        archive.add(provider, arcname="bin/shellmcp")

    home = tmp_path / "home"
    config = home / ".config/gptadmin"
    env_file = config / "shellmcp.env"
    env = {
        "HOME": str(home), "PREFIX": str(prefix),
        "PATH": f"{bin_dir}:/usr/bin:/bin",
        "PACKAGE_URL": bundle.as_uri(), "HUB_URL": "https://hub.example",
        "SHELLMCP_NAME": "phone", "SHELLMCP_TOKEN": "fixture-token-0123456789",
        "SHELLMCP_AUTO_START": "0",
    }

    def install():
        result = subprocess.run(
            ["bash", str(DEPLOY / "install_android.sh")],
            env=env, capture_output=True, text=True, timeout=30,
        )
        assert result.returncode == 0, result.stderr
        return dict(line.split("=", 1) for line in env_file.read_text().splitlines()
                    if line and not line.startswith("#"))

    settings = install()
    assert settings.get("GPTADMIN_SLOT_COMPUTER_USE") == "agent-device"
    assert settings.get("SHELLMCP_HEARTBEAT") == "1"
    registry = Path(settings["SHELLMCP_MCP_CONFIG"])
    children = json.loads(registry.read_text())
    child, = children
    assert (child["ref"], child["transport"], child["enabled"]) == ("agent-device", "stdio", True)
    assert (Path(child["command"]), child["args"]) == (provider, ["mcp"])

    child.update(enabled=False, owner_profile_id="owner-fixture")
    registry.write_text(json.dumps(children))
    env_file.write_text(env_file.read_text().replace(
        "GPTADMIN_SLOT_COMPUTER_USE=agent-device", "GPTADMIN_SLOT_COMPUTER_USE=disabled",
    ))
    settings = install()
    assert settings["GPTADMIN_SLOT_COMPUTER_USE"] == "disabled"
    assert Path(settings["SHELLMCP_MCP_CONFIG"]) == registry
    assert json.loads(registry.read_text()) == children


def test_android_installer_recreates_termux_service_parent_before_autostart():
    source = (DEPLOY / "install_android.sh").read_text(encoding="utf-8")
    marker = 'if command -v sv-enable >/dev/null 2>&1; then\n  mkdir -p "${PREFIX:-/data/data/com.termux/files/usr}/var/service"'
    assert marker in source
    assert source.index(marker) < source.index('sv-enable "$SERVICE_NAME"')


def test_android_installer_rejects_malformed_multiline_credentials():
    source = (DEPLOY / "install_android.sh").read_text(encoding="utf-8")
    assert "must be one non-whitespace line" in source
    assert '[[ "$SHELLMCP_TOKEN" =~ [[:space:]] ]]' in source


def test_android_installer_requires_real_autostart_process():
    source = (DEPLOY / "install_android.sh").read_text(encoding="utf-8")
    assert 'sv status "$SERVICE_NAME"' in source
    assert "did not remain running after install" in source
    assert 'kill -0 "$shellmcp_pid"' in source


@pytest.mark.parametrize(
    ("lang", "message", "other"),
    [
        ("en_US.UTF-8", "Unknown GPTADMIN_INSTALL_ACTION", "Неизвестное значение"),
        ("ru_RU.UTF-8", "Неизвестное значение GPTADMIN_INSTALL_ACTION", "Unknown"),
    ],
)
def test_bootstrap_messages_follow_lang(lang, message, other):
    script = Path(__file__).resolve().parents[1] / "deploy/install.sh"
    env = {k: v for k, v in os.environ.items() if not k.startswith("LC_")}
    env.update(LANG=lang, GPTADMIN_INSTALL_ACTION="invalid")
    result = subprocess.run(["bash", str(script)], env=env, capture_output=True, text=True)
    assert result.returncode == 2
    assert message in result.stderr
    assert other not in result.stderr + result.stdout


@pytest.mark.parametrize(
    ("lang", "message", "other"),
    [
        ("en_US.UTF-8", "Install full (hub and client)", "Установить full"),
        ("ru_RU.UTF-8", "Установить full (хаб и клиент)", "Install full"),
    ],
)
def test_python_setup_help_follows_lang(lang, message, other):
    env = {k: v for k, v in os.environ.items() if not k.startswith("LC_")}
    env.update(LANG=lang, PYTHONIOENCODING="utf-8")
    result = subprocess.run(
        [sys.executable, "-S", str(ROOT / "cli.py"), "setup", "--help"],
        env=env, encoding="utf-8", capture_output=True, check=True,
    )
    assert message in " ".join(result.stdout.split())
    assert other not in result.stdout + result.stderr
