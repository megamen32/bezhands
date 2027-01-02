"""The stranger-path job: it exists, runs nightly and by hand on a plain Ubuntu
machine, installs with the command the README shows, always uninstalls, and
names the step that broke."""
import importlib.util
import itertools
import json
import os
import shutil
import subprocess
import sys
from pathlib import Path

import pytest
import yaml


ROOT = Path(__file__).resolve().parents[1]
WORKFLOW = ROOT / '.github/workflows/stranger-install.yml'
SCRIPT = ROOT / 'tests/e2e/install/stranger_path.py'


def load(name, path):
    spec = importlib.util.spec_from_file_location(name, path)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


scenario = load('stranger_path', SCRIPT)
STEP_NAMES = [name for name, _ in scenario.STEPS]


def test_job_runs_nightly_by_hand_and_when_its_own_files_change_in_a_pr():
    workflow = yaml.load(WORKFLOW.read_text(), Loader=yaml.BaseLoader)
    assert set(workflow['on']) == {'schedule', 'workflow_dispatch', 'pull_request'}
    assert workflow['on']['pull_request'] == {'paths': ['.github/workflows/stranger-install.yml', 'tests/e2e/install/stranger_path.py']}
    opt_in = workflow['on']['workflow_dispatch']['inputs']['diagnose_project_relay']
    assert opt_in['type'] == 'boolean' and opt_in['default'] == 'false'
    assert workflow['permissions'] == {'contents': 'read'}
    (job,) = workflow['jobs'].values()
    assert job['runs-on'] == 'ubuntu-24.04'
    walk = next(step for step in job['steps'] if 'stranger_path.py' in step.get('run', ''))
    assert 'GITHUB_STEP_SUMMARY' in walk['run'] and 'pipefail' in walk['run']
    upload = next(step for step in job['steps'] if step.get('uses', '').startswith('actions/upload-artifact@'))
    assert upload['if'] == 'always()'
    assert {'install.log', 'uninstall.log', 'inspector.log', 'hub.log'} <= set(path.strip().split('/')[-1] for path in upload['with']['path'].splitlines())


@pytest.mark.skipif(sys.platform != 'linux', reason='the stranger workflow uses a Linux terminal')
def test_documented_quick_tunnel_without_published_acceptance_fails_without_installing(tmp_path):
    # Exercise the executable as Actions does. Stub external commands so an
    # accidental install or cleanup cannot touch the real test machine.
    commands = tmp_path / 'commands'
    commands.mkdir()
    for name in ('bash', 'curl', 'systemctl', 'journalctl', 'cloudflared', 'npx', 'gh'):
        stub = commands / name
        stub.write_text('#!/bin/sh\nprintf "%s\\n" "$0" >> "$HOME/external-commands"\nexit 42\n')
        stub.chmod(0o755)
    work = tmp_path / 'report'
    result = subprocess.run([sys.executable, str(SCRIPT), '--work', str(work)],
                            env={**os.environ, 'HOME': str(tmp_path), 'PATH': str(commands)},
                            capture_output=True, text=True, timeout=20)
    assert result.returncode == 1, result.stderr
    assert not (tmp_path / 'external-commands').exists()
    report = json.loads((work / 'stranger-report.json').read_text())
    route, *steps = report['steps']
    assert route['step'] == 'independent_https_route'
    assert route['status'] == 'failed'
    assert 'Cloudflare Quick Tunnel' in route['error']
    assert 'SSE' in route['error']
    assert 'опубликованном Full' in route['error']
    assert 'FRP' in route['error']
    assert all(step['status'] == 'skipped' for step in steps)
    assert not (work / 'install.log').exists()


@pytest.mark.parametrize('doc', ['docs/TUNNELS_DOCS.md', 'docs/ru/TUNNELS_DOCS.md', 'docs/cn/TUNNELS_DOCS.md'])
def test_the_existing_temporary_route_is_documented_without_a_project_relay(doc):
    text = (ROOT / doc).read_text()
    assert 'GPTADMIN_INSTALL_SILENT=1' in text
    assert 'GPTADMIN_INSTALL_ROLE=full' in text
    assert 'GPTADMIN_SETUP_TUNNEL=cloudflare' in text
    assert 'trycloudflare.com' in text and 'SSE' in text
    assert 'https://developers.cloudflare.com/tunnel/get-started/quick-tunnels/' in text


