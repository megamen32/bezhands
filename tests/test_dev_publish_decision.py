"""Which finished CI runs may become a dev build: a table of facts and answers."""
from copy import deepcopy

import pytest

from tools import dev_publish_decision as decision
from tools.wait_ci_release import WORKFLOW_PATH

REPOSITORY, REPOSITORY_ID = 'megamen32/bezhands', 1235588595
TIP, OTHER = 'a' * 40, 'b' * 40


def run(**changes):
    owner = {'id': REPOSITORY_ID, 'full_name': REPOSITORY}
    value = {'id': 7, 'run_attempt': 2, 'head_sha': TIP, 'head_branch': 'set/1280-x',
             'event': 'workflow_dispatch', 'path': WORKFLOW_PATH, 'name': 'Public Product CI',
             'status': 'completed', 'conclusion': 'success',
             'repository': deepcopy(owner), 'head_repository': deepcopy(owner)}
    return {**value, **changes}


def ask(candidate=None, **changes):
    facts = dict(repository=REPOSITORY, repository_id=REPOSITORY_ID,
                 branch='release/1280', version='1280', tip=TIP)
    return decision.refusal(run() if candidate is None else candidate, **{**facts, **changes})


def test_exact_green_full_run_of_the_tip_is_accepted_from_a_set_or_release_branch():
    assert ask() is None
    assert ask(run(head_branch='release/1280')) is None


@pytest.mark.parametrize('candidate, words', [
    (run(head_sha=OTHER), 'now at'),
    (run(conclusion='failure'), 'did not succeed'),
    (run(conclusion='cancelled'), 'did not succeed'),
    (run(conclusion=None, status='in_progress'), 'not finished'),
    (run(event='push', head_branch='release/1280'), 'full tier'),
    (run(event='pull_request'), 'full tier'),
    (run(name='Something else'), 'workflow'),
    (run(path='.github/workflows/other.yml'), 'workflow'),
    (run(head_branch='release/1279'), 'branch'),
    (run(head_branch='set/1279-9'), 'branch'),
    (run(head_branch='fix/other'), 'branch'),
    (run(repository={'id': 1, 'full_name': 'someone/else'}), 'another repository'),
    (run(head_repository={'id': 1, 'full_name': 'someone/else'}), 'another repository'),
    (run(head_sha='short'), 'exact commit'),
    (run(run_attempt=0), 'attempt'),
    (None, 'not found'),
])
def test_other_runs_are_refused_with_a_reason(candidate, words):
    reason = decision.refusal(candidate, repository=REPOSITORY, repository_id=REPOSITORY_ID,
                              branch='release/1280', version='1280', tip=TIP)
    assert reason and words in reason


@pytest.mark.parametrize('changes', [
    {'branch': 'release/1279'}, {'branch': 'main'}, {'branch': 'set/1280-x'},
    {'version': '1279'}, {'version': ''}, {'version': '1280\n'}, {'version': 'abc'}, {'version': 1280},
    {'tip': None}, {'tip': OTHER},
])
def test_wrong_branch_version_or_tip_is_refused(changes):
    assert ask(**changes)
