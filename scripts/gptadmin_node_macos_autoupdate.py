#!/usr/bin/env python3
"""Per-user updater for the immutable public GPTAdmin Node channel."""
import hashlib
import http.client
import json
import os
from pathlib import Path
import platform
import subprocess
import sys
import tempfile
import time
import urllib.parse
import urllib.request

# Both native package closures already contain this sibling. Do not write a
# Python cache into the verified installed package just to read pure rules.
saved_bytecode = sys.dont_write_bytecode
try:
    sys.dont_write_bytecode = True
    from gptadmin_node_autoupdate import (
        MAX_COMPLETE_RELEASE_INDEX_BYTES, MAX_COMPLETE_RELEASE_PAGES, adjacent_fleet_release, full_package_name,
        full_release_identity, one_published_release, validate_complete_release_rows, write_last_check)
finally:
    sys.dont_write_bytecode = saved_bytecode

REPO = 'megamen32/bezhands'
ROOT = Path(os.environ.get('GPTADMIN_NODE_MACOS_ROOT', Path.home() / 'Library/Application Support/GPTAdmin/Node'))
RELEASE_PAGE_SIZE = 20
MAX_RELEASE_PAGES = 5
MAX_RELEASE_PAGE_BYTES = 2 * 1024**2
MAX_RELEASE_INDEX_BYTES = MAX_RELEASE_PAGES * MAX_RELEASE_PAGE_BYTES
API = f'https://api.github.com/repos/{REPO}/releases?per_page={RELEASE_PAGE_SIZE}'
ALLOWED_HOSTS = {'api.github.com', 'github.com', 'release-assets.githubusercontent.com', 'objects.githubusercontent.com'}

def arch():
    value = platform.machine().lower()
    if value in ('arm64', 'aarch64'): return 'arm64'
    if value in ('x86_64', 'amd64'): return 'amd64'
    raise ValueError('unsupported macOS architecture')

def public_url(url):
    parsed = urllib.parse.urlsplit(url)
    if (parsed.scheme != 'https' or parsed.username or parsed.password or parsed.fragment
            or parsed.port not in (None, 443) or parsed.hostname not in ALLOWED_HOSTS):
        raise ValueError('unapproved release URL')

class PublicRedirect(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, request, response, code, message, headers, url):
        public_url(url)
        return super().redirect_request(request, response, code, message, headers, url)

def fetch(url, limit):
    public_url(url)
    request = urllib.request.Request(url, headers={'User-Agent':'gptadmin-node-macos-updater/1'})
    opener = urllib.request.build_opener(PublicRedirect())
    with opener.open(request, timeout=20) as response:
        data = response.read(limit + 1)
    if len(data) > limit: raise ValueError('release response exceeds limit')
    return data

def release_index(*, require_complete=False):
    # Preserve the 100-release selection window without requiring its entire
    # asset metadata to fit in one response. Never select from a partial scan.
    releases = []
    total_bytes = 0
    page_budget, byte_budget = ((MAX_COMPLETE_RELEASE_PAGES, MAX_COMPLETE_RELEASE_INDEX_BYTES) if require_complete
                                else (MAX_RELEASE_PAGES, MAX_RELEASE_INDEX_BYTES))
    for page in range(1, page_budget + 1):
        url = API + f'&page={page}'
        # Retry only this incomplete read once; never retry installation.
        try:
            raw = fetch(url, MAX_RELEASE_PAGE_BYTES)
        except http.client.IncompleteRead:
            raw = fetch(url, MAX_RELEASE_PAGE_BYTES)
        total_bytes += len(raw)
        if total_bytes > byte_budget:
            raise ValueError('public Node release index exceeds aggregate byte limit')
        rows = json.loads(raw)
        if (not isinstance(rows, list) or len(rows) > RELEASE_PAGE_SIZE
                or any(not isinstance(row, dict) for row in rows)):
            raise ValueError('invalid public Node release index page')
        releases.extend(rows)
        if len(rows) < RELEASE_PAGE_SIZE:
            break
    else:
        if require_complete:
            raise ValueError('published Node release index is incomplete within its page budget')
    if require_complete:
        validate_complete_release_rows(releases)
    return json.dumps(releases, separators=(',', ':'), ensure_ascii=False).encode()

