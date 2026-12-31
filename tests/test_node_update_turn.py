"""What the installer does with each answer to «may this server stop now?»."""
from http.client import RemoteDisconnected
from pathlib import Path
import sys
from unittest.mock import Mock, patch
from urllib.error import URLError

import pytest

sys.path.insert(0, str(Path(__file__).resolve().parents[1] / 'scripts'))
import gptadmin_node_manage as manager

MANIFEST = {'build_version': 1281, 'git_commit': 'a' * 40}


def ask(answer, running='1280'):
    question = Mock(**answer)

    def http_json(method, url, **options):
        return (200, {'build_version': running}) if url.endswith('/version') else question(method, url, **options)

    with patch.object(manager, 'http_json', http_json):
        manager.update_turn('http://127.0.0.1:1', 'token', 'take', MANIFEST)
    return question


@pytest.mark.parametrize('answer', [
    {'return_value': (200, {'ok': True})},
    {'side_effect': URLError(ConnectionRefusedError())},  # It does not run: an update may repair it.
])
def test_the_update_goes_on(answer):
    ask(answer)


# REMOVE_AFTER(1280)
@pytest.mark.parametrize('running', ['1279', 1279, '1278'])
def test_a_hub_that_does_not_know_the_question_is_not_asked(running):
    ask({'return_value': (401, {'detail': 'unauthorized'})}, running).assert_not_called()


@pytest.mark.parametrize('answer, reason', [
    ({'return_value': (409, {'detail': 'b не отвечает'})}, 'b не отвечает'),
    ({'return_value': (503, None)}, 'HTTP 503'),
    ({'return_value': (401, {'detail': 'unauthorized'})}, 'HTTP 401'),
    ({'return_value': (404, None)}, 'HTTP 404'),
    ({'side_effect': TimeoutError()}, 'сервер не ответил'),
    ({'side_effect': URLError(TimeoutError())}, 'сервер не ответил'),
    ({'side_effect': ConnectionResetError()}, 'сервер не ответил'),
    ({'side_effect': RemoteDisconnected()}, 'сервер не ответил'),
])
def test_the_update_waits(answer, reason):
    with pytest.raises(manager.RuntimeFailure, match=manager.UPDATE_TURN_REFUSED + reason):
        ask(answer)
