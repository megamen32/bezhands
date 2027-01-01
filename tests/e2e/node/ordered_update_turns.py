"""Three voters update one after another, and never two at a time.

Every update here is what the installer does: ask for the turn, stop the hub and
its mesh daemon, start the next version, look at it, say that it is through. The
first member coordinates.
Run inside a fresh network namespace: sudo unshare -n python3 ordered_update_turns.py NODE NEXT_NODE MESH_BIN_DIR
"""
import argparse
from concurrent.futures import ThreadPoolExecutor
from contextlib import ExitStack
import json
from pathlib import Path
import signal
import subprocess as sp
from tempfile import TemporaryDirectory
import time
from urllib.error import HTTPError
from urllib.request import Request, urlopen

import ordered_slow_commit
from ordered_ingress import start_ingress
from ordered_mesh import main, stop, wait

ABSENT, TERM = 75, 45


def exercise(root, stack, namespaces, nodes, processes, configs, token, in_node, owner, reader_ready):
    start_ingress(root, namespaces[1][0], nodes, stack, stop, fleet=True)
    for env in configs:
        env.update(GPTADMIN_UPDATE_ABSENT_AFTER=f'{ABSENT}s', GPTADMIN_UPDATE_TURN_TERM=f'{TERM}s')
    ordered_slow_commit.follow_any_coordinator(root, stack, namespaces, nodes, processes, configs)
    control, first = configs[0]['CTL_TOKEN'], nodes[0]['node_id']
    names = 'abc'

    def call(member, path, body=None):
        request = Request(f'http://127.0.0.1:{4300 + member}{path}', None if body is None else json.dumps(body).encode(),
                          {'Content-Type': 'application/json', 'Authorization': 'Bearer ' + control})
        try:
            with urlopen(request, timeout=20) as reply:
                return reply.status, json.loads(reply.read() or b'null')
        except HTTPError as error:
            return error.code, json.loads(error.read() or b'null')

    def running(member):
        with in_node(member):
            row = call(member, '/version')[1]
        return dict(build_version=int(row['build_version']), git_commit=row['git_commit'])

    def turn(member, action='take'):
        with in_node(member):
            status, answer = call(member, '/admin/api/node/update-turn', dict(action=action, target=target))
        assert status in (200, 409), (status, answer)
        return '' if status == 200 else answer['detail']

    def off(member):
        for process in processes[member]:
            stop(process)

    def on(member, binary):
        folder = root / nodes[member]['name']
        (folder / 'core.sock').unlink(missing_ok=True)
        log = stack.enter_context((folder / 'dev.log').open('ab'))
        started = []
        for command in ([args.mesh / 'meshd', '--config', folder / 'meshd.toml'], [binary]):
            process = sp.Popen([*namespaces[member][0], *map(str, command)], cwd=folder, env=configs[member], stdout=log, stderr=log)
            stack.callback(stop, process)
            started.append(process)
            wait('mesh daemon', (folder / 'core.sock').exists)
        processes[member] = tuple(started)

    def update(member):
        off(member)
        time.sleep(1)
        on(member, args.next)
        wait(f'{names[member]} runs the next version', lambda: running(member) == target)
        turn(member, 'release')

    def granted(member, label, seconds=60):
        begin, why = time.monotonic(), None
        while time.monotonic() - begin < seconds:
            if not (why := turn(member)):
                print(f'PASS {label} ({time.monotonic() - begin:.0f} s)', flush=True)
                return
            time.sleep(1)
        raise AssertionError(f'{label}: still refused: {why}')

    def refused(member, words, label):
        why = turn(member)
        assert why and any(word in why for word in words), f'{label}: {why!r}'
        print(f'PASS {label}: {why}', flush=True)

    target = dict(build_version=1 << 20, git_commit='0' * 40)
    wait('the first member coordinates', lambda: [owner(member) for member in range(3)] == [first] * 3)
    granted(2, 'a voter gets the turn when all follow the coordinator', 120)
    refused(1, ['другой сервер'], 'the one that promised it takes none itself')
    old = running(0)
    off(2)
    on(2, args.next)
    target = None
    wait('the next version answers', lambda: running(2) != old)
    target = running(2)
    time.sleep(15)
    refused(1, ['ещё не закончил', 'другой сервер'], 'c runs the next version, its installer still looks at it')
    off(2)
    refused(1, ['не отвечает', 'другой сервер'], 'the installer of c goes back to the former version')
    on(2, args.binary)
    wait('the network is whole again', lambda: running(2) == old and [owner(member) for member in range(3)] == [first] * 3)
    turn(2, 'release')
    granted(1, 'c went back and its installer is through', 30)
    turn(1, 'release')

    granted(2, 'c asks and gets the turn')
    off(2)
    on(2, args.binary)
    begin = time.monotonic()
    wait('c is up again', lambda: running(2) == old)
    refused(1, ['другой сервер', 'ещё не закончил'], 'the installer of c died right after the answer')
    granted(1, 'nobody speaks for c, its turn runs out', 90)
    assert time.monotonic() - begin > TERM - 15
    turn(1, 'release')

    outcomes = []
    with ThreadPoolExecutor(2) as pool:
        # in_node moves the calling thread, so each member keeps a thread of its own.
        for _ in range(8):
            both = list(pool.map(turn, (1, 2)))
            assert both.count('') < 2, 'two voters got the turn at once'
            outcomes.append(both.count(''))
            print('  ', both, flush=True)
            for member in (1, 2):
                turn(member, 'release')
    assert outcomes.count(1) >= 6, 'both stood back too often'
    print(f'PASS two that ask at once: {outcomes.count(1)} of 8 times one of them went on, never both', flush=True)

    refused(0, ['ведущий обновляется последним'], 'the coordinator waits')
    granted(1, 'b goes first')
    refused(2, ['обновляется сам', 'другой сервер', 'уже пропустил'], 'c waits for it')
    off(2)
    on(2, args.binary)
    wait('c is up again', lambda: running(2) == old)
    refused(2, ['обновляется сам', 'уже пропустил', 'ещё не догнал'], 'c restarted, forgot its promise and still waits')
    update(1)
    granted(2, 'c may go once b is back')
    update(2)
    granted(0, 'the coordinator goes last')
    update(0)
    wait('the first member coordinates again', lambda: [owner(member) for member in range(3)] == [first] * 3)
    granted(1, 'after a whole round the turn is free')
    turn(1, 'release')

    target = dict(target, build_version=target['build_version'] + 1)
    processes[2][1].send_signal(signal.SIGSTOP)
    refused(1, ['не отвечает'], 'the hub of c hangs, perhaps only for a moment')
    time.sleep(ABSENT + 20)
    granted(1, 'c is there but has been behind for long, b goes on without it')
    turn(1, 'release')
    processes[2][1].send_signal(signal.SIGCONT)
    off(2)
    on(2, args.binary)
    wait('c runs again', lambda: running(2) == old)
    granted(2, 'c is back with an old version and catches up', 120)
    assert owner(0) == first


if __name__ == '__main__':
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument('binary', type=Path)
    parser.add_argument('next', type=Path)
    parser.add_argument('mesh', type=Path)
    args = ordered_slow_commit.args = parser.parse_args()
    args.binary, args.next, args.mesh = (path.resolve(strict=True) for path in (args.binary, args.next, args.mesh))
    with TemporaryDirectory(prefix='gptadmin-turns-') as tmp, ExitStack() as resources:
        main(Path(tmp), resources, args.binary, args.mesh, member_recovery=True, update=exercise, third_member=True, fleet=True)
