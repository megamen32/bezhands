#!/usr/bin/env python3
"""An installed Full takes the next releases by itself, with nobody starting anything.

  full_updates_itself.py PACKAGE PACKAGE [PACKAGE ...]

The packages are bezhands-full-*.tar.gz for this machine in the order of their
versions. The first one is installed the usual way under the real systemd or
launchd, the others are published one after another by a stand-in for github.com
on this machine. The
last act is a release whose package is damaged: the node must stay as it is and
say why in its own machine list.

Run it only on a disposable machine without BezHands, on Linux as root, on a Mac
as its user with sudo: it installs a real service, listens on port 443 and
changes /etc/hosts.
"""
import atexit
import hashlib
import http.server
import json
import os
from pathlib import Path
import plistlib
import re
import secrets
import ssl
import stat
import subprocess
import sys
import tarfile
import tempfile
import threading
import time
import urllib.request

STARTS_ITSELF = 1280  # The first Full that needs no system timer.
REPOSITORY = '/megamen32/bezhands'
MAC = sys.platform == 'darwin'


def run(*argv, **options):
    result = subprocess.run([str(part) for part in argv], text=True, capture_output=True, **options)
    if result.returncode:
        raise SystemExit(f'{argv[:4]} failed: {result.stderr[-2000:]}{result.stdout[-500:]}')
    return result.stdout


# The previous updater records the new manager's stdout and stderr together.
# Decode just its matching terminal JSON, never print an unparsed log or warning.
CLI_LOG_LIMIT = 2 * 1024**2
CLI_ENTRIES = {'/usr': 'usr', '/usr/local': 'local', '/usr/local/bin': 'bin',
               '/usr/local/bin/bezhands': 'bezhands', '/usr/local/bin/gptadmin': 'gptadmin'}
CLI_ERRORS = {'Read-only file system': 'read_only', 'Permission denied': 'permission_denied',
              'Operation not permitted': 'operation_not_permitted', 'No such file or directory': 'missing',
              'File exists': 'already_exists'}


def cli_warning_code(warning):
    if not isinstance(warning, str):
        return {'entry': 'unknown', 'reason': 'unknown'}
    path, _, message = warning.partition(': ')
    entry = CLI_ENTRIES.get(path, 'unknown')
    if entry == 'unknown':
        return {'entry': entry, 'reason': 'unknown'}
    codes = {'Full CLI refresh could not be completed': 'refresh_failed',
             'CLI directory is not protected; left unchanged': 'directory_not_protected',
             'foreign entry left unchanged': 'foreign_entry'}
    reason = codes.get(message, 'unknown')
    result = {'entry': entry, 'reason': reason}
    for prefix, reason in [('CLI directory unavailable', 'directory_unavailable'),
                           ('CLI not replaced', 'replace_failed')]:
        if message.startswith(prefix + ' (') and message.endswith(')'):
            detail = message[len(prefix) + 2:-1]
            return {'entry': entry, 'reason': reason, 'error': CLI_ERRORS.get(detail, 'other')}
    return result


def summarize_cli_manager_log(raw, name, source):
    for line in reversed(raw[-CLI_LOG_LIMIT:].splitlines()):
        try:
            receipt = json.loads(line)
        except (ValueError, UnicodeError):
            continue
        if (not isinstance(receipt, dict) or receipt.get('ok') is not True
                or receipt.get('command') != 'update' or receipt.get('name') != name
                or receipt.get('git_commit') != source):
            continue
        warnings = receipt.get('cli_warnings', [])
        return {'receipt_matched': True, 'warnings': [cli_warning_code(w) for w in warnings[:32]]
                if isinstance(warnings, list) else [{'entry': 'unknown', 'reason': 'unknown'}]}
    return {'receipt_matched': False, 'warnings': []}


def cli_log_tail(path):
    try:
        fd = os.open(path, os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK)
        with os.fdopen(fd, 'rb') as stream:
            info = os.fstat(stream.fileno())
            if not stat.S_ISREG(info.st_mode):
                return b''
            stream.seek(max(0, info.st_size - CLI_LOG_LIMIT))
            return stream.read(CLI_LOG_LIMIT)
    except OSError:
        return b''


