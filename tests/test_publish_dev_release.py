"""Publication of one dev build against a fake GitHub release store."""
import hashlib
import json
import os
from pathlib import Path
import subprocess
import sys
import tarfile
import tempfile
import unittest
from unittest.mock import patch

import yaml

from scripts import gptadmin_node_autoupdate as update
from tests.test_node_release_publisher import package
from tools import publish_dev_release as publisher

ROOT = Path(__file__).resolve().parents[1]
A, B, C = 'a' * 40, 'b' * 40, 'c' * 40
REPO, REPO_ID = 'megamen32/bezhands', 1235588595


def row(tag, **changes):
    return {'id': abs(hash(tag)) % 10**9, 'tag_name': tag, 'name': 'Bez Hands ' + tag, 'draft': False,
            'prerelease': '-dev.' in tag, 'published_at': '2026-12-24T00:00:00Z', 'assets': [], **changes}


def dev(version, number, source, **changes):
    return row(f'v{version}-dev.{number}-{source[:12]}', **changes)


class RuleTests(unittest.TestCase):
    def test_number_grows_within_a_version_and_restarts_for_the_next(self):
        rows = [dev(1277, 9, A), dev(1277, 10, B), row('v1276')]
        self.assertEqual(publisher.next_dev_tag(rows, 1277, C), 'v1277-dev.11-' + C[:12])
        self.assertEqual(publisher.next_dev_tag(rows, 1278, C), 'v1278-dev.1-' + C[:12])

    def test_published_source_or_finished_version_needs_no_new_build(self):
        self.assertIsNone(publisher.next_dev_tag([dev(1277, 2, A)], 1277, A))
        self.assertIsNone(publisher.next_dev_tag([row('v1277')], 1277, A))
        self.assertIsNone(publisher.next_dev_tag([row('v1278')], 1277, A))

    def test_only_the_newest_builds_of_an_unfinished_version_stay(self):
        rows = [dev(1277, n, A) for n in (1, 2, 3, 10)] + [dev(1276, 7, B), row('v1276'), row('v1275')]
        self.assertEqual([r['tag_name'] for r in publisher.stale_dev_releases(rows, keep=3)],
                         [dev(1277, 1, A)['tag_name'], dev(1276, 7, B)['tag_name']])


class FakeGitHub:
    def __init__(self, rows, compare='ahead'):
        self.rows, self.compare, self.calls = rows, compare, []

    def __call__(self, *args):
        path = args[1].split('?')[0].replace(f'repos/{publisher.REPOSITORY}/', '')
        method = args[args.index('--method') + 1] if '--method' in args else 'GET'
        fields = dict(value.split('=', 1) for flag, value in zip(args, args[1:]) if flag in ('-f', '-F'))
        fields.update({k: v == 'true' for k, v in fields.items() if v in ('true', 'false') and k != 'make_latest'})
        self.calls.append((method, path))
        if path.startswith('compare/'):
            return json.dumps({'status': self.compare}).encode()
        if path.startswith('https://uploads'):
            data = Path(args[args.index('--input') + 1]).read_bytes()
            asset = {'name': args[1].split('name=')[1], 'size': len(data),
                     'digest': 'sha256:' + hashlib.sha256(data).hexdigest()}
            self.release(path.split('/')[-2])['assets'].append(asset)
            return json.dumps(asset).encode()
        if method == 'GET':
            return json.dumps(self.rows).encode()
        if method == 'POST':
            self.rows.insert(0, {'id': 77, 'assets': [], **fields})
            return json.dumps(self.rows[0]).encode()
        if method == 'PATCH':
            self.release(path.split('/')[-1]).update(fields)
            return json.dumps(self.release(path.split('/')[-1])).encode()
        if path.startswith('releases/'):
            self.rows.remove(self.release(path.split('/')[-1]))
        return b''

    def release(self, identity):
        return next(r for r in self.rows if str(r['id']) == identity)


