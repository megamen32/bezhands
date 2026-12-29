#!/usr/bin/env python3
"""A client takes the next release by itself, from the files that release really has.

    client_updates_itself.py CLIENT INSTALLED NEXT DIRECTORY [--as-published] [--api]
    client_updates_itself.py --release DIRECTORY

The second form is the gate of a release: the client people have now must take the
release in DIRECTORY, and the client in DIRECTORY must take the release after it.

CLIENT is a client package (.tar.gz) whose build number is INSTALLED. It runs
unprivileged and without a hub, against a stand-in for github.com that knows the
two releases and serves DIRECTORY as the files of vNEXT, under the exact names
they have there. With --as-published the files are those the publisher uploads.
The stand-in counts api.github.com as used up: its limit of 60 requests an hour
is shared by every machine behind one address, so an update cannot rely on it.
--api serves the list of releases there, for a client of 1278 that needs it.
"""
import argparse
import hashlib
import http.server
import json
import os
from pathlib import Path
import re
import shutil
import socket
import ssl
import subprocess
import sys
import tarfile
import tempfile
import threading
import time
import urllib.error
import urllib.request

ROOT = Path(__file__).resolve().parents[3]
HOSTS = ('github.com', 'api.github.com')
# A client of 1278 without a hub still asks under the former name of the
# repository, and github.com redirects that. With a hub it is told the present one.
REPOSITORY = re.compile('^/megamen32/(bezhands|gptadmin_opensource)(?=/)')
# The client waits 30 seconds after its start before the first check.
DEADLINE_S = 120


def certificate(folder: Path) -> Path:
    pem = folder / 'stand-in.pem'
    subprocess.run(['openssl', 'req', '-x509', '-newkey', 'rsa:2048', '-nodes', '-days', '2',
                    '-subj', '/CN=stand-in', '-addext', 'subjectAltName=' + ','.join('DNS:' + h for h in HOSTS),
                    '-keyout', str(folder / 'key'), '-out', str(folder / 'crt')],
                   check=True, capture_output=True)
    pem.write_bytes((folder / 'key').read_bytes() + (folder / 'crt').read_bytes())
    return pem


def answer(host: str, path: str, versions: list[int], files: dict[str, Path], api: bool) -> tuple[int, bytes]:
    if host == 'api.github.com':
        if not api or not re.match(r'/repos/[^/]+/[^/]+/releases\?', path):
            return 403, b'{"message":"API rate limit exceeded"}'
        rows = [{'tag_name': f'v{v}', 'name': f'Bez Hands v{v}', 'draft': False, 'prerelease': False,
                 'published_at': '2026-12-29T00:00:00Z'} for v in versions] if path.endswith('page=1') else []
        return 200, json.dumps(rows).encode()
    name = REPOSITORY.sub('', path).removeprefix(f'/releases/download/v{versions[0]}/')
    return (200, files[name].read_bytes()) if name in files else (404, b'Not Found')


def stand_in(pem: Path, versions: list[int], files: dict[str, Path], api: bool, seen: list[str]):
    context = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
    context.load_cert_chain(pem)

    class Proxy(http.server.BaseHTTPRequestHandler):
        protocol_version = 'HTTP/1.1'

        def do_CONNECT(self):
            host = self.path.rsplit(':', 1)[0]
            if host not in HOSTS:
                return self.send_error(502)
            self.send_response(200)
            self.end_headers()
            with context.wrap_socket(self.connection, server_side=True) as tls:
                request = tls.makefile('rb')
                while line := request.readline():
                    while request.readline().strip():
                        pass
                    path = line.split()[1].decode()
                    status, body = answer(host, path, versions, files, api)
                    seen.append(f'{status} {host}{path}')
                    tls.sendall(f'HTTP/1.1 {status} X\r\nContent-Length: {len(body)}\r\n\r\n'.encode() + body)
            self.close_connection = True

        def log_message(self, *_):
            pass

    server = http.server.ThreadingHTTPServer(('127.0.0.1', 0), Proxy)
    server.daemon_threads = True
    server.handle_error = lambda *_: None
    threading.Thread(target=server.serve_forever, daemon=True).start()
    return server


def unpack_client(package: Path, target: Path) -> str:
    with tarfile.open(package) as archive:
        member = next(m for m in archive if m.name.removeprefix('./') == 'bin/shellmcp')
        target.write_bytes(archive.extractfile(member).read())
    target.chmod(0o755)
    return hashlib.sha256(target.read_bytes()).hexdigest()