def cli_directory_metadata(path):
    try:
        info = path.lstat()
    except OSError as error:
        return {'errno': error.errno}
    result = {'mode': f'{stat.S_IMODE(info.st_mode):04o}', 'uid': info.st_uid,
              'directory': stat.S_ISDIR(info.st_mode)}
    if not result['directory']:
        return result
    try:
        result['read_only'] = bool(os.statvfs(path).f_flag & os.ST_RDONLY)
    except OSError as error:
        result['statvfs_errno'] = error.errno
    if hasattr(os, 'listxattr'):
        try:
            attrs = os.listxattr(path, follow_symlinks=False)
            result['access_acl'] = 'system.posix_acl_access' in attrs
            result['default_acl'] = 'system.posix_acl_default' in attrs
        except OSError as error:
            result['acl_errno'] = error.errno
    return result


class Systemd:
    name = 'self-update'
    check = Path('/var/lib/gptadmin-node/autoupdate/last-check.json')
    config = Path('/etc/gptadmin-node')
    units = Path('/etc/systemd/system')
    service = 'gptadmin-node-autoupdate.service'
    timer = 'gptadmin-node-autoupdate.timer'
    cli = Path('/usr/local/bin/bezhands')
    alias = cli.with_name('gptadmin')
    current = Path('/opt/gptadmin-node/current')

    def legacy_cli(self, old_source):
        self.alias.write_bytes(old_source.read_bytes())
        self.alias.chmod(0o755)

    def cli_diagnostics(self, source):
        manager = summarize_cli_manager_log(
            cli_log_tail(self.check.with_name(self.name + '-last-private.log')), self.name, source
        ) if source else {'receipt_matched': False, 'warnings': []}
        try:
            with (self.current / 'manifest.json').open('rb') as stream:
                current = json.loads(stream.read(65536)).get('git_commit') == source
        except (OSError, ValueError, AttributeError):
            current = None
        directories = {label: cli_directory_metadata(path) for label, path in (
            ('usr', self.cli.parent.parent.parent), ('local', self.cli.parent.parent), ('bin', self.cli.parent))}
        return json.dumps({'manager': manager, 'directories': directories,
                           'current_revision_matches': current}, sort_keys=True)

    def cli_version(self, version, source=None):
        assert self.cli.is_file(), f'Full {version} did not install {self.cli}; {self.cli_diagnostics(source)}'
        assert self.alias.is_symlink() and self.alias.resolve() == self.cli, self.cli_diagnostics(source)
        for command in (self.cli, self.alias):
            assert f'BezHands {version}' in run(command, 'version'), self.cli_diagnostics(source)
            # A root success must not hide an inaccessible public release slot.
            assert f'BezHands {version}' in run(
                command, 'version', user=65534, group=65534, extra_groups=[], cwd='/',
                env={'HOME': '/nonexistent', 'PATH': '/usr/bin:/bin'}), self.cli_diagnostics(source)

    def update_finished(self, source):
        try:
            receipt = json.loads(self.check.with_name('last-update.json').read_text())
        except (OSError, ValueError):
            return None
        return receipt if receipt.get('source') == source and receipt.get('updated') is True else None

    def fresh(self):
        return not os.geteuid() and not self.config.exists() and not self.current.parent.exists() \
            and not os.path.lexists(self.cli) and not os.path.lexists(self.alias)

    def install(self, unpacked, package, certificate):
        # Start with a new, root-owned installation directory. Hosted runners
        # can apply a default ACL from /opt even when the child has a safe umask.
        root = Path('/opt/gptadmin-node')
        root.mkdir(mode=0o755)
        default_acl = 'system.posix_acl_default'
        inherited_acl = default_acl in os.listxattr(root)
        if inherited_acl:
            os.removexattr(root, default_acl)
        print(f'Full test root: mode={root.stat().st_mode & 0o777:o}, inherited default ACL={inherited_acl}',
              flush=True)
        drop = self.units / (self.service + '.d')
        drop.mkdir(parents=True)
        (drop / 'stand-in.conf').write_text(f'[Service]\nEnvironment=SSL_CERT_FILE={certificate}\nPrivateTmp=no\n')
        Path('/usr/local/lib/gptadmin').mkdir(parents=True, exist_ok=True)  # REMOVE_AFTER(1280): the manager of 1279 needs it.
        # The installer sets up a member of a network. This one is alone and leads itself.
        env = self.config / self.name / 'gptadmin.env'
        env.parent.mkdir(mode=0o700, parents=True)
        env.touch(0o600)
        # With a password for the panel, as every real one has: a Hub answers unknown
        # addresses otherwise then.
        env.write_text(f'GPTADMIN_AUTH_MODE=writer\nADMIN_PASSWORD={secrets.token_hex(16)}\n')
        manager = unpacked / 'scripts/gptadmin_node_manage.py'
        # The installed versions root must not inherit a group-writable runner umask.
        run('python3', manager, 'install', '--package', package, '--name', self.name, '--yes',
            umask=0o022)
        run('python3', manager, 'autoupdate', 'enable', '--channel', 'fleet')

    def token(self):
        rows = (self.config / self.name / 'gptadmin.env').read_text().splitlines()
        return next(row.split('=', 1)[1].strip('"\'') for row in rows if row.startswith('CTL_TOKEN='))

    def restart(self):
        run('systemctl', 'restart', f'gptadmin-node@{self.name}')

    def former_turn(self):
        run('systemctl', 'start', self.service)

    def scheduled(self):
        return (self.units / self.timer).exists() or self.timer in run('systemctl', 'list-timers', '--all', '--no-legend')

    def log(self):
        return run('journalctl', '-u', self.service, '-u', f'gptadmin-node@{self.name}', '--no-pager', '-n', '900')