def test_the_hub_journal_is_kept_for_whoever_repairs_a_refused_step(monkeypatch):
    run = lambda cmd, **options: scenario.subprocess.CompletedProcess(cmd, 0, 'token=abcdefghijklmnopqrstuvwxyz0123  answered', '')
    monkeypatch.setattr(scenario.subprocess, 'run', run)
    assert scenario.journal('gptadmin-hub.service') == 'token=abcdefghijklmnopqrstuvwxyz0123  answered'
    assert 'abcdefghijklmnopqrstuvwxyz' not in scenario.public_log(scenario.journal('gptadmin-hub.service'))

    def gone(cmd, **options):
        raise FileNotFoundError('journalctl')
    monkeypatch.setattr(scenario.subprocess, 'run', gone)
    assert scenario.journal('gptadmin-hub.service') == ''


def test_site_diagnosis_tells_an_empty_answer_from_a_silent_script(monkeypatch):
    body = '#!/usr/bin/env bash\nset -euo pipefail\n'
    answers = iter([(0, body + '\n200 in 0.5s'), (0, '\n200 in 0.5s'), (28, 'curl: (28) timed out')])
    monkeypatch.setattr(scenario, 'run_text', lambda argv, timeout: next(answers))
    assert scenario.site_answer().endswith(f'answers 200 in 0.5s, {len(body)} bytes, first line «#!/usr/bin/env bash»')
    assert scenario.site_answer().endswith('answers 200 in 0.5s, 0 bytes, first line «»')
    assert 'does not answer from this machine: curl exit 28' in scenario.site_answer()


def test_the_client_is_started_again_when_it_only_says_the_address_did_not_answer(monkeypatch):
    started, answers = [], ['{"error":{"code":"unreachable","message":"fetch failed"}}', '{"error":"Connect Timeout"}',
                            '[oauth] authorization: open https://abc.t.example/oauth?x=1']

    class FakeProcess:
        def __init__(self, running):
            self.running, self.killed = running, False

        def poll(self):
            return None if self.running and not self.killed else 0

        def kill(self):
            self.killed = True

    class FakeInspector:
        def __init__(self, url, tool, arguments, login):
            self.words, self.process = answers[len(started)], FakeProcess(not started)
            started.append(self)

        def wait_for(self, prefix, timeout):
            if 'authorization: open' not in self.words:
                raise scenario.StepFailure(f'the MCP client did not print "{prefix}": {self.words}')
            return self.words.split('open ', 1)[1]

        def finish(self, timeout):
            return 3, '', self.words

    monkeypatch.setattr(scenario, 'Inspector', FakeInspector)
    monkeypatch.setattr(scenario.time, 'sleep', lambda seconds: None)
    world = scenario.World('/tmp')
    world.mcp_url = 'https://abc.t.example/mcp'
    run, address, attempt, said = scenario.start_client(world)
    assert len(started) == 3 and attempt == 3 and address.endswith('x=1') and started[0].process.killed
    assert 'fetch failed' in said

    answers[:] = ['the MCP client exited 3: unauthorized'] * 3
    started.clear()
    with pytest.raises(scenario.StepFailure, match='unauthorized'):
        scenario.start_client(world)
    assert len(started) == 1


def test_install_commands_are_the_ones_the_readme_shows_and_the_path_ends_with_uninstall():
    readme = (ROOT / 'README.md').read_text()
    assert scenario.README_COMMAND in readme
    assert '[Install options and GitHub fallback](docs/INSTALL_PATHS.md)' in readme
    assert scenario.GITHUB_COMMAND in (ROOT / 'docs/INSTALL_PATHS.md').read_text()
    assert STEP_NAMES[0] == 'install' and STEP_NAMES[-1] == 'uninstall'


def test_public_address_is_read_from_the_installers_last_line():
    line = 'Готово. Откройте https://abc.t.example/connect, там показано, как подключить ChatGPT'
    assert scenario.parse_public_url(line) == 'https://abc.t.example'
    # The published installer ends with this instead; the address is all it gives a person.
    assert scenario.parse_public_url('=== Готово ===\nHub URL: https://abc.t.example\nПодключение: AdminPassword/OAuth') == 'https://abc.t.example'
    for text in ('Готово, но адреса в интернете у этого сервера пока нет', 'Hub URL: —', 'nothing here'):
        with pytest.raises(scenario.StepFailure):
            scenario.parse_public_url(text)


