import json
import os
from pathlib import Path
import re
import subprocess
import sys
import threading
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from zipfile import ZIP_DEFLATED, ZipFile

import yaml


ROOT = Path(__file__).resolve().parents[1]
WORKFLOW = ROOT / '.github/workflows/nightly-node.yml'


def test_gate_uses_auth_only_for_github_api_and_accepts_fake_github(tmp_path):
    archive = tmp_path / 'artifact.zip'
    with ZipFile(archive, 'w', ZIP_DEFLATED) as bundle:
        bundle.writestr('tested-source.txt', 'old-source\n')
    requests = []

    class Handler(BaseHTTPRequestHandler):
        def do_GET(self):
            requests.append((self.path, self.headers.get('Authorization')))
            if self.path.endswith('/runs?per_page=100'):
                body = json.dumps({'workflow_runs': [{'id': 4, 'status': 'completed',
                    'conclusion': 'success', 'run_number': 3, 'artifacts_url':
                    f'http://127.0.0.1:{self.server.server_port}/artifacts'}]}).encode()
            elif self.path == '/artifacts':
                body = json.dumps({'artifacts': [{'name': 'nightly-tested-source',
                    'expired': False, 'archive_download_url':
                    f'http://127.0.0.1:{self.server.server_port}/download'}]}).encode()
            elif self.path == '/download':
                self.send_response(302)
                self.send_header('Location', f'http://127.0.0.1:{archive_server.server_port}/artifact.zip')
                self.end_headers()
                return
            else:
                body = archive.read_bytes()
            self.send_response(200)
            self.end_headers()
            self.wfile.write(body)

        def log_message(self, *_):
            pass

    class ArchiveHandler(Handler):
        def do_GET(self):
            requests.append(('archive', self.headers.get('Authorization')))
            body = archive.read_bytes()
            self.send_response(200)
            self.end_headers()
            self.wfile.write(body)

    api_server = ThreadingHTTPServer(('127.0.0.1', 0), Handler)
    archive_server = ThreadingHTTPServer(('127.0.0.1', 0), ArchiveHandler)
    threads = [threading.Thread(target=server.serve_forever, daemon=True)
               for server in (api_server, archive_server)]
    for thread in threads:
        thread.start()
    try:
        env = {**os.environ, 'GH_TOKEN': 'fake-token', 'GH_REPOSITORY': 'owner/repo',
               'GH_RUN_ID': '5', 'GH_API_URL': f'http://127.0.0.1:{api_server.server_port}',
               'GITHUB_OUTPUT': str(tmp_path / 'output'),
               'GITHUB_STEP_SUMMARY': str(tmp_path / 'summary')}
        subprocess.run([sys.executable, str(ROOT / 'tools/ci_nightly_gate.py')],
                       cwd=ROOT, env=env, check=True, capture_output=True, text=True)
    finally:
        (ROOT / 'tested-source.txt').unlink(missing_ok=True)
        for server in (api_server, archive_server):
            server.shutdown()
            server.server_close()
    assert requests == [
        ('/repos/owner/repo/actions/workflows/nightly-node.yml/runs?per_page=100', 'Bearer fake-token'),
        ('/artifacts', 'Bearer fake-token'),
        ('/download', 'Bearer fake-token'),
        ('archive', None),
    ]


def test_every_tee_pipeline_returns_failure_when_its_command_fails(tmp_path):
    workflow = yaml.load(WORKFLOW.read_text(), Loader=yaml.BaseLoader)
    pipelines = [step['run'] for job in workflow['jobs'].values() for step in job.get('steps', [])
                 if 'run' in step and '| tee' in step['run']]
    assert pipelines
    for index, script in enumerate(pipelines):
        strict = '\n'.join(line for line in script.splitlines() if 'set -euo pipefail' in line)
        env = {**os.environ, 'RUNNER_TEMP': str(tmp_path), 'GITHUB_OUTPUT': str(tmp_path / 'out')}
        result = subprocess.run(['bash', '-e', '-c', strict + '\nfalse | tee /dev/null'],
                                cwd=ROOT, env=env, capture_output=True, text=True)
        assert result.returncode != 0, f'pipeline {index} hid failure from tee'


