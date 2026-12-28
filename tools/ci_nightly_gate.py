"""Run a release nightly only when its source commit has advanced."""

import json
import os
from pathlib import Path
import subprocess
from urllib.parse import urlsplit
import urllib.request
import zipfile
from io import BytesIO


def request(url: str, token: str, api_origin: str) -> bytes:
    headers = {'Accept': 'application/vnd.github+json'}
    if urlsplit(url)[:2] == urlsplit(api_origin)[:2]:
        headers.update({'Authorization': 'Bearer ' + token,
                        'X-GitHub-Api-Version': '2022-11-28'})
    req = urllib.request.Request(url, headers=headers)

    class SafeRedirect(urllib.request.HTTPRedirectHandler):
        def redirect_request(self, request, response, code, message, headers, new_url):
            redirected = super().redirect_request(request, response, code, message, headers, new_url)
            if redirected and urlsplit(request.full_url)[:2] != urlsplit(new_url)[:2]:
                redirected.remove_header('Authorization')
            return redirected

    opener = urllib.request.build_opener(SafeRedirect)
    with opener.open(req, timeout=20) as response:
        return response.read()


def previous_source(api: str, token: str, workflow_path: str, current_run: str) -> str | None:
    payload = json.loads(request(api + '/actions/workflows/' + workflow_path + '/runs?per_page=100', token, api))
    runs = [run for run in payload.get('workflow_runs', [])
            if str(run.get('id')) != current_run and run.get('status') == 'completed'
            and run.get('conclusion') == 'success']
    if not runs:
        return None
    runs.sort(key=lambda run: run.get('run_number', 0), reverse=True)
    artifacts = json.loads(request(runs[0]['artifacts_url'], token, api)).get('artifacts', [])
    artifact = next((item for item in artifacts if item.get('name') == 'nightly-tested-source'
                     and not item.get('expired')), None)
    if artifact is None:
        return None
    archive = zipfile.ZipFile(BytesIO(request(artifact['archive_download_url'], token, api)))
    return archive.read('tested-source.txt').decode().strip()


def main() -> None:
    source = subprocess.check_output(['git', 'rev-parse', 'HEAD'], text=True).strip()
    api = os.environ.get('GH_API_URL', 'https://api.github.com') + '/repos/' + os.environ['GH_REPOSITORY']
    old = previous_source(api, os.environ['GH_TOKEN'], '.github/workflows/nightly-node.yml',
                          os.environ['GH_RUN_ID'])
    should_run = old != source
    Path('tested-source.txt').write_text(source + '\n')
    with open(os.environ['GITHUB_OUTPUT'], 'a') as output:
        output.write(f'run={str(should_run).lower()}\nsource={source}\n')
    if not should_run:
        print('no new release commits')
        with open(os.environ['GITHUB_STEP_SUMMARY'], 'a') as summary:
            summary.write('| Check | Result |\n|---|---|\n| Release source | unchanged; checks skipped |\n')


if __name__ == '__main__':
    main()
