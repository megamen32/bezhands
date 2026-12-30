"""What the installer does with each answer to «may this server stop now?»."""
from http.client import RemoteDisconnected
from pathlib import Path
import sys
from unittest.mock import patch
from urllib.error import URLError

import pytest

sys.path.insert(0, str(Path(__file__).resolve().parents[1] / 'scripts'))
import gptadmin_node_manage as manager

MANIFEST = {'build_version': 1281, 'git_commit': 'a' * 40}


def ask(answer):
    with patch.object(manager, 'http_json', **answer):
        manager.update_turn('http://127.0.0.1:1', 'token', 'take', MANIFEST)


@pytest.mark.parametrize('answer', [
    {'return_value': (200, {'ok': True})},
    {'return_value': (404, None)},  # A Hub that does not know the question.
    {'side_effect': URLError(ConnectionRefusedError())},  # It does not run: an update may repair it.
])
def test_the_update_goes_on(answer):
    ask(answer)


@pytest.mark.parametrize('answer, reason', [
    ({'return_value': (409, {'detail': 'b не отвечает'})}, 'b не отвечает'),
    ({'return_value': (503, None)}, 'HTTP 503'),
    ({'side_effect': TimeoutError()}, 'сервер не ответил'),
    ({'side_effect': URLError(TimeoutError())}, 'сервер не ответил'),
    ({'side_effect': ConnectionResetError()}, 'сервер не ответил'),
    ({'side_effect': RemoteDisconnected()}, 'сервер не ответил'),
])
def test_the_update_waits(answer, reason):
    with pytest.raises(manager.RuntimeFailure, match=manager.UPDATE_TURN_REFUSED + reason):
        ask(answer)
