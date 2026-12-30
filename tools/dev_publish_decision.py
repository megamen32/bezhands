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
import sys

sys.path[:0] = [str(Path(__file__).resolve().parent), str(Path(__file__).resolve().parents[1])]
from wait_ci_release import WORKFLOW_PATH, github_get

WORKFLOW_NAME = 'Public Product CI'
# Only a manual run is the Full tier on a non-main ref; pushes and pull requests
# to release/* are the fast tier, which builds no packages.
FULL_EVENTS = ('workflow_dispatch',)


def refusal(run, *, repository, repository_id, branch, version, tip):
    """None when the run may be published, otherwise the reason in one sentence."""
    if not isinstance(version, str) or re.fullmatch(r'[1-9][0-9]*', version) is None:
        return f'VERSION is not a release number: {version!r}'
    if branch != f'release/{version}':
        return f'publication must run on release/{version}, not on {branch}'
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


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--ci-run-id', required=True)
    parser.add_argument('--repository', default=os.environ.get('GITHUB_REPOSITORY'))
    parser.add_argument('--repository-id', type=int, default=int(os.environ.get('GITHUB_REPOSITORY_ID') or 0))
    parser.add_argument('--branch', default=os.environ.get('GITHUB_REF_NAME'))
    parser.add_argument('--version-file', type=Path, default=Path('VERSION'))
    parser.add_argument('--github-output', type=Path)
    args = parser.parse_args()
    if not args.ci_run_id.isdecimal() or not args.ci_run_id.strip('0'):
        print('refused: ci_run_id must be a run number', file=sys.stderr)
        return 1
    version = args.version_file.read_text().strip()
    prefix = f'repos/{args.repository}'
    run = github_get(f'{prefix}/actions/runs/{args.ci_run_id}', 30)
    ref = github_get(f'{prefix}/git/ref/heads/{args.branch}', 30)
    tip = (ref.get('object') or {}).get('sha') if ref.get('ref') == f'refs/heads/{args.branch}' else None
    reason = refusal(run, repository=args.repository, repository_id=args.repository_id,
                     branch=args.branch, version=version, tip=tip)
    if reason:
        print('refused: ' + reason, file=sys.stderr)
        return 1
    if args.github_output:
        with args.github_output.open('a') as stream:
            stream.write(f'source={run["head_sha"]}\nattempt={run["run_attempt"]}\nversion={version}\n')
    print(f'accepted: run {args.ci_run_id} attempt {run["run_attempt"]} commit {run["head_sha"]}')
    return 0


if __name__ == '__main__':
    raise SystemExit(main())