PUBLISHED_CONNECT = ('<title>Connect to BezHands</title><h1>Connect your MCP client</h1>'
                     '<p><code>https://abc.t.example</code></p>'
                     '<script type="application/json" id="connection-data">{&#34;mcp_endpoint&#34;: &#34;https://abc.t.example/mcp&#34;,'
                     ' &#34;hub_url&#34;: &#34;https://abc.t.example&#34;}</script>')
GUIDE_CONNECT = ('<title>Подключить ИИ к BezHands</title><h1>Подключите свой ИИ к BezHands</h1>'
                 '<button class="copy" type="button" data-copy="BezHands">Скопировать</button>'
                 '<span class="field">Поле «URL сервера» (Server URL)</span><code>https://abc.t.example/mcp</code>'
                 '<button class="copy" type="button" data-copy="https://abc.t.example/mcp">Скопировать</button>')


def test_the_connect_page_is_read_as_published_and_as_the_new_guide():
    # The published page is English and shows only the Hub URL: the MCP address sits in its data block.
    assert scenario.is_connect_page(PUBLISHED_CONNECT) and not scenario.is_connect_page('<title>Sign in</title>')
    assert scenario.mcp_address_of(PUBLISHED_CONNECT) == ('https://abc.t.example/mcp', True)
    # The guide from 1280 has a copy button for the address.
    assert scenario.is_connect_page(GUIDE_CONNECT)
    assert scenario.mcp_address_of(GUIDE_CONNECT) == ('https://abc.t.example/mcp', False)
    with pytest.raises(scenario.StepFailure):
        scenario.mcp_address_of('<h1>nothing here</h1>')
    with pytest.raises(scenario.StepFailure):
        scenario.mcp_address_of(GUIDE_CONNECT + '<button class="copy" data-copy="https://other.t.example/mcp"></button>')


def test_an_installer_log_may_be_published():
    log = 'FRP_TOKEN=abc123 SECRET: "xyz"\nHub URL: https://abc.t.example\nfingerprint 0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef\n?code=zz9'
    shown = scenario.public_log(log)
    assert 'abc123' not in shown and '"xyz"' not in shown and 'zz9' not in shown and 'abcdef01' not in shown
    assert 'Hub URL: https://abc.t.example' in shown


def test_targets_are_found_by_the_names_discover_gives():
    payload = {'servers': [
        {'server_id': 'hub', 'status': 'online'},
        {'server_id': 'shell:box', 'status': 'online'},
        {'server_id': 'mcp:shell:box:stranger-child', 'status': 'online', 'meta': {'child_ref': 'stranger-child'}},
    ]}
    assert scenario.find_host(payload) == 'shell:box'
    assert scenario.find_child(payload, 'shell:box', 'stranger-child') == 'mcp:shell:box:stranger-child'
    with pytest.raises(scenario.NotYet):
        scenario.find_child({'servers': payload['servers'][:2]}, 'shell:box', 'stranger-child')
    # The published hub (and 1280) names every target by a short route hint instead of its full id.
    published = {'context': 'ic1_x', 'servers': [
        {'server_id': 'hub', 'kind': 'hub', 'status': 'online'},
        {'server_id': 'h1a2b3c4d5e6f', 'name': 'box', 'kind': 'virtual_shell', 'status': 'online', 'target_title': 'Shell: box'},
        {'server_id': 'f1a2b3c4d5e6f', 'name': 'box', 'kind': 'virtual_file', 'status': 'online'},
        {'server_id': 'c9f8e7d6c5b4a', 'name': 'stranger-child', 'kind': 'child_mcp', 'status': 'online', 'host': 'box',
         'target_title': 'stranger-child', 'meta': {'child_ref': 'stranger-child'}},
    ]}
    assert scenario.find_host(published) == 'h1a2b3c4d5e6f'
    assert scenario.find_child(published, 'h1a2b3c4d5e6f', 'stranger-child') == 'c9f8e7d6c5b4a'
    with pytest.raises(scenario.StepFailure) as failure:
        scenario.find_host({'servers': [dict(row, status='awaiting_approval') for row in published['servers']]})
    assert 'h1a2b3c4d5e6f awaiting_approval' in str(failure.value)


