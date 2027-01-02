#!/usr/bin/env python3
"""Black box: a real macOS Full process, user launchd and disposable homes."""
import contextlib
import datetime
import fcntl
import hashlib
import json
import os
from pathlib import Path
import plistlib
import re
import secrets
from shlex import quote
import socket
import subprocess
import sys
import tempfile
import time
import urllib.error
import urllib.request

DOMAIN = f'gui/{os.getuid()}'
CLIENT = 'com.gptadmin.shellmcp'
FULL = 'com.gptadmin.node'
GREP = 'com.gptadmin.grepmesh'
LABELS = (CLIENT, 'com.gptadmin.hub', 'com.gptadmin.auto-update')
ROOT_PLIST = Path('/Library/LaunchDaemons') / f'{CLIENT}.plist'
CTL = 'disposable-test-ctl'
FIXTURE_ENV = 'BEZHANDS_LEGACY_FIXTURE_ONLY'
ENV_CASES = ('header-env-missing', 'stdio-env-missing', 'env-ready')
OAUTH_CASES = ('oauth-missing', 'oauth-mismatch', 'oauth-ready')
CREDENTIAL_CASES = (*ENV_CASES, *OAUTH_CASES)
DEPENDENCY_BLOCK_CASES = ('duplicate-path', 'disabled-child', 'cwd-conflict',
                          'launch-agent-args', 'launch-agent-cwd', 'launch-agent-env',
                          'launch-agent-invalid')
DEPENDENCY_ALLOW_CASES = ('launch-agent-data-date', 'launch-agent-symlink')
DEPENDENCY_CASES = (*DEPENDENCY_BLOCK_CASES, *DEPENDENCY_ALLOW_CASES)
DEPENDENT = 'com.example.bezhands-fixture-dependent'


def run(*args, **kwargs):
    return subprocess.run(args, text=True, capture_output=True, timeout=15, **kwargs)


def loaded(label):
    return run('launchctl', 'print', f'{DOMAIN}/{label}').returncode == 0


def wait(check, description, log, seconds=20):
    end = time.monotonic() + seconds
    while time.monotonic() < end:
        try:
            if check():
                return
        except OSError:
            pass
        time.sleep(0.15)
    raise AssertionError(f'{description}\n{log.read_text()[-5000:]}')


def free_port():
    with socket.socket() as sock:
        sock.bind(('127.0.0.1', 0))
        return sock.getsockname()[1]


def request(origin, path, body=None):
    raw = None if body is None else json.dumps(body).encode()
    req = urllib.request.Request(origin + path, data=raw, headers={
        'Authorization': f'Bearer {CTL}', 'Content-Type': 'application/json'})
    with urllib.request.urlopen(req, timeout=3) as response:
        return json.load(response)


def load_agent(agents, label, command):
    plist = agents / f'{label}.plist'
    plist.write_bytes(plistlib.dumps({'Label': label, 'ProgramArguments': command,
                                     'RunAtLoad': True, 'KeepAlive': True}))
    run('launchctl', 'bootstrap', DOMAIN, plist, check=True)


