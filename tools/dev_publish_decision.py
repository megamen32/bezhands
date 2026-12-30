#!/usr/bin/env python3
"""Decide whether one finished Public Product CI run may be published as a dev build.

The decision is a pure function of what GitHub reports about the run and about
release/<VERSION>; the command only reads those facts and writes the answer.
A refusal names the first failed condition and nothing is published.
"""
from __future__ import annotations

import argparse
import os
from pathlib import Path
import re
import subprocess
import sys

sys.path[:0] = [str(Path(__file__).resolve().parent), str(Path(__file__).resolve().parents[1])]
from wait_ci_release import WORKFLOW_PATH, github_get

WORKFLOW_NAME = 'Public Product CI'
# Only a manual run is the Full tier on a non-main ref; pushes and pull requests
# to release/* are the fast tier, which builds no packages.
FULL_EVENTS = ('workflow_dispatch',)


def wrong_release_branch(branch, version):
    if not isinstance(version, str) or re.fullmatch(r'[1-9][0-9]*', version) is None:
        return f'VERSION is not a release number: {version!r}'
    if branch != f'release/{version}':
        return f'publication must run on release/{version}, not on {branch}'
    return None


def refusal(run, *, repository, repository_id, branch, version, tip):
    """None when the run may be published, otherwise the reason in one sentence."""
    reason = wrong_release_branch(branch, version)
    if reason:
        return reason
    if not isinstance(run, dict):
        return 'the CI run was not found'
    for key in ('repository', 'head_repository'):
        owner = run.get(key) or {}
        if owner.get('id') != repository_id or owner.get('full_name') != repository:
            return 'the CI run belongs to another repository'
    if run.get('path') != WORKFLOW_PATH or run.get('name') != WORKFLOW_NAME:
        return f'the CI run is not of the {WORKFLOW_NAME} workflow'
    if run.get('event') not in FULL_EVENTS:
        return 'the CI run is not of the full tier (a manual run of the whole suite)'
    head = run.get('head_branch')
    if head != branch and (not isinstance(head, str) or not head.startswith(f'set/{version}-')
                           or head == f'set/{version}-'):
        return f'the CI run branch must be {branch} or set/{version}-…, not {head!r}'
    if run.get('status') != 'completed':
        return f'the CI run is not finished: {run.get("status")}'
    if run.get('conclusion') != 'success':
        return f'the CI run did not succeed: {run.get("conclusion")}'
    source = run.get('head_sha')
    if not isinstance(source, str) or re.fullmatch(r'[0-9a-f]{40}', source) is None:
        return 'the CI run has no exact commit'
    if tip != source:
        return f'the CI run tested {source[:12]}, but release/{version} is now at {str(tip)[:12]}'
    attempt = run.get('run_attempt')
    if type(attempt) is not int or attempt < 1:
        return 'the CI run has no attempt number'
    return None


def checked_run(ci_run_id, *, repository, repository_id, branch, version, source=None, attempt=None):
    """Read the live run and branch tip; if given, recheck the downloaded package identity."""
    if not re.fullmatch(r'[1-9][0-9]*', ci_run_id):
        raise ValueError('ci_run_id must be a run number')
    reason = wrong_release_branch(branch, version)
    if reason:
        raise ValueError(reason)
    prefix = f'repos/{repository}'
    try:
        run = github_get(f'{prefix}/actions/runs/{ci_run_id}', 30)
        ref = github_get(f'{prefix}/git/ref/heads/{branch}', 30)
    except (subprocess.CalledProcessError, subprocess.TimeoutExpired, OSError) as error:
        raise ValueError(f'could not read CI run {ci_run_id} and branch {branch} from GitHub') from error
    if run.get('id') != int(ci_run_id):
        raise ValueError(f'GitHub returned the wrong CI run for {ci_run_id}')
    tip = (ref.get('object') or {}).get('sha') if ref.get('ref') == f'refs/heads/{branch}' else None
    reason = refusal(run, repository=repository, repository_id=repository_id, branch=branch, version=version, tip=tip)
    if reason:
        raise ValueError(reason)
    if source is not None and run['head_sha'] != source:
        raise ValueError('CI source changed after selecting packages')
    if attempt is not None and run['run_attempt'] != attempt:
        raise ValueError('CI run attempt changed after selecting packages')
    return run


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--ci-run-id', required=True)
    parser.add_argument('--repository', default=os.environ.get('GITHUB_REPOSITORY'))
    parser.add_argument('--repository-id', type=int, default=int(os.environ.get('GITHUB_REPOSITORY_ID') or 0))
    parser.add_argument('--branch', default=os.environ.get('GITHUB_REF_NAME'))
    parser.add_argument('--version-file', type=Path, default=Path('VERSION'))
    parser.add_argument('--github-output', type=Path)
    args = parser.parse_args()
    try:
        version = args.version_file.read_text().strip()
        run = checked_run(args.ci_run_id, repository=args.repository, repository_id=args.repository_id,
                          branch=args.branch, version=version)
    except (OSError, ValueError) as error:
        print('refused: ' + str(error), file=sys.stderr)
        return 1
    if args.github_output:
        with args.github_output.open('a') as stream:
            stream.write(f'source={run["head_sha"]}\nattempt={run["run_attempt"]}\nversion={version}\n')
    print(f'accepted: run {args.ci_run_id} attempt {run["run_attempt"]} commit {run["head_sha"]}')
    return 0


if __name__ == '__main__':
    raise SystemExit(main())