class Launchd:
    root = Path.home() / 'Library/Application Support/GPTAdmin/Node'
    check = root / 'last-check.json'
    agent = Path.home() / 'Library/LaunchAgents/com.gptadmin.node.autoupdate.plist'
    domain = f'gui/{os.getuid()}'

    def fresh(self):
        return os.geteuid() and not self.root.exists() and not self.agent.exists()

    def install(self, unpacked, package, certificate):
        run('launchctl', 'setenv', 'SSL_CERT_FILE', certificate)
        run(sys.executable, unpacked / 'scripts/gptadmin_node_macos_manage.py', 'install', '--package', package)
        (self.root / 'autoupdate.json').write_text('{"enabled":true,"channel":"fleet"}\n')

    def token(self):
        return json.loads((self.root / 'node.env.json').read_text())['CTL_TOKEN']

    def restart(self):
        run('launchctl', 'kickstart', '-k', f'{self.domain}/com.gptadmin.node')

    def former_turn(self):
        run('launchctl', 'kickstart', f'{self.domain}/{self.agent.stem}')

    def scheduled(self):
        loaded = run('launchctl', 'print', f'{self.domain}/{self.agent.stem}')
        return 'StartInterval' in plistlib.loads(self.agent.read_bytes()) or 'run interval' in loaded

    def log(self):
        texts = [path.read_text(errors='replace') for path in sorted((self.root / 'logs').glob('*.log'))]
        return '\n'.join('\n'.join(text.splitlines()[-300:]) for text in texts)


SYSTEM = Launchd() if MAC else Systemd()


def until(what, seconds, probe):
    end = time.monotonic() + seconds
    while True:
        if value := probe():
            return value
        if time.monotonic() > end:
            rows = [row for row in SYSTEM.log().splitlines() if ' ingress ' not in row and 'auth_audit' not in row]
            print('\n'.join(rows[-60:]))
            print(SYSTEM.check.read_text() if SYSTEM.check.exists() else 'no result of a check')
            raise SystemExit(f'FAIL: {what} did not happen in {seconds} s')
        time.sleep(2)