def test_every_mcp_client_exchange_is_kept_with_the_run_redacted():
    log = scenario.exchanges_log([('discover', 5, '{"result": {"structuredContent": {"servers": []}}}',
                                  'token abcdefghijklmnopqrstuvwxyz012345 refused')])
    assert 'discover (exit 5)' in log and '"servers": []' in log and 'refused' in log
    assert 'abcdefghijklmnopqrstuvwxyz012345' not in log


def test_facade_tool_is_asked_once_for_the_instruction_context():
    asks = {'isError': True, 'structuredContent': {
        'executed': False, 'error': {'code': 'instructions_required'}, 'context': 'ctx'}}
    done = {'isError': False, 'structuredContent': {'executed': True}}
    refused = {'isError': True, 'structuredContent': {'executed': False, 'error': {'code': 'other'}}}
    calls = []

    def call(tool, arguments):
        calls.append((tool, arguments))
        return {'result': [asks, done, refused][len(calls) - 1]}

    assert scenario.facade(call, 'exec', {'code': 'x'}) == {'executed': True}
    assert calls == [('exec', {'code': 'x'}), ('exec', {'code': 'x', 'context': 'ctx'})]
    with pytest.raises(scenario.StepFailure):
        scenario.facade(lambda tool, arguments: {'result': refused}, 'exec', {'code': 'x'})


def test_a_command_counts_as_run_only_when_the_hub_says_ok_and_the_exit_code_is_zero():
    ran = {'ok': True, 'status': 'completed', 'target': 'shell:box', 'tool': 'shell_exec',
           'result': {'returncode': 0, 'exit_code': 0, 'ok': True, 'stdout': '/home/stranger\n'}}
    assert scenario.command_result(ran)['stdout'].strip() == '/home/stranger'
    # The published exec answer: the script's value under result, the run under status; no ok at the top.
    published = {'calls': 1, 'status': 'completed',
                 'result': {'cwd_effective': '/home/stranger', 'duration_ms': 9, 'exit_code': 0, 'ok': True, 'returncode': 0,
                            'stderr': '', 'stdout': '/home/stranger\n', 'stdout_bytes': 15}}
    assert scenario.command_result(published)['stdout'].strip() == '/home/stranger'
    for broken in ({**ran, 'result': {**ran['result'], 'returncode': 1, 'ok': False}},
                   {**ran, 'ok': False, 'result': None},
                   {**ran, 'executed': False, 'error': {'code': 'instructions_required'}, 'context': 'ctx'},
                   {'calls': 1, 'status': 'failed', 'error': {'code': 'unknown_target'}},
                   {}):
        with pytest.raises(scenario.StepFailure):
            scenario.command_result(broken)


def test_a_slow_public_address_is_waited_for_and_reloaded_like_a_person_does(monkeypatch):
    monkeypatch.setattr(scenario.time, 'sleep', lambda seconds: None)

    class Page:
        def __init__(self, failures):
            self.failures, self.opens = failures, 0

        def goto(self, url, **options):
            self.opens += 1
            if self.opens <= self.failures:
                raise TimeoutError('Page.goto: Timeout')
            return url

    patient = Page(2)
    assert scenario.open_page(patient, 'https://abc.t.example/connect') == 'https://abc.t.example/connect'
    assert patient.opens == 3
    with pytest.raises(TimeoutError):
        scenario.open_page(Page(9), 'https://abc.t.example/connect')


def test_scenario_passes_only_when_every_step_passes():
    ran, steps = [], []
    for name in STEP_NAMES:
        steps.append((name, lambda world, name=name: ran.append(name)))
    rows = scenario.run_scenario(steps, world=None, clock=itertools.count(0.0, 0.5).__next__)
    assert ran == STEP_NAMES
    assert [row['status'] for row in rows] == ['passed'] * len(STEP_NAMES)
    assert rows[0]['seconds'] == 0.5
    assert scenario.exit_code(rows) == 0


