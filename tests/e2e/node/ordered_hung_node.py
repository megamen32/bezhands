"""Hang a Hub as a whole, which no lock and no disk explains.

Three voting Hubs: the one that leads is stopped while its mesh daemon goes on.
Its role must pass to a neighbour, and a restart of a few seconds must not cost
it. With --restart, instead, two Hubs without neighbours that started their mesh
daemons themselves: one is stopped and must be ended, so that its service
manager starts it again; the other only waits for its disk and must be left
alone. That takes seven minutes. Run inside a fresh network namespace:
sudo unshare -n python3 ordered_hung_node.py NODE MESH_BIN_DIR [--restart]
"""
import argparse
from contextlib import ExitStack, suppress
import os
import secrets
from pathlib import Path
import signal
import subprocess as sp
from tempfile import TemporaryDirectory
import threading
import time
from urllib.error import URLError
from urllib.request import urlopen

from ordered_ingress import routed, start_ingress
from ordered_mesh import main, stop, wait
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
    stack.callback(processes[0][1].send_signal, signal.SIGCONT)
    wait('the role leaves the hung Hub', lambda: owners() == {second})
    moved = time.monotonic() - begin
    assert moved <= 15, f"role took {moved:.1f} s to leave the hung Hub"
    wait('the successor serves', lambda: call() == 200)
    print(f'a hung Hub lost the role after {moved:.0f} s, entry answers again after {time.monotonic() - begin:.0f} s', flush=True)
    time.sleep(5)
    processes[0][1].send_signal(signal.SIGCONT)
    runs = directories[2] / 'hung-hub-runs'
    key = secrets.token_hex(16)
    command = dict(target='shell:c', tool='shell_exec', idempotency_key=key,
                   arguments=dict(argv=['/bin/sh', '-c', 'echo ran >> "$1"', 'sh', str(runs)],
                                  run_as_user='root', timeout=5))
    status, receipt = routed('/mcp-relay/call', token, command)
    assert status in (200, 202), (status, receipt)
    for _ in range(20):
        assert owners() == {second}, 'the role returned at once'
        assert call() == 200
        time.sleep(1)
    assert runs.exists() and runs.read_text().splitlines() == ['ran'], (
        'the entry command must execute exactly once', receipt)
    print('one coordinator after SIGCONT; entry command executed once', flush=True)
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


if __name__ == '__main__':
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('binary', type=Path)
    parser.add_argument('mesh', type=Path)
    parser.add_argument('--restart', action='store_true')
    args = parser.parse_args()
    args.binary, args.mesh = args.binary.resolve(strict=True), args.mesh.resolve(strict=True)
    with TemporaryDirectory(prefix='gptadmin-hung-') as tmp, ExitStack() as resources:
        if args.restart:
            hung_process_is_restarted(Path(tmp), resources)
        else:
            main(Path(tmp), resources, args.binary, args.mesh, member_recovery=True, update=role_leaves_hung_hub,
                 third_member=True, fleet=True)
