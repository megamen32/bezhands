"""Hang a Hub as a whole, which no lock and no disk explains.

Three voting Hubs: the one that leads is stopped while its mesh daemon goes on.
Its role must pass to a neighbour, and a restart of a few seconds must not cost
it. With --restart, instead, two Hubs without neighbours that started their mesh
daemons themselves: one is stopped and must be ended, so that its service
manager starts it again; the other only waits for its disk and must be left
alone. That takes seven minutes. With --cooldown, a service that hangs again
within the hour, with a new process and a new mesh daemon, must be left alone.
Run inside a fresh network namespace:
sudo unshare -n python3 ordered_hung_node.py NODE MESH_BIN_DIR [--restart|--cooldown]
"""
import argparse
from contextlib import ExitStack, suppress
import json
import os
import secrets
from pathlib import Path
import signal
import subprocess as sp
import sys
from tempfile import TemporaryDirectory
import threading
import time
from urllib.error import URLError
from urllib.request import urlopen

from ordered_ingress import routed, start_ingress
from ordered_mesh import main, run, stop, wait
from ordered_slow_commit import daemon, entry_requests, status_of, stop_disk, CLIENT


def role_leaves_hung_hub(root, stack, namespaces, nodes, processes, configs, token, *_):
    start_ingress(root, namespaces[1][0], nodes, stack, stop, fleet=True)
    call = entry_requests(token)['call']
    directories = [root / node['name'] for node in nodes]
    first, second = nodes[0]['node_id'], nodes[2]['node_id']

    def owners():
        return {daemon(directory, 'GET', '/v1/status')['owner_node_id'] for directory in directories}
    wait('entry opens', lambda: call() == 200)
    wait('members agree', lambda: owners() == {first})

    # A restart, orderly or not, that ends in time.
    for how in (signal.SIGTERM, signal.SIGKILL):
        processes[0][1].send_signal(how)
        processes[0][1].wait()
        time.sleep(3)
        log = stack.enter_context((directories[0] / 'dev.log').open('ab'))
        hub = sp.Popen([*namespaces[0][0], str(args.binary)], cwd=directories[0], env=configs[0], stdout=log, stderr=log)
        stack.callback(stop, hub)
        processes[0] = processes[0][0], hub
        for _ in range(15):
            assert owners() == {first}, 'a short restart moved the role'
            time.sleep(1)
        assert call() == 200
    print('a restart of 3 s: the role stayed', flush=True)

    begin = time.monotonic()
    processes[0][1].send_signal(signal.SIGSTOP)
    wait('the role leaves the hung Hub', lambda: owners() == {second})
    moved = time.monotonic() - begin
    wait('the successor serves', lambda: call() == 200)
    print(f'a hung Hub lost the role after {moved:.0f} s, commands run again after {time.monotonic() - begin:.0f} s', flush=True)
    assert moved < 20
    time.sleep(5)
    processes[0][1].send_signal(signal.SIGCONT)
    runs = directories[2] / 'hung-hub-runs'
    status, receipt = routed('/mcp-relay/call', token, dict(
        target='shell:c', tool='shell_exec', idempotency_key=secrets.token_hex(16),
        arguments=dict(argv=['/bin/sh', '-c', 'echo ran >> "$1"', 'sh', str(runs)], run_as_user='root', timeout=5)))
    assert status in (200, 202), (status, receipt)
    for _ in range(20):
        assert owners() == {second}, 'the role returned at once'
        assert call() == 200
        time.sleep(1)
    assert runs.read_text().splitlines() == ['ran'], ('both Hubs, or none, ran the command', receipt)
    # Five minutes pass here: the process stayed well, so the role may return.
    daemon(directories[0], 'POST', '/v1/withdraw', dict(for_ms=0))
    wait('the role returns', lambda: owners() == {first})
    wait('entry serves again', lambda: call() == 200)
    print('the woken Hub follows its successor and leads again later', flush=True)


def lonely_hub(root, stack, name, port):
    directory = root / name
    directory.mkdir()
    env = dict(PATH=os.environ['PATH'], HOME=str(directory), CTL_TOKEN='control', SHELL_TOKEN='shell',
               SHELL_NAME=name, GPTADMIN_HUB_PORT=str(port), GPTADMIN_CONFIG_DIR=str(directory), GPTADMIN_ROOT=str(directory),
               GPTADMIN_MESH_MODE='ordered', GPTADMIN_MESHD_BIN=str(args.mesh / 'meshd'),
               GPTADMIN_MESH_ROSTER_BIN=str(args.mesh / 'mesh-roster'))
    log = stack.enter_context((directory / 'dev.log').open('ab'))
    hub = sp.Popen([str(args.binary)], cwd=directory, env=env, stdout=log, stderr=log)
    stack.callback(stop, hub)

    def healthy():
        try:
            return urlopen(f'http://127.0.0.1:{port}/healthz', timeout=3).status == 200
        except (URLError, OSError):
            return False
    wait(f'{name} works', healthy)
    wait(f'{name} has its mesh daemon', lambda: list(directory.rglob('core.sock')))
    time.sleep(5)
    return hub, healthy, lambda: (directory / 'dev.log').read_text(errors='replace')