def write_hosts(text):
    if MAC:
        run('sudo', '-n', 'tee', '/etc/hosts', input=text)
        run('sudo', '-n', 'killall', '-HUP', 'mDNSResponder')
    else:
        Path('/etc/hosts').write_text(text)


class Releases:
    """What github.com says about the releases published so far."""

    def __init__(self, folder):
        self.files, self.rows, self.seen = {}, [], []
        self.certificate = folder / 'crt'
        run('openssl', 'req', '-x509', '-newkey', 'rsa:2048', '-nodes', '-days', '2', '-subj', '/CN=stand-in',
            '-addext', 'subjectAltName=DNS:github.com,DNS:api.github.com',
            '-keyout', folder / 'key', '-out', self.certificate)
        context = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
        context.load_cert_chain(self.certificate, folder / 'key')
        releases = self

        class Handler(http.server.BaseHTTPRequestHandler):
            def do_GET(self):
                releases.seen.append(self.headers.get('Host', '') + self.path)
                body = releases.answer(self.headers.get('Host'), self.path)
                self.send_response(404 if body is None else 200)
                self.send_header('Content-Length', str(len(body or b'')))
                self.end_headers()
                self.wfile.write(body or b'')

            def log_message(self, *_):
                pass

        # A Mac lets its user take port 443 only on all addresses together.
        server = http.server.ThreadingHTTPServer(('' if MAC else '127.0.0.1', 443), Handler)
        server.socket = context.wrap_socket(server.socket, server_side=True)
        threading.Thread(target=server.serve_forever, daemon=True).start()
        hosts = Path('/etc/hosts').read_text()
        atexit.register(write_hosts, hosts)
        write_hosts(hosts + '\n127.0.0.1 github.com api.github.com\n')

    def publish(self, version, row, package, digest):
        """row is the manifest of the package; the file itself may have any name."""
        tag, name = f'v{version}', f"bezhands-full-{row['platform']}-{row['arch']}.tar.gz"
        self.files[f'/{tag}/{name}'] = package.read_bytes()
        self.files[f'/{tag}/bezhands-release-matrix.json'] = json.dumps({
            'schema': 'gptadmin.release-matrix/v2', 'build_version': version, 'git_commit': row['git_commit'],
            'node_artifacts': [{'file': name, 'sha256': digest, 'size': package.stat().st_size}]}).encode()
        self.rows.insert(0, tag)

    def withdraw(self, version):
        self.rows.remove(f'v{version}')

    def answer(self, host, path):
        if host != 'github.com':
            return None  # An update must not need the API with its hourly limit.
        if path == REPOSITORY + '/releases.atom':
            entries = ''.join(f'<entry><id>tag:github.com,2008:Repository/1/{tag}</id><title>Bez Hands {tag}</title>'
                              '<updated>2026-12-29T00:00:00Z</updated></entry>' for tag in self.rows)
            return f'<feed xmlns="http://www.w3.org/2005/Atom">{entries}</feed>'.encode()
        return self.files.get(path.removeprefix(REPOSITORY + '/releases/download'))


def manifest(package):
    with tarfile.open(package) as archive:
        return json.load(archive.extractfile('manifest.json'))


