"""Exercise the release CLI with filesystem fixtures and a local stand-in for gh."""
import hashlib
import io
import json
import os
from pathlib import Path
import subprocess
import tarfile

import pytest

from test_node_release_publisher import package


SOURCE = "1" * 40
PRIVATE = "3" * 40
VERSION = 1078
ROOT = Path(__file__).resolve().parents[1]

FAKE_GH = """#!/usr/bin/env python3
import hashlib, json, os, sys
from pathlib import Path

args = sys.argv[1:]
method = args[args.index('--method') + 1] if '--method' in args else 'GET'
endpoint = args[1]
state = Path(os.environ['FAKE_GH_STATE'])
fault = os.environ['FAKE_GH_FAULT']
source = '1' * 40
tag = 'v1078'
release = {'id': 42, 'tag_name': tag, 'name': 'Bez Hands ' + tag, 'draft': True}
if endpoint == 'graphql':
    response = {'data': {'repository': {'latestRelease': {'tagName': 'v1077'}}}}
elif '/git/commits/' in endpoint:
    response = {'sha': source, 'message': 'Release\\n\\nSource-Commit: ' + '3' * 40}
elif endpoint.endswith('/git/ref/heads/main'):
    response = {'object': {'sha': source}}
elif endpoint.endswith('/actions/runs/123'):
    response = {'name': 'Public Product CI', 'head_sha': source, 'event': 'push',
                'head_branch': 'main', 'status': 'completed', 'conclusion': 'success',
                'path': '.github/workflows/public-ci.yml'}
elif '/actions/runs/123/jobs?' in endpoint:
    response = {'jobs': [{'name': name, 'conclusion': 'success'} for name in
                ('Public product CI gate', 'Verify both macOS ShellMCP release packages')]}
elif endpoint.endswith('/git/matching-refs/tags/' + tag):
    response = [{'ref': 'refs/tags/' + tag, 'object': {'type': 'commit', 'sha': source}}] \\
        if (state / 'tag').exists() else []
elif endpoint.endswith('/git/refs') and method == 'POST':
    (state / 'tag').touch()
    response = {}
elif endpoint.endswith('/releases?per_page=100'):
    sys.exit(0)  # gh --jq produces no lines for an empty list.
elif endpoint.endswith('/releases') and method == 'POST':
    response = release
elif endpoint.startswith('https://uploads.github.com/') and method == 'POST':
    data = Path(args[args.index('--input') + 1])
    raw = data.read_bytes()
    response = {'id': int(hashlib.sha256(data.name.encode()).hexdigest()[:12], 16),
                'name': data.name, 'size': len(raw), 'digest': 'sha256:' + hashlib.sha256(raw).hexdigest()}
    (state / ('asset-' + data.name)).write_text(json.dumps(response))
elif endpoint.endswith('/releases/42'):
    assets = [json.loads(p.read_text()) for p in sorted(state.glob('asset-*'))]
    if method == 'PATCH':
        (state / 'published').touch()
        release['draft'] = False
    elif method == 'GET':
        (state / 'draft-read').touch()
        if fault == 'missing':
            assets.pop()
        elif fault == 'duplicate':
            assets.append(dict(assets[0]))
        elif fault == 'extra':
            assets.append(dict(assets[0], name='extra.bin', id=999))
        elif fault == 'size':
            assets[0]['size'] += 1
        elif fault == 'digest':
            assets[0]['digest'] = 'sha256:' + '0' * 64
        elif fault == 'asset_id':
            assets[0]['id'] += 1
        elif fault == 'not_draft':
            release['draft'] = False
    else:
        sys.exit(2)
    response = dict(release, assets=assets)
else:
    sys.exit(2)
print(json.dumps(response))
"""


@pytest.fixture
def candidate(tmp_path):
    entries = []
    for platform, extension in [('windows', 'zip'), ('macos', 'tar.gz'),
                                ('ubuntu', 'tar.gz'), ('android', 'tar.gz')]:
        for arch in ['x64', 'arm64']:
            for edition in ['full', 'client']:
                name = f'bezhands-{platform}-{arch}-{edition}.{extension}'
                path = tmp_path / name
                if platform == 'macos' and edition == 'client':
                    cpu = {'x64': 0x01000007, 'arm64': 0x0100000C}[arch]
                    with tarfile.open(path, 'w:gz') as archive:
                        for member, data in {
                            'bin/shellmcp': b'\xcf\xfa\xed\xfe' + cpu.to_bytes(4, 'little'),
                            'README.txt': f'GPTAdmin {VERSION} for macos/{arch} (client)\n'.encode(),
                        }.items():
                            info = tarfile.TarInfo(member)
                            info.mode, info.size = 0o755, len(data)
                            archive.addfile(info, io.BytesIO(data))
                else:
                    path.write_bytes(name.encode())
                entries.append(dict(file=name, platform=platform, arch=arch, edition=edition,
                                    size=path.stat().st_size, sha256=hashlib.sha256(path.read_bytes()).hexdigest()))
    node_entries = []
    for platform in ['linux', 'darwin']:
        for arch in ['amd64', 'arm64']:
            path = package(tmp_path, arch, platform, git_commit=SOURCE, build_version=VERSION)
            node_entries.append(dict(file=path.name, platform=platform, arch=arch,
                                     sha256=hashlib.sha256(path.read_bytes()).hexdigest()))
    (tmp_path / 'bezhands-release-matrix.json').write_text(json.dumps(dict(
        schema='gptadmin.release-matrix/v2', git_commit=SOURCE, build_version=VERSION,
        artifacts=entries, node_artifacts=node_entries)))
    (tmp_path / 'bezhands-checksums.txt').write_text(''.join(f"{e['sha256']}  {e['file']}\n" for e in entries))
    gh = tmp_path / 'gh'
    gh.write_text(FAKE_GH)
    gh.chmod(0o755)
    return tmp_path


@pytest.mark.parametrize('fault', ['none', 'missing', 'duplicate', 'extra', 'size',
                                  'digest', 'asset_id', 'not_draft'])
def test_publication_requires_exact_remote_draft(candidate, fault):
    result = subprocess.run(
        ['python3', str(ROOT / 'tools/publish_full_release.py'),
         '--directory', str(candidate), '--node-directory', str(candidate),
         '--source', SOURCE, '--private-source', PRIVATE, '--version', str(VERSION),
         '--ci-run', '123', '--node-release', 'withheld'],
        env={**os.environ, 'PATH': f"{candidate}:{os.environ['PATH']}",
             'FAKE_GH_STATE': str(candidate), 'FAKE_GH_FAULT': fault},
        capture_output=True, text=True, timeout=30,
    )
    if fault == 'none':
        assert result.returncode == 0, result.stderr
        assert (candidate / 'published').is_file()
    else:
        assert not (candidate / 'published').exists(), 'invalid draft was published'
        assert result.returncode != 0 and 'draft release identity or asset closure' in result.stderr, result.stderr
    assert (candidate / 'draft-read').is_file()