def previous_client(version: int, target: Path) -> int:
    """The published client package before `version`, and its build number."""
    for build in range(version - 1, version - 21, -1):
        url = f'https://github.com/megamen32/bezhands/releases/download/v{build}/bezhands-ubuntu-x64-client.tar.gz'
        try:
            with urllib.request.urlopen(url, timeout=60) as response:
                target.write_bytes(response.read())
            return build
        except urllib.error.HTTPError as error:
            if error.code != 404:
                raise
    raise SystemExit(f'no published client before {version}')


def release_gate(directory: Path) -> int:
    version = int((ROOT / 'VERSION').read_text())
    with tempfile.TemporaryDirectory() as folder:
        before = Path(folder, 'previous.tar.gz')
        installed = previous_client(version, before)
        # REMOVE_AFTER(1279): --as-published and --api with their code; a client of 1279 needs neither.
        former = ['--as-published', '--api'] if installed < 1279 else []
        checks = [subprocess.Popen([sys.executable, __file__, *map(str, row)]) for row in (
            [before, installed, version, directory, *former],
            [directory / 'bezhands-ubuntu-x64-client.tar.gz', version, version + 1, directory])]
        return max(check.wait() for check in checks)


def main() -> int:
    if sys.argv[1:2] == ['--release']:
        return release_gate(Path(sys.argv[2]))
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument('client', type=Path)
    parser.add_argument('installed', type=int)
    parser.add_argument('next', type=int)
    parser.add_argument('directory', type=Path)
    parser.add_argument('--as-published', action='store_true')
    parser.add_argument('--api', action='store_true')
    args = parser.parse_args()
    folder = Path(tempfile.mkdtemp(prefix='client-update-'))
    process = None
    try:
        files = {p.name: p for p in args.directory.iterdir() if p.is_file()}
        if args.as_published:
            sys.path.insert(0, str(ROOT))
            from tools import client_names_before_1279 as former
            files |= {p.name: p for p in former.write(args.directory, folder)}
        binary = folder / 'shellmcp'
        before = unpack_client(args.client, binary)
        inode = binary.stat().st_ino
        seen: list[str] = []
        server = stand_in(certificate(folder), [args.next, args.installed], files, args.api, seen)
        with socket.create_server(('127.0.0.1', 0)) as free:
            port = free.getsockname()[1]
        env = {'PATH': os.environ['PATH'], 'HOME': str(folder), 'TMPDIR': str(folder),
               'HTTPS_PROXY': f'http://127.0.0.1:{server.server_port}', 'SSL_CERT_FILE': str(folder / 'crt'),
               'SHELLMCP_HOST': '127.0.0.1', 'SHELLMCP_PORT': str(port), 'SHELLMCP_TOKEN': 'only-for-this-test',
               'SHELLMCP_IDENTITY_DIR': str(folder / 'identity'), 'SHELLMCP_SPOOL_DIR': str(folder / 'spool'),
               'SHELLMCP_OUTBOX_DIR': str(folder / 'outbox')}
        log = folder / 'client.log'
        process = subprocess.Popen([str(binary)], env=env, cwd=folder, stdout=log.open('wb'), stderr=subprocess.STDOUT)
        end = time.monotonic() + DEADLINE_S
        while time.monotonic() < end and process.poll() is None and 'self-repair:' not in log.read_text():
            time.sleep(0.5)
        try:
            process.wait(10)
        except subprocess.TimeoutExpired:
            pass
        lines = [line for line in log.read_text().splitlines() if 'self-repair' in line]
        replaced = binary.stat().st_ino != inode
        wanted = unpack_client(next(p for n, p in files.items() if n.startswith('bezhands-ubuntu-')
                                    and n.endswith('-client.tar.gz')), folder / 'wanted')
        installed_now = hashlib.sha256(binary.read_bytes()).hexdigest()
        ok = replaced and installed_now == wanted and process.poll() == 0
        print(json.dumps({'ok': ok, 'installed': args.installed, 'next': args.next, 'replaced': replaced,
                          'before': before[:12], 'now': installed_now[:12], 'exit': process.poll(),
                          'log': lines[-3:], 'requests': seen}, indent=1))
        return 0 if ok else 1
    finally:
        if process and process.poll() is None:
            process.kill()
        shutil.rmtree(folder, ignore_errors=True)


if __name__ == '__main__':
    raise SystemExit(main())