def main(packages):
    if len(packages) < 2 or not SYSTEM.fresh():
        raise SystemExit(__doc__)
    folder = Path(tempfile.mkdtemp(prefix='full-update-'))
    releases = Releases(folder)
    steps = [(package, manifest(package)) for package in packages]
    release = lambda package, row: releases.publish(row['build_version'], row, package,
                                                    hashlib.sha256(package.read_bytes()).hexdigest())
    os.environ['SSL_CERT_FILE'] = str(releases.certificate)
    first, installed = steps[0]
    with tarfile.open(first) as archive:
        archive.extractall(folder / 'first', filter='data')
    release(first, installed)
    SYSTEM.install(folder / 'first', first, releases.certificate)
    if not MAC:
        if installed['build_version'] < STARTS_ITSELF:
            SYSTEM.legacy_cli(folder / 'first/cli.py')
        else:
            SYSTEM.cli_version(installed['build_version'], installed['git_commit'])

    def api(path):
        try:
            with urllib.request.urlopen(urllib.request.Request(
                    'http://127.0.0.1:9001' + path, headers={'Authorization': 'Bearer ' + SYSTEM.token()}), timeout=10) as response:
                return json.load(response)
        except OSError:
            return {}

    def running():
        return str(api('/version').get('build_version'))

    def machine():
        return next((row for row in api('/admin/api/machines').get('machines', []) if row.get('client_update')), {})

    until('the first start', 60, lambda: running() == str(installed['build_version']))
    previous = None
    for index, (package, row) in enumerate(steps[1:], start=1):
        version, before = row['build_version'], installed['build_version']
        protect_alias = not MAC and index >= 2
        if protect_alias:
            link = SYSTEM.alias.readlink()
            SYSTEM.alias.unlink()
            foreign = '#!/bin/sh\necho independently managed\n'
            SYSTEM.alias.write_text(foreign)
            SYSTEM.alias.chmod(0o755)
            foreign_inode = SYSTEM.alias.stat().st_ino
        release(package, row)
        if before < STARTS_ITSELF:
            assert SYSTEM.scheduled()
            SYSTEM.former_turn()  # The schedule of 1279, without the wait for its next turn.
        else:
            # A start of the node begins with a check. Otherwise the next one comes within ten minutes.
            SYSTEM.restart()
        until(f'{before} -> {version}', 240, lambda: running() == str(version))
        print(f'PASS {before} took {version}' + (' by itself' if before >= STARTS_ITSELF else ' from the former schedule'), flush=True)
        if not MAC and version >= STARTS_ITSELF:
            receipt = until('the update receipt', 90, lambda: SYSTEM.update_finished(row['git_commit']))
            if protect_alias:
                assert SYSTEM.alias.stat().st_ino == foreign_inode and SYSTEM.alias.read_text() == foreign
                assert any(str(SYSTEM.alias) in warning for warning in receipt.get('cli_warnings', [])), receipt
                SYSTEM.alias.unlink()
                SYSTEM.alias.symlink_to(link)
                print('PASS a foreign gptadmin is reported and left untouched', flush=True)
            SYSTEM.cli_version(version, row['git_commit'])
        previous, installed = installed, row
    if installed['build_version'] < STARTS_ITSELF:
        return
    seen = until('a good check in the machine list', 180, lambda: (machine().get('client_update') or {}).get('state') == 'checked' and machine())
    until('the end of the former schedule', 90, lambda: not SYSTEM.scheduled())
    print('PASS no system schedule is left, the machine list shows the check:', seen['client_update'], flush=True)

    broken = installed['build_version'] + 1
    releases.publish(broken, {**installed, 'git_commit': 'd' * 40}, packages[-1], '0' * 64)
    SYSTEM.restart()
    reason = until('the reason of a refused release', 180, lambda: machine().get('status_reason'))
    assert re.search('digest', reason) and running() == str(installed['build_version']), reason
    print('PASS a damaged release changes nothing and is named:', reason)
    assert not [row for row in releases.seen if row.startswith('api.')], releases.seen

    if not MAC:
        # Keep the updater from repromoting the withdrawn successor on restart.
        releases.withdraw(broken)
        releases.withdraw(installed['build_version'])
        manager = SYSTEM.current / 'scripts/gptadmin_node_manage.py'
        run(sys.executable, manager, 'rollback', '--name', SYSTEM.name,
            '--expected-revision', installed['git_commit'])
        until('rollback', 120, lambda: running() == str(previous['build_version']))
        SYSTEM.cli_version(previous['build_version'], previous['git_commit'])
        print('PASS both Linux commands follow rollback', flush=True)


if __name__ == '__main__':
    main([Path(name).resolve() for name in sys.argv[1:]])