class PublishTests(unittest.TestCase):
    def publish(self, github):
        with tempfile.TemporaryDirectory() as temp:
            for platform in ('linux', 'darwin'):
                for arch in ('amd64', 'arm64'):
                    path = Path(temp) / f'bezhands-full-{platform}-{arch}.tar.gz'
                    path.write_bytes((platform + arch).encode())
                    Path(str(path) + '.sha256').write_text(publisher.node.digest(path) + '  ' + path.name + '\n')
            with patch.object(publisher.node, 'gh', github), \
                    patch.object(publisher.node, 'verify_package', return_value={'build_version': 1277}):
                return publisher.publish(Path(temp), C, 1277, confirm=lambda: None)

    def test_published_build_is_selected_by_a_dev_node_and_old_ones_are_removed(self):
        github = FakeGitHub([dev(1277, n, A if n < 4 else B) for n in (4, 3, 2)] + [row('v1276')])
        tag = self.publish(github)
        self.assertEqual(tag, 'v1277-dev.5-' + C[:12])
        chosen = update.select_dev_update(github.rows, 1277, dev(1277, 4, B)['tag_name'])
        self.assertEqual(chosen['tag_name'], tag)
        self.assertEqual({a['name'] for a in chosen['assets']} >= {
            'bezhands-release-matrix.json', 'bezhands-full-linux-amd64.tar.gz'}, True)
        self.assertEqual([r['tag_name'].split('-')[1] for r in github.rows if r['prerelease']],
                         ['dev.5', 'dev.4', 'dev.3'])
        self.assertIn(('DELETE', 'git/refs/tags/' + dev(1277, 2, A)['tag_name']), github.calls)

    def test_source_behind_the_newest_build_is_not_published(self):
        github = FakeGitHub([dev(1277, 4, B)], compare='behind')
        self.assertIsNone(self.publish(github))
        self.assertEqual({method for method, _ in github.calls}, {'GET'})

    def test_draft_of_an_interrupted_run_is_replaced(self):
        github = FakeGitHub([dev(1277, 4, C, draft=True)])
        self.assertEqual(self.publish(github), 'v1277-dev.1-' + C[:12])
        self.assertEqual(len(github.rows), 1)


GH_COMMAND = """#!{python}
import json, pathlib, shutil, sys
sys.path.insert(0, {root!r})
from tests.test_publish_dev_release import FakeGitHub
store = pathlib.Path({store!r})
github = FakeGitHub(json.loads((store / 'rows.json').read_text()))
endpoint = sys.argv[sys.argv.index('GET') + 1] if 'GET' in sys.argv else ''
owner = {{'full_name': {repo!r}, 'id': {repo_id}}}
if endpoint.endswith('/actions/runs/7'):
    print(json.dumps({{'id': 7, 'run_attempt': 2, 'head_sha': {source!r}, 'head_branch': 'set/1277-9',
        'name': 'Public Product CI', 'path': '.github/workflows/public-ci.yml', 'event': 'workflow_dispatch',
        'status': 'completed', 'conclusion': 'success', 'repository': owner, 'head_repository': owner}}))
    sys.exit(0)
if endpoint.endswith('/git/ref/heads/release/1277'):
    moved = (store / 'advance-branch-on-upload').exists() and any(r['assets'] for r in github.rows)
    print(json.dumps({{'ref': 'refs/heads/release/1277', 'object': {{'sha': {other!r} if moved else {source!r}}}}}))
    sys.exit(0)
sys.stdout.buffer.write(github(*sys.argv[1:]))
(store / 'rows.json').write_text(json.dumps(github.rows))
if '--input' in sys.argv:
    shutil.copy(sys.argv[sys.argv.index('--input') + 1], store)
"""


