"""A person sees what setup will do before it starts and one next step at the end.

Black-box first: the real CLI and the real install script run with fixture
tools; then table tests pin the pure text decisions. Silent and machine
installs keep their output.
"""

from __future__ import annotations

import os
import pty
import subprocess
import sys
from pathlib import Path

import pytest

import cli

ROOT = Path(__file__).resolve().parent.parent
DEPLOY = ROOT / 'deploy'


def _tools(tmp_path: Path) -> Path:
    tools = tmp_path / 'tools'
    tools.mkdir()
    (tools / 'systemctl').write_text(
        '#!/bin/sh\n'
        '[ "$1" = "--user" ] && shift\n'
        '[ "$1" = "is-system-running" ] && { echo running; exit 0; }\n'
        'exit 0\n'
    )
    (tools / 'systemctl').chmod(0o755)
    (tools / 'launchctl').write_text('#!/bin/sh\nexit 0\n')
    (tools / 'launchctl').chmod(0o755)
    return tools


def _user_env(tmp_path: Path, tools: Path) -> dict:
    env = dict(os.environ, PATH=f'{tools}:{os.environ["PATH"]}', HOME=str(tmp_path),
               GPTADMIN_USER_HOME=str(tmp_path), GPTADMIN_HOME=str(tmp_path / 'home'),
               GPTADMIN_CONFIG_DIR=str(tmp_path / 'config'), GPTADMIN_CLI_PATH=str(tmp_path / 'bin/bezhands'),
               GPTADMIN_INSTALL_MODE='user', GPTADMIN_AUTO_UPDATE_CHECK='0')
    for name in ('GPTADMIN_INSTALL_ROLE', 'GPTADMIN_INSTALL_SILENT', 'GPTADMIN_SETUP_HUB_URL'):
        env.pop(name, None)
    return env


@pytest.mark.skipif(sys.platform != 'linux', reason='systemd layout')
@pytest.mark.parametrize(('role', 'what'), [('', 'сервер и клиент BezHands'), ('client', 'только клиент BezHands')])
def test_setup_tells_what_it_installs_and_changes_nothing_when_declined(tmp_path, role, what):
    env = _user_env(tmp_path, _tools(tmp_path))
    if role:
        env['GPTADMIN_INSTALL_ROLE'] = role
    result = subprocess.run([sys.executable, str(ROOT / 'cli.py'), 'setup', '--user'], env=env,
                            input='n\n', capture_output=True, text=True, timeout=120)
    out = result.stdout + result.stderr
    assert what in out, out
    assert str(tmp_path / 'home') in out and str(tmp_path / 'config') in out
    assert 'Права администратора не нужны' in out
    assert 'uninstall' in out
    assert 'Ничего не изменено' in out
    assert result.returncode != 0
    assert not (tmp_path / 'config' / 'gptadmin.env').exists()
    assert out.index(what) < out.index('Продолжить установку?')


@pytest.mark.skipif(sys.platform != 'linux', reason='pty')
def test_install_sh_warns_before_download_and_ends_with_the_cli_next_step(tmp_path):
    tools = _tools(tmp_path)
    fixture = tmp_path / 'fixture-cli'
    fixture.write_text('#!/bin/sh\necho "Готово. Откройте https://hub.example/connect"\n')
    (tools / 'curl').write_text('#!/bin/sh\nwhile [ "$1" != "-o" ]; do shift; done\ncp "$CLI_FIXTURE" "$2"\n')
    (tools / 'curl').chmod(0o755)
    env = _user_env(tmp_path, tools)
    env.update(GPTADMIN_DOWNLOAD_QUIET='1', CLI_URL='https://mirror.example/cli', CLI_FIXTURE=str(fixture),
               RELEASES_URL='https://mirror.example/releases', PKG_ALL_URL='https://mirror.example/full.tar.gz',
               PKG_HUB_URL='https://mirror.example/hub.tar.gz', PKG_SHELLMCP_URL='https://mirror.example/client.tar.gz',
               GPTADMIN_NODE_BIN=str(tmp_path / 'no-managed-node'))
    leader, follower = pty.openpty()
    process = subprocess.Popen(['bash', str(DEPLOY / 'install.sh')], env=env, stdin=follower,
                               stdout=follower, stderr=follower, start_new_session=True)
    os.close(follower)
    chunks = []
    while True:
        try:
            data = os.read(leader, 4096)
        except OSError:
            break
        if not data:
            break
        chunks.append(data)
    process.wait(timeout=60)
    os.close(leader)
    out = b''.join(chunks).decode()
    assert process.returncode == 0, out
    assert 'спрошу, продолжать ли' in out
    assert out.index('спрошу, продолжать ли') < out.index('[1/2]')
    assert out.rstrip().endswith('Готово. Откройте https://hub.example/connect'), out
    assert 'Использование (примеры)' not in out