def test_a_failure_the_readme_has_a_way_round_lets_the_next_steps_run_but_keeps_the_run_red():
    ran = []

    def install(world):
        raise scenario.StepFailure('the landing host did not answer', go_on=True)

    steps = [('install', install)] + [(name, lambda world, name=name: ran.append(name)) for name in STEP_NAMES[1:]]
    rows = scenario.run_scenario(steps, world=None)
    assert ran == STEP_NAMES[1:]
    assert [row['status'] for row in rows] == ['failed'] + ['passed'] * (len(STEP_NAMES) - 1)
    assert scenario.exit_code(rows) == 1


@pytest.mark.parametrize('broken', STEP_NAMES)
def test_a_broken_step_fails_the_run_by_name_and_uninstall_still_runs(broken):
    ran, steps = [], []

    def step(name):
        def run(world):
            ran.append(name)
            if name == broken:
                raise scenario.StepFailure('the tunnel did not open')
        return run

    steps = [(name, step(name)) for name in STEP_NAMES]
    rows = scenario.run_scenario(steps, world=None)
    failed = [row for row in rows if row['status'] == 'failed']
    assert [row['step'] for row in failed] == [broken]
    assert failed[0]['error'] == 'the tunnel did not open'
    assert rows[-1]['step'] == 'uninstall' and ran[-1] == 'uninstall'
    assert scenario.exit_code(rows) == 1


@pytest.mark.parametrize('broken, skipped', [('add_child_mcp', ['call_child_mcp']), ('call_child_mcp', [])])
def test_a_broken_child_mcp_skips_only_its_own_call_and_the_connection_is_still_disconnected(broken, skipped):
    ran = []

    def step(name):
        def run(world):
            ran.append(name)
            if name == broken:
                raise scenario.StepFailure('the child MCP did not answer')
        return run

    rows = scenario.run_scenario([(name, step(name)) for name in STEP_NAMES], world=None)
    assert ran == [name for name in STEP_NAMES if name not in skipped]
    assert [row['step'] for row in rows if row['status'] == 'skipped'] == skipped
    assert scenario.exit_code(rows) == 1


DONE = 'Готово. Откройте https://abc.t.example/connect, там показано, как подключить ChatGPT'


def installer_answers(monkeypatch, answers):
    """The installer commands answer in turn with (exit code, output); returns the commands asked."""
    runs = []

    def terminal(command, cwd, timeout):
        runs.append(command)
        return answers[len(runs) - 1]

    monkeypatch.setattr(scenario, 'under_terminal', terminal)
    monkeypatch.setattr(scenario, 'learn_installation', lambda world, output: None)
    return runs


def test_install_takes_the_readme_way_round_when_the_landing_host_is_away_and_stays_a_failed_step(monkeypatch, tmp_path):
    runs = installer_answers(monkeypatch, [(0, ''), (0, DONE)])
    monkeypatch.setattr(scenario, 'site_answer', lambda: 'the site address does not answer: curl exit 28')
    world = scenario.World(tmp_path)
    with pytest.raises(scenario.StepFailure) as failed:
        scenario.install(world)
    assert runs == [scenario.README_COMMAND, scenario.GITHUB_COMMAND]
    assert failed.value.go_on and world.route == 'github'
    assert 'printed 0 characters; the site address does not answer: curl exit 28' in str(failed.value)
    assert (tmp_path / 'install-github.log').read_text() == DONE


def test_install_asks_only_the_site_command_when_the_landing_host_answers(monkeypatch, tmp_path):
    runs = installer_answers(monkeypatch, [(0, DONE)])
    monkeypatch.setattr(scenario, 'site_answer', lambda: pytest.fail('nothing to ask: the site answered'))
    scenario.install(scenario.World(tmp_path))
    assert runs == [scenario.README_COMMAND] and scenario.World(tmp_path).route == 'site'


def test_when_neither_command_installs_anything_the_rest_of_the_path_is_skipped(monkeypatch, tmp_path):
    runs = installer_answers(monkeypatch, [(0, ''), (0, 'Терминала нет')])
    monkeypatch.setattr(scenario, 'site_answer', lambda: 'the site address does not answer: curl exit 28')
    with pytest.raises(scenario.StepFailure) as failed:
        scenario.install(scenario.World(tmp_path))
    assert runs == [scenario.README_COMMAND, scenario.GITHUB_COMMAND] and not failed.value.go_on
    assert 'curl exit 28' in str(failed.value) and 'Терминала нет' in str(failed.value)