class CommandTests(unittest.TestCase):
    """The command CI runs, as a process, with real packages and a `gh` that keeps a store."""

    def run_command(self, *options, advance_branch_on_upload=False):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        packages, store, bin_dir = (Path(temp.name) / name for name in ('packages', 'store', 'bin'))
        for directory in (packages, store, bin_dir):
            directory.mkdir()
        for platform in ('linux', 'darwin'):
            for arch in ('amd64', 'arm64'):
                package(packages, arch, platform, git_commit=C, build_version=1277)
        (store / 'rows.json').write_text(json.dumps([dev(1277, n, A) for n in (4, 3, 2)] + [row('v1276')]))
        if advance_branch_on_upload:
            (store / 'advance-branch-on-upload').touch()
        gh = bin_dir / 'gh'
        gh.write_text(GH_COMMAND.format(python=sys.executable, root=str(ROOT), store=str(store),
                                       repo=REPO, repo_id=REPO_ID, source=C, other=B))
        gh.chmod(0o755)
        result = subprocess.run(
            [sys.executable, str(ROOT / 'tools/publish_dev_release.py'), '--directory', str(packages),
             '--source', C, '--version', '1277', '--ci-run-id', '7', '--ci-attempt', '2', *options],
            env={**os.environ, 'PATH': f'{bin_dir}{os.pathsep}{os.environ["PATH"]}',
                 'GITHUB_REPOSITORY': REPO, 'GITHUB_REPOSITORY_ID': str(REPO_ID),
                 'GITHUB_REF_NAME': 'release/1277'},
            capture_output=True, text=True, timeout=60, check=False)
        return result, json.loads((store / 'rows.json').read_text()), store

    def test_published_files_are_a_valid_release_for_the_consumer(self):
        result, rows, store = self.run_command('--keep', '2')
        self.assertEqual(result.returncode, 0, result.stderr)
        published = rows[0]
        self.assertEqual((published['tag_name'], published['draft'], published['prerelease']),
                         ('v1277-dev.5-' + C[:12], False, True))
        expected = {'bezhands-full-' + os_name + '-' + arch + '.tar.gz' + suffix
                    for os_name in ('linux', 'darwin') for arch in ('amd64', 'arm64')
                    for suffix in ('', '.sha256')}
        self.assertEqual({asset['name'] for asset in published['assets']},
                         expected | {'bezhands-release-matrix.json'})
        self.assertEqual([r['tag_name'].split('-')[1] for r in rows if r['prerelease']], ['dev.5', 'dev.4'])
        matrix = json.loads((store / 'bezhands-release-matrix.json').read_text())
        self.assertEqual((matrix['git_commit'], matrix['build_version'], len(matrix['node_artifacts'])), (C, 1277, 4))
        for entry in matrix['node_artifacts']:
            downloaded = store / entry['file']
            self.assertEqual(hashlib.sha256(downloaded.read_bytes()).hexdigest(), entry['sha256'])
            with tarfile.open(downloaded) as archive:
                self.assertEqual(json.load(archive.extractfile('manifest.json'))['git_commit'], C)

    def test_retention_outside_the_supported_range_changes_nothing(self):
        for value in ('0', '6', 'all'):
            with self.subTest(value):
                result, rows, _ = self.run_command('--keep', value)
                self.assertEqual(result.returncode, 2)
                self.assertIn('1 to 5', result.stderr)
                self.assertEqual(len(rows), 4)

    def test_ref_advance_during_upload_does_not_publish_or_prune(self):
        result, rows, _ = self.run_command(advance_branch_on_upload=True)
        self.assertNotEqual(result.returncode, 0)
        self.assertIn('release/1277 is now at', result.stderr)
        self.assertEqual([r['tag_name'] for r in rows], [dev(1277, n, A)['tag_name'] for n in (4, 3, 2)] + ['v1276'])

    def test_superseded_attempt_does_not_publish(self):
        result, rows, _ = self.run_command('--ci-attempt', '1')
        self.assertNotEqual(result.returncode, 0)
        self.assertIn('attempt changed', result.stderr)
        self.assertEqual(len(rows), 4)


class WorkflowTests(unittest.TestCase):
    def test_only_the_dev_publication_workflow_may_write(self):
        workflows = ROOT / '.github/workflows'
        ci = yaml.safe_load((workflows / 'public-ci.yml').read_text())
        self.assertNotIn('dev-release', ci['jobs'])
        grants = [ci.get('permissions') or {}] + [job.get('permissions') or {} for job in ci['jobs'].values()]
        self.assertNotIn('write', [value for grant in grants if isinstance(grant, dict) for value in grant.values()])
        self.assertNotIn('publish_dev_release', (workflows / 'public-ci.yml').read_text())
        writers = [path.name for path in workflows.glob('*.yml') if 'publish_dev_release.py' in path.read_text()]
        self.assertEqual(writers, ['publish-dev-release.yml'])
        flow = yaml.safe_load((workflows / 'publish-dev-release.yml').read_text())
        self.assertEqual(list(flow[True]), ['workflow_dispatch'])
        self.assertEqual(list(flow[True]['workflow_dispatch']['inputs']), ['ci_run_id'])
        self.assertEqual(flow['permissions'], {'contents': 'read', 'actions': 'read'})
        job = flow['jobs']['publish']
        self.assertEqual(job['permissions']['contents'], 'write')
        self.assertIn("startsWith(github.ref, 'refs/heads/release/')", job['if'])
        text = (workflows / 'publish-dev-release.yml').read_text()
        self.assertIn('tools/dev_publish_decision.py', text)
        self.assertEqual(job['needs'], ['preflight'])
        (download,) = [step for step in job['steps'] if 'download-artifact' in step.get('uses', '')]
        self.assertEqual(download['with']['pattern'],
                         'gptadmin-node-*-*-${{ needs.preflight.outputs.source }}-${{ needs.preflight.outputs.attempt }}')
        self.assertLess(text.index('dev_publish_decision.py'), text.index('download-artifact'))


if __name__ == '__main__':
    unittest.main()