@pytest.mark.skipif(sys.platform != 'linux', reason='setsid is Linux-only')
def test_silent_install_sh_output_is_unchanged(tmp_path):
    tools = _tools(tmp_path)
    fixture = tmp_path / 'fixture-cli'
    fixture.write_text('#!/bin/sh\nexit 0\n')
    (tools / 'curl').write_text('#!/bin/sh\nwhile [ "$1" != "-o" ]; do shift; done\ncp "$CLI_FIXTURE" "$2"\n')
    (tools / 'curl').chmod(0o755)
    env = _user_env(tmp_path, tools)
    env.update(GPTADMIN_DOWNLOAD_QUIET='1', CLI_URL='https://mirror.example/cli', CLI_FIXTURE=str(fixture),
               RELEASES_URL='https://mirror.example/releases', PKG_ALL_URL='https://mirror.example/full.tar.gz',
               PKG_HUB_URL='https://mirror.example/hub.tar.gz', PKG_SHELLMCP_URL='https://mirror.example/client.tar.gz',
               GPTADMIN_NODE_BIN=str(tmp_path / 'no-managed-node'), GPTADMIN_INSTALL_SILENT='1')
    result = subprocess.run(['setsid', 'bash', str(DEPLOY / 'install.sh')], env=env,
                            stdin=subprocess.DEVNULL, capture_output=True, text=True, timeout=60)
    assert result.returncode == 0, result.stdout + result.stderr
    assert result.stdout.startswith('[1/2] Downloaded Python CLI\n')
    assert 'спрошу' not in result.stdout
    assert '✅ BezHands CLI установлен: ' in result.stdout
    assert 'Использование (примеры):' in result.stdout


INTRO_CASES = [
    # kind, scope, must contain, must not contain
    ('full', 'system', ['сервер и клиент BezHands', 'Права администратора используются', 'gptadmin-hub',
                        'sudo bezhands uninstall'], ['не нужны']),
    ('full', 'user', ['сервер и клиент BezHands', 'Права администратора не нужны', 'bezhands uninstall'],
     ['используются', 'sudo']),
    ('client', 'system', ['только клиент BezHands', 'уже установлен', 'Ctrl+C'], ['сервер и клиент']),
    ('server', 'user', ['только сервер BezHands'], ['клиент выполняет']),
]


@pytest.mark.parametrize(('kind', 'scope', 'present', 'absent'), INTRO_CASES)
def test_setup_intro_lines_table(kind, scope, present, absent):
    lines = cli.setup_intro_lines(kind, scope, '/opt/x', '/etc/x', 'bezhands', ['gptadmin-hub'])
    text = '\n'.join(lines)
    for fragment in present:
        assert fragment in text, (fragment, text)
    for fragment in absent:
        assert fragment not in text, (fragment, text)
    assert '/opt/x' in text and '/etc/x' in text


FINISH_CASES = [
    # kind, scope, public, moved -> first line, must contain, must not contain
    ('full', 'system', 'https://u-1.example', False,
     'Готово. Откройте https://u-1.example/connect, там показано, как подключить ChatGPT, Claude или другую программу.',
     ['/etc/x/gptadmin.env', 'ADMIN_PASSWORD', 'sudo bezhands restart'], ['/mcp', 'openapi', 'ждёт одобрения']),
    ('full', 'user', 'https://u-1.example/', False,
     'Готово. Откройте https://u-1.example/connect, там показано, как подключить ChatGPT, Claude или другую программу.',
     ['bezhands restart'], ['sudo']),
    ('full', 'system', '', False,
     'Готово, но адреса в интернете у этого сервера пока нет: ChatGPT и Claude из интернета к нему не подключатся.',
     ['http://127.0.0.1:9001/connect', 'bezhands tunnel enable', 'bezhands set-url', 'ADMIN_PASSWORD'], ['Откройте https']),
    ('client', 'system', '', False,
     'Готово. Этот компьютер ждёт одобрения на сервере https://hub.example.',
     ['https://hub.example/admin/#security', 'abc123', '«Безопасность»'], ['ADMIN_PASSWORD=', '/connect']),
    ('client', 'user', '', True,
     'Готово. Машина уже одобрена на сервере https://hub.example, больше ничего делать не нужно.',
     ['Прежний клиент выключен'], ['ждёт одобрения']),
]