def next_fleet_release(installed_version):
    """The next step of a Mac that missed a release. A version accepts only the one
    before it, so the complete history names the step, never the newest release."""
    rows = one_published_release(json.loads(release_index(require_complete=True)), installed_version)
    tag = rows[0]['tag_name']
    version = int(tag[1:])
    source, sha, size = full_release_identity(tag, version, arch(), time.monotonic()+90, platform='darwin')
    name = full_package_name('darwin', arch())
    asset = {'name': name, 'digest': 'sha256:' + sha, 'size': size,
             'browser_download_url': f'https://github.com/{REPO}/releases/download/{tag}/{name}'}
    return {'tag_name': tag, 'build_version': version, 'assets': [asset]}, asset, source, False

def ensure_service():
    """Restore the Node service when a lifecycle operation left it unloaded.

    A failed install, drain or one-shot reload can boot the service out and
    never bring it back; the public origin then answers 502 while the package
    and the identity stay intact. The updater owns that service, so it puts it
    back before it looks at releases.
    """
    from gptadmin_node_macos_manage import bootstrap_if_unloaded, loaded, roots
    _, plist = roots()
    if not plist.is_file():
        return False
    try:
        if loaded(plist):
            return False
    except OSError:
        return False
    return bootstrap_if_unloaded(plist)

def full_unloaded():
    from gptadmin_node_macos_manage import loaded, roots
    _, plist = roots()
    return plist.is_file() and not loaded(plist)

def update():
    state = json.loads((ROOT / 'state.json').read_text())
    config = json.loads((ROOT / 'autoupdate.json').read_text())
    if config.get('enabled') is not True: raise ValueError('automatic updates are disabled')
    restored = ensure_service()
    installed_version = state['build_version']
    if config.get('channel', 'stable') not in ('stable', 'fleet'):
        raise ValueError('unknown macOS Full update channel')
    release, asset, source, _ = (
        adjacent_fleet_release(arch(), time.monotonic()+90, installed_version, state['git_commit'], 'darwin')
        or next_fleet_release(installed_version))
    version = release['build_version']
    if version < installed_version: raise ValueError('public release is older than installed Node')
    if version == installed_version:
        if state['git_commit'] != source:
            raise ValueError('same Node build version has a different source')
        print(json.dumps({'updated':False,'reason':'already_current','build_version':version,
                          'service_restored':restored})); return
    identity_path = ROOT / 'config/node-identity.json'
    identity_before = hashlib.sha256(identity_path.read_bytes()).digest() if identity_path.is_file() else None
    url = asset['browser_download_url']
    with tempfile.TemporaryDirectory(prefix='node-update-',dir=ROOT) as tmp:
        package=Path(tmp)/asset['name']; package.write_bytes(fetch(url,128*1024*1024))
        if (hashlib.sha256(package.read_bytes()).hexdigest() != asset['digest'][7:]
                or asset.get('size') is not None and package.stat().st_size != asset['size']):
            raise ValueError('release asset digest mismatch')
        from gptadmin_node_macos_manage import validate_package
        stage=Path(tmp)/'verify'; manifest=validate_package(package,stage)
        if manifest['build_version'] != version or manifest['git_commit'] != source:
            raise ValueError('release tag does not bind package manifest')
        manager=Path(__file__).with_name('gptadmin_node_macos_manage.py')
        subprocess.run([sys.executable,str(manager),'install','--package',str(package)],check=True,timeout=300)
    identity_preserved = (hashlib.sha256(identity_path.read_bytes()).digest() == identity_before
                          if identity_before is not None and identity_path.is_file()
                          else False if identity_before is not None else None)
    print(json.dumps({'updated':True,'build_version':version,'identity_preserved':identity_preserved}))

def main():
    """One check, and its result for the node that started it."""
    try:
        update()
    except Exception as error:
        write_last_check(ROOT / 'last-check.json', str(error) or type(error).__name__)
        # launchd starts a failed check again at once. That is for a Full that an
        # install left unloaded; a running Full asks for the next check itself.
        if full_unloaded():
            raise
        print(f'{type(error).__name__}: {error}', file=sys.stderr)
        return
    write_last_check(ROOT / 'last-check.json', '')


if __name__=='__main__':
    main()