def hung_process_is_restarted(root, stack):
    sp.run(['ip', 'link', 'set', 'lo', 'up'], check=True)
    hung, _, journal = lonely_hub(root, stack, 'hung', 4700)
    slow, healthy, slow_journal = lonely_hub(root, stack, 'slow', 4701)
    disk = stop_disk(stack, slow.pid, 390)

    def write():
        with suppress(OSError):  # nobody answers while the disk stands still
            status_of('http://127.0.0.1:4701/register', CLIENT)
    threading.Thread(target=write, daemon=True).start()
    hung.send_signal(signal.SIGSTOP)
    begin = time.monotonic()
    code = hung.wait(timeout=360)
    print(f'the hung process ended after {time.monotonic() - begin:.0f} s with {code}', flush=True)
    assert code == -signal.SIGKILL, 'a stopped process can only be killed'
    assert 'went silent and is being restarted' in journal(), journal()[-2000:]
    time.sleep(375 - (time.monotonic() - begin))
    assert slow.poll() is None, slow_journal()[-3000:]
    assert 'ordered state is held' in slow_journal(), 'the disk did not stop'
    stop(disk)
    wait('the disk returns', healthy)
    print('a disk that stood still for six minutes: no restart', flush=True)


def arm_watch(directory, meshd):
    child = sp.Popen([meshd, '--config', directory / 'meshd.toml'])
    try:
        # Wait for the child to bind, not for a leftover socket file.
        def arm():
            assert child.poll() is None, f'meshd exited with {child.returncode}'
            with suppress(OSError):
                return daemon(directory, 'POST', '/v1/ready',
                              dict(for_ms=1000, restart_after_ms=2000))['restarts']
            return False
        wait('real meshd accepts the parent readiness watch', arm)
        print('armed', flush=True)
        signal.raise_signal(signal.SIGSTOP)
    finally:
        stop(child)


def restart_cooldown(root):
    """Restart both processes: a second hang must not get a fresh budget."""
    run('ip', 'link', 'set', 'lo', 'up')
    root.chmod(0o700)
    signer = args.mesh / 'mesh-roster'
    node_id = run(signer, 'keygen', '--key', root / 'node.key').decode().strip()
    run(signer, 'keygen', '--key', root / 'domain.key')
    now = int(time.time())
    (root / 'draft').write_text(json.dumps(dict(
        domain_id='cooldown', format='mesh-roster/2', serial=1, issued_at=now,
        expires_at=now + 3600, max_staleness=3600, revoked_nodes=[], relays=[],
        nodes=[dict(name='solo', node_id=node_id, priority=0, roles=['candidate'])])))
    (root / 'signed').write_bytes(run(signer, 'sign', root / 'draft', '--key', root / 'domain.key'))
    config = dict(socket_path=str(root / 'core.sock'), key_path=str(root / 'node.key'),
                  domain_pubkey=(root / 'domain.key.pub').read_text().strip(),
                  roster_file=str(root / 'signed'), roster_cache=str(root / 'cache'), use_n0_public_relays=False)
    (root / 'meshd.toml').write_text('\n'.join(f'{key} = {json.dumps(value)}' for key, value in config.items()))

    def generation(must_exit):
        log = root / ('first.log' if must_exit else 'second.log')
        with log.open('wb') as output:
            parent = sp.Popen([sys.executable, __file__, '--arm-watch', str(root), str(args.mesh / 'meshd')],
                              start_new_session=True, stdout=output, stderr=output)
            try:
                def armed():
                    assert parent.poll() is None, log.read_text()
                    return 'armed' in log.read_text()
                try:
                    wait('parent armed its watch: ' + log.name, armed)
                except AssertionError as error:
                    raise AssertionError(log.read_text()) from error
                if must_exit:
                    assert parent.wait(timeout=17) == -signal.SIGKILL, log.read_text()
                    wait('the first daemon closes its socket', lambda: not (root / 'core.sock').exists())
                else:
                    try:
                        parent.wait(timeout=16)
                    except sp.TimeoutExpired:
                        print('second hung process survived the kill deadline after both processes restarted', flush=True)
                    else:
                        raise AssertionError('watchdog restarted the same node twice inside an hour: ' + log.read_text())
            finally:
                with suppress(ProcessLookupError):
                    os.killpg(parent.pid, signal.SIGKILL)
                parent.wait()
    generation(must_exit=True)
    generation(must_exit=False)


if __name__ == '__main__':
    if len(sys.argv) == 4 and sys.argv[1] == '--arm-watch':
        arm_watch(Path(sys.argv[2]), Path(sys.argv[3]))
        sys.exit()
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('binary', type=Path)
    parser.add_argument('mesh', type=Path)
    modes = parser.add_mutually_exclusive_group()
    modes.add_argument('--restart', action='store_true')
    modes.add_argument('--cooldown', action='store_true')
    args = parser.parse_args()
    args.binary, args.mesh = args.binary.resolve(strict=True), args.mesh.resolve(strict=True)
    with TemporaryDirectory(prefix='gptadmin-hung-') as tmp, ExitStack() as resources:
        if args.restart:
            hung_process_is_restarted(Path(tmp), resources)
        elif args.cooldown:
            restart_cooldown(Path(tmp))
        else:
            main(Path(tmp), resources, args.binary, args.mesh, member_recovery=True, update=role_leaves_hung_hub,
                 third_member=True, fleet=True)
