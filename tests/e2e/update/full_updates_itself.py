#!/usr/bin/env python3
"""An installed Full takes the next releases by itself, with nobody starting anything.

  full_updates_itself.py [--public-install] PACKAGE PACKAGE [PACKAGE ...]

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
import argparse
import atexit
import hashlib
import http.server
import json
import os
from pathlib import Path
import plistlib
import re
import ssl
import subprocess
import sys
import tarfile
import tempfile
import threading
import time
import urllib.parse
import urllib.request

STARTS_ITSELF = 1280  # The first Full that needs no system timer.
REPOSITORY = '/megamen32/bezhands'
MAC = sys.platform == 'darwin'


def run(*argv, **options):
    result = subprocess.run([str(part) for part in argv], text=True, capture_output=True, **options)
    if result.returncode:
        raise SystemExit(f'{argv[:4]} failed: {result.stderr[-2000:]}{result.stdout[-500:]}')
    return result.stdout


class Systemd:
    name = 'self-update'
    check = Path('/var/lib/gptadmin-node/autoupdate/last-check.json')
    config = Path('/etc/gptadmin-node')
    units = Path('/etc/systemd/system')
    service = 'gptadmin-node-autoupdate.service'
    timer = 'gptadmin-node-autoupdate.timer'

    def fresh(self):
        return not os.geteuid() and not self.config.exists() and not Path('/opt/gptadmin-node').exists()

    updater_config = config / 'autoupdate.json'

    def prepare(self, certificate):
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

    def install(self, unpacked, package, certificate):
        self.prepare(certificate)
        Path('/usr/local/lib/gptadmin').mkdir(parents=True, exist_ok=True)  # REMOVE_AFTER(1280): the manager of 1279 needs it.
        # The installer sets up a member of a network. This one is alone and leads itself.
        env = self.config / self.name / 'gptadmin.env'
        env.parent.mkdir(mode=0o700, parents=True)
        env.touch(0o600)
        env.write_text('GPTADMIN_AUTH_MODE=writer\n')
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
    updater_config = root / 'autoupdate.json'
    check = root / 'last-check.json'
    agent = Path.home() / 'Library/LaunchAgents/com.gptadmin.node.autoupdate.plist'
    domain = f'gui/{os.getuid()}'

    def fresh(self):
        return os.geteuid() and not self.root.exists() and not self.agent.exists()

    def prepare(self, certificate):
        run('launchctl', 'setenv', 'SSL_CERT_FILE', certificate)
        atexit.register(run, 'launchctl', 'unsetenv', 'SSL_CERT_FILE')

    def install(self, unpacked, package, certificate):
        self.prepare(certificate)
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
        self.index = None
        self.certificate = folder / 'crt'
        run('openssl', 'req', '-x509', '-newkey', 'rsa:2048', '-nodes', '-days', '2', '-subj', '/CN=stand-in',
            '-addext', 'subjectAltName=DNS:github.com,DNS:api.github.com,DNS:raw.githubusercontent.com',
            '-keyout', folder / 'key', '-out', self.certificate)
        context = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
        context.load_cert_chain(self.certificate, folder / 'key')
        releases = self

        class Handler(http.server.BaseHTTPRequestHandler):
            def do_GET(self):
                releases.seen.append(self.headers.get('Host', '') + self.path)
                body = releases.answer(self.headers.get('Host'), self.path)
                if isinstance(body, Path):
                    body = body.read_bytes()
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
        write_hosts(hosts + '\n127.0.0.1 github.com api.github.com raw.githubusercontent.com\n')

    def publish(self, version, row, package, digest):
        """row is the manifest of the package; the file itself may have any name."""
        tag, name = f'v{version}', f"bezhands-full-{row['platform']}-{row['arch']}.tar.gz"
        self.files[f'/{tag}/{name}'] = package
        self.files[f'/{tag}/{name}.sha256'] = f'{digest}  {name}\n'.encode()
        self.files[f'/{tag}/bezhands-release-matrix.json'] = json.dumps({
            'schema': 'gptadmin.release-matrix/v2', 'build_version': version, 'git_commit': row['git_commit'],
            'node_artifacts': [{'file': name, 'sha256': digest, 'size': package.stat().st_size,
                                'platform': row['platform'], 'arch': row['arch']}]}).encode()
        self.rows.insert(0, tag)

    def answer(self, host, path):
        if host == 'raw.githubusercontent.com':
            return self.files.get(path)
        if host == 'api.github.com' and self.index is not None:
            query = urllib.parse.urlsplit(path)
            if query.path == '/repos' + REPOSITORY + '/releases':
                page = urllib.parse.parse_qs(query.query).get('page')
                return json.dumps(self.index if page == ['1'] else []).encode()
        if host != 'github.com':
            return None  # The adjacent update must not need the API.
        if path == REPOSITORY + '/releases.atom':
            entries = ''.join(f'<entry><id>tag:github.com,2008:Repository/1/{tag}</id><title>Bez Hands {tag}</title>'
                              '<updated>2026-12-29T00:00:00Z</updated></entry>' for tag in self.rows)
            return f'<feed xmlns="http://www.w3.org/2005/Atom">{entries}</feed>'.encode()
        return self.files.get(path.removeprefix(REPOSITORY + '/releases/download'))


def manifest(package):
    with tarfile.open(package) as archive:
        return json.load(archive.extractfile('manifest.json'))


def install_public(releases, installed):
    # The published release serves the actual bootstrap and the exact matrix,
    # checksum sidecar and immutable archive. No program or service is stubbed.
    tag = f"v{installed['build_version']}"
    installer = f"{REPOSITORY}/{tag}/deploy/install.sh"
    releases.files[installer] = Path(__file__).resolve().parents[3] / 'deploy/install.sh'
    SYSTEM.prepare(releases.certificate)
    args = [] if MAC else ['--yes']
    run('bash', '-o', 'pipefail', '-c', 'curl -fsSL "$1" | bash -s -- "${@:2}"',
        'public-full-install', 'https://raw.githubusercontent.com' + installer, *args,
        env=dict(os.environ, GPTADMIN_INSTALL_ROLE='full', GPTADMIN_DOWNLOAD_QUIET='1',
                 CURL_CA_BUNDLE=str(releases.certificate), NO_PROXY='*',
                 RELEASES_URL='https://github.com' + REPOSITORY + '/releases/download/' + tag),
        umask=0o022, timeout=180)
    assert 'raw.githubusercontent.com' + installer in releases.seen
    preference = json.loads(SYSTEM.updater_config.read_text())
    assert preference.get('enabled') is True and 'channel' not in preference
    assert not SYSTEM.scheduled()


def main(packages, *, public_install=False):
    if len(packages) < 2 or not __debug__ or not SYSTEM.fresh():
        raise SystemExit(__doc__)
    if public_install:
        if (os.environ.get('GITHUB_ACTIONS') != 'true' or os.environ.get('RUNNER_ENVIRONMENT') != 'github-hosted'
                or Path('/usr/local/lib/gptadmin').exists() or SYSTEM.updater_config.exists()):
            raise SystemExit('Public install check requires a fresh disposable GitHub runner')
        if not MAC:
            SYSTEM.name = 'full'
            if SYSTEM.scheduled():
                raise SystemExit('Public install check requires no existing timer')
    folder = Path(tempfile.mkdtemp(prefix='full-update-'))
    releases = Releases(folder)
    steps = [(package, manifest(package)) for package in packages]
    release = lambda package, row: releases.publish(row['build_version'], row, package,
                                                    hashlib.sha256(package.read_bytes()).hexdigest())
    os.environ['SSL_CERT_FILE'] = str(releases.certificate)
    first, installed = steps[0]
    release(first, installed)
    if public_install:
        successor = steps[1][1]
        assert installed['build_version'] >= STARTS_ITSELF
        assert successor['build_version'] == installed['build_version'] + 1
        assert successor['git_commit'] != installed['git_commit']
        install_public(releases, installed)
    else:
        with tarfile.open(first) as archive:
            archive.extractall(folder / 'first', filter='data')
        SYSTEM.install(folder / 'first', first, releases.certificate)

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

    until('the first start', 60, lambda: (running() == str(installed['build_version'])
          and (not public_install or api('/version').get('git_commit') == installed['git_commit'])))
    if public_install:
        print(f"PASS one public install of v{installed['build_version']}, updates enabled with no channel or timer",
              flush=True)
    for package, row in steps[1:]:
        version, before = row['build_version'], installed['build_version']
        release(package, row)
        if before < STARTS_ITSELF:
            assert SYSTEM.scheduled()
            SYSTEM.former_turn()  # The schedule of 1279, without the wait for its next turn.
        else:
            # A start of the node begins with a check. Otherwise the next one comes within ten minutes.
            SYSTEM.restart()
        until(f'{before} -> {version}', 240, lambda: (running() == str(version)
              and (not public_install or api('/version').get('git_commit') == row['git_commit'])))
        print(f'PASS {before} took {version}' + (' by itself' if before >= STARTS_ITSELF else ' from the former schedule'), flush=True)
        installed = row
    if public_install:
        preference = json.loads(SYSTEM.updater_config.read_text())
        assert preference.get('enabled') is True and 'channel' not in preference
        assert not SYSTEM.scheduled()
        return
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


if __name__ == '__main__':
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--public-install', action='store_true')
    parser.add_argument('packages', nargs='+', type=lambda path: Path(path).resolve(strict=True))
    args = parser.parse_args()
    main(args.packages, public_install=args.public_install)