def scenario(binary, case, baseline=None):
    with tempfile.TemporaryDirectory(prefix='bezhands-full-') as tmp, contextlib.ExitStack() as cleanup:
        home = Path(tmp).resolve()
        agents = home / 'Library/LaunchAgents'
        agents.mkdir(parents=True)
        etc = home / '.config/gptadmin'
        etc.mkdir(parents=True)
        install = home / '.local/share/gptadmin'
        install.joinpath('bin').mkdir(parents=True)
        full = home / 'Library/Application Support/GPTAdmin/Node'
        full.mkdir(parents=True)
        port = free_port()
        origin = f'http://127.0.0.1:{port}'
        hub_url = f'http://127.0.0.1:{free_port()}' if case in ('other', 'offline') else origin
        etc.joinpath('gptadmin.env').write_text(f'HUB_URL="{hub_url}"\n')
        child = {'ref': 'legacy-child', 'name': 'legacy-child', 'command': '/bin/cat'}
        if case == 'credential':
            child['env_credential'] = 'missing-test-secret'
        registry_path = full / 'config/shellmcp-mcp.json'
        if case == 'duplicate-path':
            # The existing Full definition matches ref/command/args but its
            # working directory still lives in the legacy client's tree.
            registry_path.parent.mkdir(mode=0o700)
            registry_path.write_text(json.dumps([dict(child, cwd=str(install / 'bin'))]))
        if case == 'disabled-child':
            # The client's matching MCP is enabled, but Full has it disabled.
            registry_path.parent.mkdir(mode=0o700)
            registry_path.write_text(json.dumps([dict(child, enabled=False)]))
        if case == 'cwd-conflict':
            # Same command and arguments in a different working directory is
            # another server, not the same one already defined in Full.
            child['cwd'] = str(home / 'client-cwd')
            registry_path.parent.mkdir(mode=0o700)
            registry_path.write_text(json.dumps([dict(child, cwd=str(home / 'full-cwd'))]))
        if case in ENV_CASES:
            with etc.joinpath('gptadmin.env').open('a') as settings:
                settings.write(f'{FIXTURE_ENV}=disposable-fixture-value\n')
            if case == 'stdio-env-missing':
                child['env'] = {'FIXTURE': '${' + FIXTURE_ENV + '}'}
            else:
                child = {'ref': 'legacy-child', 'name': 'legacy-child',
                         'transport': 'streamable-http', 'url': f'http://127.0.0.1:{free_port()}/mcp',
                         'headers': {'Authorization': 'Bearer ${' + FIXTURE_ENV + '}'}}
        if case in OAUTH_CASES:
            child = {'ref': 'legacy-child', 'name': 'legacy-child', 'transport': 'streamable-http',
                     'url': f'http://127.0.0.1:{free_port()}/mcp', 'oauth': {'enabled': True}}
            registry_path.parent.mkdir(mode=0o700)
            registry_path.write_text(json.dumps([child]))
            if case != 'oauth-missing':
                resource = child['url'] if case == 'oauth-ready' else child['url'] + '/different'
                client = {'client_id': 'disposable-public-client', 'resource': resource,
                          'issuer': 'https://issuer.example', 'token_endpoint': 'https://issuer.example/token'}
                token = dict(client, access_token='disposable-synthetic-token', token_type='Bearer',
                             expires_at=int(time.time()) + 600)
                oauth_state = registry_path.with_name('mcp-oauth-state.json')
                oauth_state.write_text(json.dumps({'clients': {'legacy-child': client},
                                                  'tokens': {'legacy-child': token}}))
                oauth_state.chmod(0o600)
        etc.joinpath('mcp-supervisor.json').write_text(json.dumps([child]))
        previous_registry = registry_path.read_bytes() if registry_path.exists() else None
        if case in ('same', 'busy'):
            for name in ('shellmcp-workers', 'shellmcp-sequence-workers'):
                workers = etc / name
                workers.mkdir(mode=0o700)
                workers.joinpath('.capacity.lock').touch(mode=0o600)
        if case == 'busy':
            op = hashlib.sha256(b'active-fixture-operation').hexdigest()
            worker = etc / 'shellmcp-sequence-workers' / op
            worker.mkdir(mode=0o700)
            lease = cleanup.enter_context((worker / 'worker.lock').open('wb'))
            fcntl.flock(lease, fcntl.LOCK_EX | fcntl.LOCK_NB)
        if case == 'rollback':
            etc.parent.chmod(0o500)
            cleanup.callback(etc.parent.chmod, 0o700)
        if case == 'root':
            assert not ROOT_PLIST.exists(), 'requires disposable runner'
            root_fixture = home / 'root-fixture.plist'
            root_fixture.write_bytes(plistlib.dumps({'Label': CLIENT, 'ProgramArguments': ['/bin/sleep', '300']}))
            run('sudo', '-n', 'install', '-m', '644', root_fixture, ROOT_PLIST, check=True)
            cleanup.callback(run, 'sudo', '-n', 'rm', ROOT_PLIST, check=True)
        else:
            for label, script in zip(LABELS, ('run_shellmcp.sh', 'run_hub.sh', 'run_auto_update.sh')):
                wrapper = install / 'bin' / script
                wrapper.write_text('#!/bin/sh\nexec /bin/sleep 300\n')
                wrapper.chmod(0o700)
                load_agent(agents, label, [str(wrapper)])
                cleanup.callback(run, 'launchctl', 'bootout', f'{DOMAIN}/{label}')
        foreign_plist = agents / f'{DEPENDENT}.plist'
        foreign_loaded = False
        foreign_before = None
        foreign_link = None
        if case.startswith('launch-agent-') or case == 'same':
            # An arbitrary launch agent, not a known BezHands service. Check
            # unloaded definitions too: their next start must remain possible.
            foreign = {'Label': DEPENDENT, 'ProgramArguments': ['/bin/sleep', '300']}
            if case == 'launch-agent-args':
                foreign['ProgramArguments'].append(str(install / 'bin/run_tunnel.sh'))
            if case == 'launch-agent-cwd':
                foreign['WorkingDirectory'] = str(etc)
                foreign['RunAtLoad'] = True
                foreign['KeepAlive'] = True
                foreign_loaded = True
            if case == 'launch-agent-env':
                foreign['EnvironmentVariables'] = {'PATH': f'/usr/bin:{install}/bin'}
            if case == 'launch-agent-data-date':
                foreign['Payload'] = b'disposable-binary-data'
                foreign['Updated'] = datetime.datetime(2026, 1, 1, 12, 0, 0)
            if case == 'launch-agent-symlink':
                target = home / 'linked-agent.plist'
                target.write_bytes(plistlib.dumps(foreign, fmt=plistlib.FMT_BINARY))
                foreign_plist.symlink_to(target)
                foreign_before = target.read_bytes()
                foreign_link = os.readlink(foreign_plist)
            elif case == 'launch-agent-invalid':
                foreign_plist.write_bytes(b'not a plist')
                foreign_before = foreign_plist.read_bytes()
            else:
                foreign_plist.write_bytes(plistlib.dumps(foreign, fmt=plistlib.FMT_BINARY))
                foreign_before = foreign_plist.read_bytes()
            if foreign_loaded:
                run('launchctl', 'bootstrap', DOMAIN, foreign_plist, check=True)
                cleanup.callback(run, 'launchctl', 'bootout', f'{DOMAIN}/{DEPENDENT}')
        if case == 'same':
            # Exercise the existing service and its on-disk paths after a restart.
            config = etc / 'grepmesh.json'
            config.write_text('fixture')
            grep_bin = install / 'bin/grepmesh-mcp'
            grep_bin.write_text('#!/bin/sh\n[ -f "$2" ] && exec /bin/sleep 300\n')
            grep_bin.chmod(0o700)
            grep = install / 'bin/run_grepmesh.sh'
            grep.write_text(f'#!/bin/sh\nexec {quote(str(grep_bin))} --config {quote(str(config))}\n')
            grep.chmod(0o700)
            load_agent(agents, GREP, [str(grep)])
            cleanup.callback(run, 'launchctl', 'bootout', f'{DOMAIN}/{GREP}')
        env = dict(os.environ, HOME=str(home), GPTADMIN_USER_HOME=str(home), GPTADMIN_INSTALL_MODE='user',
                   GPTADMIN_CONFIG_DIR=str(full / 'config'), GPTADMIN_ROOT=str(full),
                   GPTADMIN_ENV_FILE=str(full / 'fixture-no-env'), GPTADMIN_MESH_MODE='off',
                   GPTADMIN_HUB_HOST='127.0.0.1', GPTADMIN_HUB_PORT=str(port), PUBLIC_ORIGIN=origin,
                   CTL_TOKEN=CTL, SHELL_TOKEN='disposable-shell', SHELL_NAME='full-fixture',
                   ADMIN_PASSWORD=secrets.token_urlsafe(24), SHELL_DEFAULT_CWD=tmp, QUEUE_LONG_POLL_TIMEOUT_S='2')
        if case in ENV_CASES:
            env.pop(FIXTURE_ENV, None)
            if case == 'env-ready':
                env[FIXTURE_ENV] = 'disposable-fixture-value'
        if case == 'offline':
            env['GPTADMIN_NODE_SEED'] = hub_url
        full.joinpath('node.env.json').write_text(json.dumps({'PUBLIC_ORIGIN': origin}))
        log = home / 'full.log'
        with log.open('w') as stream:
            # The product binary is the public boundary; its output and filesystem
            # effects are observed without importing product internals.
            proc = subprocess.Popen([binary], cwd=home, env=env, stdout=stream, stderr=stream)
        def stop():
            if proc.poll() is None:
                proc.terminate()
                try:
                    proc.wait(timeout=8)
                except subprocess.TimeoutExpired:
                    proc.kill()
                    proc.wait(timeout=5)
        cleanup.callback(stop)
        wait(lambda: 'online' in json.dumps(request(origin, '/servers')), 'Full did not accept polling', log)
        if baseline:
            try:
                wait(lambda: not loaded(CLIENT), 'BASELINE: same-hub client stayed loaded', log, seconds=5)
            except AssertionError as exc:
                assert loaded(CLIENT) and etc.joinpath('gptadmin.env').exists()
                if baseline == '--capacity-lock-baseline':
                    assert 'worker directories are not empty' in log.read_text(), str(exc)
                    assert not list(full.glob('legacy-client-*/restore.sh'))
                print(exc)
                return 42
            raise AssertionError('Expected the old product to leave the standalone client running')
        cli = str(Path(__file__).resolve().parents[3] / 'cli.py')
        if case == 'root':
            load_agent(agents, FULL, ['/bin/sleep', '300'])
            cleanup.callback(run, 'launchctl', 'bootout', f'{DOMAIN}/{FULL}')
            status = json.loads(run(sys.executable, cli, 'status', '--json', env=env, check=True).stdout)
            assert 'sudo' in status['legacy_root_client']['command']
        if case in CREDENTIAL_CASES:
            if case in ('env-ready', 'oauth-ready'):
                wait(lambda: 'legacy client archived' in log.read_text(),
                     'configured child blocked retirement', log)
                assert not any(loaded(label) for label in LABELS)
                registry = json.loads(registry_path.read_text())
                assert [item['ref'] for item in registry] == ['legacy-child']
                assert len(list(full.glob('legacy-client-*/restore.sh'))) == 1
                return
            reason = 'environment variable' if case in ENV_CASES else 'needs its credential'
            wait(lambda: reason in log.read_text() or 'legacy client archived' in log.read_text(),
                 'credential decision not observed', log)
            assert reason in log.read_text(), f'{case}: legacy client retired without usable credential'
            assert etc.joinpath('gptadmin.env').is_file() and install.is_dir()
            assert all(loaded(label) and (agents / f'{label}.plist').exists() for label in LABELS)
            assert not list(full.glob('legacy-client-*/restore.sh'))
            if previous_registry is None:
                assert not registry_path.exists()
            else:
                assert registry_path.read_bytes() == previous_registry
            return
        if case in DEPENDENCY_ALLOW_CASES:
            wait(lambda: 'legacy client archived' in log.read_text(),
                 'safe dependency blocked retirement', log)
            assert not any(loaded(label) or (agents / f'{label}.plist').exists() for label in LABELS)
            assert len(list(full.glob('legacy-client-*/restore.sh'))) == 1
            registry = json.loads(registry_path.read_text())
            assert [item['ref'] for item in registry] == ['legacy-child'], registry
            assert foreign_plist.read_bytes() == foreign_before
            if foreign_link is not None:
                assert os.readlink(foreign_plist) == foreign_link
            assert not loaded(DEPENDENT)
            return
        if case in DEPENDENCY_BLOCK_CASES:
            reason = {
                'duplicate-path': 'depends on legacy installation paths',
                'disabled-child': 'disabled in full',
                'cwd-conflict': 'already has a different address or command',
                'launch-agent-invalid': 'cannot inspect launch agent',
            }.get(case, 'depends on legacy installation paths')
            wait(lambda: reason in log.read_text() or 'legacy client archived' in log.read_text(),
                 'dependency decision not observed', log)
            label = 'legacy-child' if case in ('duplicate-path', 'disabled-child', 'cwd-conflict') else DEPENDENT
            assert reason in log.read_text() and label in log.read_text(), (
                f'{case}: legacy client retired despite dependency on its paths')
            assert etc.joinpath('gptadmin.env').is_file() and install.is_dir()
            assert all(loaded(label) and (agents / f'{label}.plist').exists() for label in LABELS)
            assert not list(full.glob('legacy-client-*/restore.sh'))
            if previous_registry is None:
                assert not registry_path.exists()
            else:
                assert registry_path.read_bytes() == previous_registry
            if case.startswith('launch-agent-'):
                assert foreign_plist.read_bytes() == foreign_before
                if foreign_link is not None:
                    assert os.readlink(foreign_plist) == foreign_link
                assert loaded(DEPENDENT) == foreign_loaded
            return
        if case != 'same':
            reason = {'other': 'different hub', 'busy': 'worker directories are not empty',
                      'offline': 'full is not ready', 'credential': 'legacy-child', 'root': 'LaunchDaemon',
                      'rollback': 'archive gptadmin'}[case]
            wait(lambda: reason in log.read_text(), reason, log)
            assert etc.joinpath('gptadmin.env').exists() and install.is_dir()
            if case != 'root':
                assert all(loaded(label) and (agents / f'{label}.plist').exists() for label in LABELS)
            else:
                assert ROOT_PLIST.read_bytes() == root_fixture.read_bytes()
                assert status['legacy_root_client']['command'] in log.read_text()
            assert not (full / 'config/shellmcp-mcp.json').exists()
            return
        wait(lambda: 'legacy client archived' in log.read_text(), 'retirement did not complete', log)
        assert not any(loaded(label) or (agents / f'{label}.plist').exists() for label in LABELS)
        backups = list(full.glob('legacy-client-*/restore.sh'))
        assert len(backups) == 1 and os.access(backups[0], os.X_OK)
        assert list(backups[0].parent.rglob('gptadmin.env'))
        registry = json.loads((full / 'config/shellmcp-mcp.json').read_text())
        assert [item['ref'] for item in registry] == ['legacy-child'], registry
        body = {'target': 'shell:full-fixture', 'tool': 'shell_exec', 'background': True,
                'args': {'cmd': 'printf full-still-works'}}
        try:
            job = request(origin, '/mcp-relay/call', body)
        except urllib.error.HTTPError as error:
            if error.code != 428:
                raise
            body['context'] = re.search(rb'"context"\s*:\s*"([^"]+)"', error.read())[1].decode()
            job = request(origin, '/mcp-relay/call', body)
        def completed():
            receipt = request(origin, '/mcp-relay/job/' + job['job_id'])
            return receipt['status'] == 'completed' and 'full-still-works' in json.dumps(receipt)

        wait(completed, 'Full did not return a successful command receipt', log)
        if not loaded(FULL):
            # Registration is required by the CLI, which should not infer an
            # installation merely from files on disk.
            load_agent(agents, FULL, ['/bin/sleep', '300'])
            cleanup.callback(run, 'launchctl', 'bootout', f'{DOMAIN}/{FULL}')
        status = run(sys.executable, cli, 'status', '--json', env=env, check=True)
        assert json.loads(status.stdout)['role'] == 'full', status.stdout
        setup = run(sys.executable, cli, 'setup', '--role', 'client', env=env)
        assert setup.returncode and 'уже установлен BezHands full' in setup.stderr + setup.stdout, setup
        installer = str(Path(cli).parent / 'deploy/install.sh')
        boot = run('bash', installer, env=dict(env, GPTADMIN_INSTALL_ROLE='client'))
        assert boot.returncode and 'уже установлен BezHands full' in boot.stderr, boot
        assert foreign_plist.read_bytes() == foreign_before and not loaded(DEPENDENT)
        assert loaded(GREP) and config.read_text() == 'fixture'
        run('launchctl', 'kickstart', '-k', f'{DOMAIN}/{GREP}', check=True)
        wait(lambda: 'state = running' in run('launchctl', 'print', f'{DOMAIN}/{GREP}').stdout,
             'existing GrepMesh did not restart from its original paths', log)
        stop()
        run(backups[0], check=True)
        assert all(loaded(label) for label in LABELS)
        assert etc.joinpath('mcp-supervisor.json').exists()
        print('same-hub client retired, child transferred, command accepted, GrepMesh restarted, restore worked')


if __name__ == '__main__':
    assert sys.platform == 'darwin' and os.geteuid()
    run('launchctl', 'print', DOMAIN, check=True)
    assert not any(loaded(label) for label in (*LABELS, FULL, GREP, DEPENDENT))
    if len(sys.argv) > 2:
        if sys.argv[2] in ('--credential-regressions', '--dependency-regressions'):
            failures = []
            cases = CREDENTIAL_CASES if sys.argv[2] == '--credential-regressions' else DEPENDENCY_CASES
            for variant in cases:
                try:
                    scenario(sys.argv[1], variant)
                except AssertionError as error:
                    failures.append(f'{variant}: {error}')
                    print(f'{variant}: FAILED: {error}', flush=True)
                else:
                    print(f'{variant}: passed', flush=True)
            assert not failures, '\n'.join(failures)
            sys.exit(0)
        assert sys.argv[2] in ('--baseline', '--capacity-lock-baseline')
        sys.exit(scenario(sys.argv[1], 'same', baseline=sys.argv[2]))
    for variant in ('other', 'busy', 'offline', 'credential', 'root', 'rollback', 'same'):
        scenario(sys.argv[1], variant)
        print(f'{variant}: passed', flush=True)