CHILD_ROWS = {'servers': [
    {'server_id': 'h1a2b3c4d5e6f', 'name': 'box', 'kind': 'virtual_shell', 'status': 'online', 'target_title': 'Shell: box'},
    {'server_id': 'c9f8e7d6c5b4a', 'name': 'stranger-child', 'kind': 'child_mcp', 'status': 'online', 'host': 'box'},
]}
CLI_REFUSED = (1, 'ERROR: Installed Full owner credential is unavailable; configure its owner authentication')


def child_mcp_answers(monkeypatch, *cli_answers):
    """The CLI answers in turn (the last answer repeats) and the panel answers; returns what was asked of each."""
    asked = {'cli': [], 'panel': None}

    def run_text(argv, timeout):
        asked['cli'].append(argv)
        return cli_answers[min(len(asked['cli']), len(cli_answers)) - 1]

    monkeypatch.setattr(scenario, 'run_text', run_text)
    monkeypatch.setattr(scenario, 'add_child_in_panel', lambda world, script: asked.__setitem__('panel', str(script)))
    return asked


def child_world(tmp_path):
    world = scenario.World(tmp_path)
    world.cli, world.host = '/here/bezhands', 'h1a2b3c4d5e6f'
    world.call = lambda tool, arguments: {'result': {'structuredContent': CHILD_ROWS}}
    return world


def cli_forms(tmp_path):
    """The two ways a person writes the command for a named stdio MCP: with the option its help shows, then the separator right after the name."""
    python3, script = shutil.which('python3'), str(tmp_path / 'child.py')
    return [['mcp', 'add', scenario.CHILD, '--status', '--', python3, '-u', script],
            ['mcp', 'add', scenario.CHILD, '--', python3, '-u', script]]


def test_the_child_mcp_is_added_in_the_panel_when_the_cli_refuses_and_the_step_stays_red(monkeypatch, tmp_path):
    asked = child_mcp_answers(monkeypatch, CLI_REFUSED)
    world = child_world(tmp_path)
    with pytest.raises(scenario.StepFailure) as failed:
        scenario.add_child_mcp(world)
    assert [argv[1:] for argv in asked['cli']] == cli_forms(tmp_path)
    assert asked['panel'] == str(tmp_path / 'child.py') and world.child_target == 'c9f8e7d6c5b4a'
    assert failed.value.go_on and 'bezhands mcp add exited 1: ERROR: Installed Full owner credential' in str(failed.value)
    assert 'Машины и MCP' in str(failed.value) and 'панели' in world.guesses['add_child_mcp']


def test_the_cli_alone_adds_the_child_mcp_when_it_answers(monkeypatch, tmp_path):
    asked = child_mcp_answers(monkeypatch, (0, 'stranger-child подключён'))
    world = child_world(tmp_path)
    assert scenario.add_child_mcp(world) == 'c9f8e7d6c5b4a; stranger-child подключён'
    assert [argv[1:] for argv in asked['cli']] == cli_forms(tmp_path)[:1]
    assert asked['panel'] is None and 'add_child_mcp' not in world.guesses and (tmp_path / 'child.py').stat().st_mode & 0o111


def test_when_the_cli_refuses_the_person_s_form_the_help_s_form_is_tried_and_the_report_keeps_the_refusal(monkeypatch, tmp_path):
    asked = child_mcp_answers(monkeypatch, (1, "ERROR: invalid MCP command '--'"), (0, 'stranger-child подключён'))
    world = child_world(tmp_path)
    assert scenario.add_child_mcp(world) == 'c9f8e7d6c5b4a; stranger-child подключён'
    assert [argv[1:] for argv in asked['cli']] == cli_forms(tmp_path)
    assert '«stranger-child --status -- …» answered 1: ERROR: invalid MCP command' in world.guesses['add_child_mcp']
    assert asked['panel'] is None


class FakePage:
    """Writes down what the person clicks, waits for and reloads; the disconnect button may refuse a few times."""

    def __init__(self, refusals=0):
        self.did, self.refusals, self.notices = [], refusals, []

    def locator(self, selector, **options):
        return FakeTarget(self, selector)

    def get_by_role(self, role, name=None, **options):
        return FakeTarget(self, f'{role}:{name}')

    def reload(self, **options):
        self.did.append('reload')

    def inner_text(self, selector):
        return 'panel text'