@pytest.mark.parametrize(('kind', 'scope', 'public', 'moved', 'first', 'present', 'absent'), FINISH_CASES)
def test_setup_finish_lines_table(kind, scope, public, moved, first, present, absent):
    lines = cli.setup_finish_lines(kind, scope, public, 'http://127.0.0.1:9001', '/etc/x/gptadmin.env',
                                   'https://hub.example/', 'abc123', moved)
    text = '\n'.join(lines)
    assert lines[0] == first
    for fragment in present:
        assert fragment in text, (fragment, text)
    for fragment in absent:
        assert fragment not in text, (fragment, text)
    assert 'secret' not in text.lower()


SILENT_CASES = [
    (True, False, 'https://u-1.example', '', '', False,
     ['\n=== Готово ===', 'Hub URL: https://u-1.example',
      'Подключение: AdminPassword/OAuth (existing legacy bearer remains valid until explicitly rotated or removed)']),
    (True, True, 'https://u-1.example', 'http://127.0.0.1:9001', '', False,
     ['\n=== Готово ===', 'Hub URL: https://u-1.example',
      'Подключение: AdminPassword/OAuth (existing legacy bearer remains valid until explicitly rotated or removed)',
      'ShellMCP agent установлен.']),
    (False, True, '', 'https://hub.example', 'abc', False,
     ['\n=== Готово ===', 'HUB_URL для ShellMCP: https://hub.example', 'ShellMCP agent установлен.',
      'Следующий шаг: approve device abc on https://hub.example.']),
    (False, True, '', 'https://hub.example', 'abc', True,
     ['\n=== Готово ===', 'HUB_URL для ShellMCP: https://hub.example', 'ShellMCP agent установлен.',
      'Машина уже одобрена на сервере. Прежний клиент выключен, его файлы остались в домашней папке.']),
]


@pytest.mark.parametrize(('hub', 'shell', 'public', 'hub_url', 'fingerprint', 'moved', 'expected'), SILENT_CASES)
def test_silent_report_head_is_unchanged(hub, shell, public, hub_url, fingerprint, moved, expected):
    assert cli.silent_report_head(hub, shell, public, hub_url, fingerprint, moved) == expected


@pytest.mark.parametrize(('public', 'expected'), [
    ('https://u-1.example', ['ChatGPT MCP / Claude: https://u-1.example/mcp',
                             'ChatGPT Custom GPT → импорт действия: https://u-1.example/actions/openapi.yaml',
                             'Завершите OAuth-подключение через страницу Hub.']),
    ('', ['Для подключения облачного клиента настройте публичный HTTPS-адрес. Проверка: bezhands urls']),
])
def test_silent_report_tail_is_unchanged(public, expected):
    assert cli.silent_report_tail(public) == expected


@pytest.mark.parametrize(('plain', 'present', 'absent'), [
    (True, ['BezHands уже подключён к программам на этом компьютере: zed'], ['Hub URL:', 'skip:']),
    (False, ['AI MCP clients auto-config: codex=skip: codex not found, zed=ok', 'Hub URL: https://hub.example.test'], []),
])
def test_client_auto_config_report_for_a_person_and_for_silent(monkeypatch, capsys, plain, present, absent):
    monkeypatch.setattr(cli, 'configure_ai_mcp_clients', lambda _env, **_kw: {
        'codex': 'skip: codex not found', 'zed': 'ok', '_url': 'https://hub.example.test/mcp'})
    cli.auto_configure_ai_mcp_clients({}, True, plain)
    out = capsys.readouterr().out
    for fragment in present:
        assert fragment in out, out
    for fragment in absent:
        assert fragment not in out, out