def test_release_download_chooses_latest_stable_v_tag_with_fake_gh(tmp_path):
    workflow = yaml.load(WORKFLOW.read_text(), Loader=yaml.BaseLoader)
    step = next(step for step in workflow['jobs']['measure']['steps']
                if step.get('name') == 'Download the last stable Linux amd64 package')
    script = step['run']
    script = re.sub(r'gh release download .*', 'printf \'%s\\n\' "$tag" > "$RESULT"', script)
    fake_bin = tmp_path / 'bin'
    fake_bin.mkdir()
    fake_gh = fake_bin / 'gh'
    fake_gh.write_text('#!/bin/sh\nprintf \'%s\\n\' \'[{"tag_name":"v1278","draft":false,"prerelease":false},{"tag_name":"v1280","draft":false,"prerelease":false},{"tag_name":"v1277","draft":true,"prerelease":false}]\'\n')
    fake_gh.chmod(0o755)
    (tmp_path / 'VERSION').write_text('1279\n')
    result_path = tmp_path / 'selected-tag'
    env = {**os.environ, 'PATH': f'{fake_bin}:{os.environ["PATH"]}',
           'GH_REPOSITORY': 'owner/repo', 'GH_TOKEN': 'fake-token', 'RESULT': str(result_path)}
    result = subprocess.run(['bash', '-e', '-c', script], cwd=tmp_path, env=env,
                            capture_output=True, text=True)
    assert result.returncode == 0, result.stderr
    assert result_path.read_text().strip() == 'v1278'


def test_scheduled_source_is_latest_release_branch_and_falls_back_to_main(tmp_path):
    workflow = yaml.load(WORKFLOW.read_text(), Loader=yaml.BaseLoader)
    gate = next(step for step in workflow['jobs']['gate']['steps'] if step.get('id') == 'gate')
    assert gate['run'] == 'python3 tools/ci_nightly_gate.py'
    assert 'run' not in gate['env']
    script = next(step['run'] for step in workflow['jobs']['gate']['steps']
                  if step.get('name') == 'Select nightly source branch')
    assert 'target="${target:-main}"' in script
    fake_bin = tmp_path / 'bin'
    fake_bin.mkdir()
    fake_git = fake_bin / 'git'
    fake_git.write_text('#!/bin/sh\nprintf "%s\\n" "$FAKE_REFS"\n')
    fake_git.chmod(0o755)
    def selected(refs, event='schedule', pr_sha=''):
        output = tmp_path / 'output'
        output.unlink(missing_ok=True)
        env = {**os.environ, 'PATH': f'{fake_bin}:{os.environ["PATH"]}',
               'FAKE_REFS': refs, 'GH_EVENT': event, 'GH_PR_SHA': pr_sha,
               'GITHUB_OUTPUT': str(output)}
        result = subprocess.run(['bash', '-e', '-c', script], env=env,
                                 capture_output=True, text=True)
        assert result.returncode == 0, result.stderr
        return output.read_text().strip()
    assert selected('aaa\trefs/heads/release/1278\nbbb\trefs/heads/release/1279\n') == 'target=release/1279'
    assert selected('') == 'target=main'
    assert selected('', 'pull_request', 'pr-head-sha') == 'target=pr-head-sha'


def test_report_job_has_repository_files_for_summary_script():
    workflow = yaml.load(WORKFLOW.read_text(), Loader=yaml.BaseLoader)
    steps = workflow['jobs']['report']['steps']
    checkout = next(step for step in steps if step.get('uses', '').startswith('actions/checkout@'))
    assert checkout['with']['ref'] == '${{ needs.gate.outputs.source }}'
    assert (ROOT / 'tools/ci_nightly_summary.py').is_file()