class FakeTarget:
    def __init__(self, page, selector):
        self.page, self.selector, self.did = page, selector, page.did

    first = property(lambda self: self)

    def click(self, **options):
        self.did.append('click ' + self.selector)
        if self.selector == 'button:Отключить подключение' and self.page.refusals:
            self.page.refusals -= 1
            raise TimeoutError('element is not enabled')

    def wait_for(self, **options):
        self.did.append('wait ' + self.selector)

    def all_inner_texts(self):
        return self.page.notices


def disconnecting(monkeypatch, page):
    """The person's browser is the fake page; the MCP client is refused (exit 3) unless a test says otherwise."""
    monkeypatch.setattr(scenario, 'open_page', lambda page, url: None)
    monkeypatch.setattr(scenario, 'sign_in', lambda page, password: None)
    monkeypatch.setattr(scenario.time, 'sleep', lambda seconds: None)
    world = scenario.World('/tmp')
    world.origin, world.page = 'https://abc.t.example', lambda: page
    world.attempt = lambda tool, arguments: (3, '{"error": "unauthorized"}', '')
    return world


CLICKED = ['click .v2-connection-row', 'click button:Отключить подключение']


def test_disconnecting_means_the_row_goes_off_and_the_client_is_refused(monkeypatch):
    page = FakePage()
    world = disconnecting(monkeypatch, page)
    assert scenario.revoke_and_verify(world) == 'client refused with exit 3; the row is marked off'
    assert page.did == ['wait .v2-connection-row', *CLICKED, 'click button:Подтвердить отключение', 'wait .v2-connection-row.is-off']
    world.attempt = lambda tool, arguments: (0, '{"result": {"structuredContent": {"result": {"returncode": 0}}}}', '')
    with pytest.raises(scenario.StepFailure, match='still works'):
        scenario.revoke_and_verify(world)
    world.attempt = lambda tool, arguments: (1, '', 'HTTP request timed out')
    with pytest.raises(scenario.StepFailure, match='revocation not proven'):
        scenario.revoke_and_verify(world)


def test_a_greyed_out_disconnect_is_tried_again_after_a_reload_and_then_named(monkeypatch):
    # Published v1279 (run 52899287951): «Изменения временно недоступны на этой ноде.» and the button stays grey.
    page = FakePage(refusals=2)
    scenario.revoke_and_verify(disconnecting(monkeypatch, page))
    assert page.did == ['wait .v2-connection-row', *CLICKED, 'reload', *CLICKED, 'reload', *CLICKED,
                        'click button:Подтвердить отключение', 'wait .v2-connection-row.is-off']

    page = FakePage(refusals=9)
    page.notices = ['Изменения временно недоступны на этой ноде.']
    with pytest.raises(scenario.StepFailure, match='Изменения временно недоступны на этой ноде'):
        scenario.revoke_and_verify(disconnecting(monkeypatch, page))
    assert page.did.count('reload') == 2 and page.refusals == 6


def test_report_names_the_broken_step_the_way_taken_and_never_shows_a_secret():
    rows = [{'step': 'install', 'status': 'passed', 'seconds': 3, 'evidence': 'https://a.t.example'},
            {'step': 'login', 'status': 'failed', 'seconds': 1, 'error': 'ADMIN_PASSWORD=hush-hush-123 refused | bye'},
            {'step': 'uninstall', 'status': 'skipped', 'seconds': 0, 'evidence': ''}]
    text = scenario.render_report(rows, {'install': 'the address is in the last line'},
                                  {'date': '2026-12-31', 'platform': 'Linux', 'release': 'v1', 'route': 'site'})
    assert 'команда с сайта' in text and '| install | ✅ passed |' in text and '| login | 🔴 failed |' in text
    away = scenario.render_report(rows, {}, {'date': '2026-12-31', 'platform': 'Linux', 'release': 'v1', 'route': 'github'})
    assert 'команда с сайта' not in away and 'GitHub' in away
    assert 'hush-hush-123' not in text and 'refused \\| bye |' in text
    assert '## О чём новичку приходится догадываться' in text and 'the address is in the last line' in text
