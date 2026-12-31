"""Four candidates of one signed roster; three are switched off.

No right can change while three of four voters are away, because every change
asks the majority. One root command on the fourth makes it the only candidate:
it issues a token again. The three come back on the order they left, read the
new one and never lead on the old. The way back has two steps: the command
brings the candidates back under the fourth node, so they receive the rights it
changed; the node signs the saved order once a majority holds them, and the
right made alone is not undone.
Run inside a fresh network namespace: sudo unshare -n python3 manual_leader.py NODE MESH_BIN_DIR
"""
import argparse
from contextlib import ExitStack
import json
from pathlib import Path
import shutil
import subprocess as sp
from tempfile import TemporaryDirectory
import threading
import time
from urllib.error import HTTPError
from urllib.request import Request, urlopen

from ordered_mesh import main, stop, wait

LONE = 3
OTHERS = (0, 1, 2)
HOLDERS = (0, 1, LONE)  # the third member is a loopback-only Hub and holds no rights in this stand
HELLO = dict(jsonrpc='2.0', id=1, method='initialize', params=dict(
    protocolVersion='2025-03-26', capabilities={}, clientInfo=dict(name='manual-leader', version='1')))


def exercise(root, stack, namespaces, nodes, processes, configs, token, in_node, owner, reader_ready):
    control = configs[0]['CTL_TOKEN']
    home = root / nodes[LONE]['name']
    roster = home / 'mesh' / 'roster.json'
    saved = Path(str(roster) + '.before-manual-leader')
    key = roster.parent / 'domain.key'

    def ask(member, path, body=None, bearer='', method=None):
        request = Request(f'http://127.0.0.1:{4300 + member}{path}', None if body is None else json.dumps(body).encode(),
                          {'Content-Type': 'application/json', 'Authorization': 'Bearer ' + bearer}, method=method)
        with in_node(member):
            try:
                with urlopen(request, timeout=12) as reply:
                    return reply.status, json.loads(reply.read() or b'null')
            except HTTPError as error:
                return error.code, json.loads(error.read() or b'null')

    def writable(member):
        try:
            return ask(member, '/healthz')[1]['ordered'].get('writable')
        except OSError:
            return None  # a Hub that is still starting is an observation too

    def issue(member, name):
        return ask(member, '/admin/api/mcp/issue-token', dict(client_id=name, role='client', ttl_days=1), control)

    def admitted(member, client):
        return ask(member, '/mcp', HELLO, client['access_token'])

    def serials():
        return [json.loads((root / node['name'] / 'mesh' / 'roster.json').read_text())['roster']['serial'] for node in nodes]

    def order():
        """(priority, roles) of every node in the roster the fourth node holds."""
        rows = json.loads(roster.read_text())['roster']['nodes']
        return {row['name']: (row['priority'], row['roles']) for row in rows}

    def roles():
        return [owner(member) for member in range(4)]

    def held(member):
        """The rights a member holds; empty while it holds none."""
        path = root / nodes[member]['name'] / 'auth-continuity' / 'state.json'
        return json.loads(path.read_text()) if path.exists() else {}

    def shared():
        """Every member that holds rights holds the same."""
        states = [held(member) for member in HOLDERS]
        return all(state.get('generation', 0) > 0 for state in states) and len({state['digest'] for state in states}) == 1

    def command(answer, *flags):
        # On the node itself, as root, with the node's own environment.
        return sp.run(namespaces[LONE][0] + [str(args.binary), 'manual-leader', *flags], cwd=home, env=configs[LONE],
                      input=answer, capture_output=True, text=True, timeout=120)

    def until(label, predicate, seconds=90):
        end = time.monotonic() + seconds
        while time.monotonic() < end:
            try:
                if predicate():
                    return
            except (OSError, ValueError, KeyError):
                pass
            time.sleep(.2)
        raise AssertionError(label)

    first, fourth = nodes[0]['node_id'], nodes[LONE]['node_id']
    wait('the first member coordinates', lambda: roles() == [first] * 4)
    assert not key.exists(), 'the fourth node must not hold the signing key'
    before, previous = serials(), roster.read_bytes()
    assert len(set(before)) == 1, before
    candidates = {node['name']: (node['priority'], ['candidate']) for node in nodes}
    assert order() == candidates, order()
    wait('the followers hold the rights of the first member', shared)

    # Three of four voters off: the fourth keeps answering but changes no right.
    for member in OTHERS:
        stop(processes[member][1])
        stop(processes[member][0])
    away = [node['node_id'] for node in nodes[:LONE]]
    until('the fourth node sees the three as dead', lambda: all(
        json.loads((home / 'status').read_text())['alive_table'][id]['status'] == 'dead' for id in away))
    view = ask(LONE, '/healthz')[1]['ordered']
    refused, detail = issue(LONE, 'alone')
    print(f'three off: writable {view["writable"]} ({view["write_error"]}); a right change answers {refused} {str(detail)[:160]}', flush=True)
    assert view['writable'] is False and refused != 200, 'a node without the majority changed a right'

    # Without the signing key the command names the file to copy and changes nothing.
    refused = command('', '--yes')
    assert refused.returncode == 1 and 'нет ключа подписи' in refused.stderr and str(key) in refused.stderr, refused.stderr
    assert serials() == before and not saved.exists()
    shutil.copy(root / 'domain.key', key)

    # The plan comes first; a refusal at the prompt leaves everything as it was.
    declined = command('нет\n')
    assert declined.returncode == 0 and 'единственный кандидат и ведущий' in declined.stdout, declined.stdout
    assert 'manual-leader --restore' in declined.stdout and 'Отменено: ничего не изменено.' in declined.stdout, declined.stdout
    assert serials() == before and not saved.exists(), 'a declined prompt changed something'

    begun = time.monotonic()
    done = command('', '--yes')
    assert done.returncode == 0, done.stderr
    assert f'Готово: serial {before[0] + 1000}' in done.stdout and 'Путь назад' in done.stdout, done.stdout
    assert saved.read_bytes() == previous and serials()[LONE] == before[0] + 1000, serials()
    relays = {**candidates, **{node['name']: (node['priority'], ['relay']) for node in nodes[:LONE]}}
    assert order() == relays, order()
    until('the fourth node leads alone', lambda: roles()[LONE] == fourth and writable(LONE))
    # The lead alone is not enough: the node takes the rights over from its reader copy a moment later.
    issued = []

    def changes_a_right():
        status, answer = issue(LONE, 'alone')
        if status == 200:
            issued.append(answer)
        return status == 200

    until('the lone leader changes a right', changes_a_right, 90)
    client = issued[0]
    let_in = admitted(LONE, client)[0]
    assert let_in == 200, f'the token of the lone leader is answered {let_in}'
    print(f'the fourth node leads, issues a token and admits it {time.monotonic() - begun:.1f} s after the command', flush=True)
    again = command('', '--yes')
    assert again.returncode == 1 and 'уже единственный кандидат' in again.stderr, again.stderr
    assert saved.read_bytes() == previous, 'a repeated command replaced the saved order'

    # The three return together on the order they left: none of them may lead on it.
    samples, finished = [], threading.Event()
    stack.callback(finished.set)

    def sample():
        while not finished.is_set():
            samples.extend((member, writable(member)) for member in OTHERS)
            finished.wait(.1)

    threading.Thread(target=sample, daemon=True).start()
    for member in OTHERS:
        d = root / nodes[member]['name']
        log = stack.enter_context((d / 'restart.log').open('ab'))

        def relaunch(*parts, member=member, d=d, log=log):
            process = sp.Popen(namespaces[member][0] + [str(part) for part in parts], cwd=d, env=configs[member], stdout=log, stderr=log)
            stack.callback(stop, process)
            return process

        (d / 'core.sock').unlink(missing_ok=True)  # as the Node does before it starts its observer
        processes[member] = (relaunch(args.mesh / 'meshd', '--config', d / 'meshd.toml'), relaunch(args.binary))
    wait('every node reads the new order and names the fourth', lambda: roles() == [fourth] * 4 and serials() == [before[0] + 1000] * 4)
    time.sleep(5)
    finished.set()
    led = sorted({member for member, flag in samples if flag})
    assert not led, f'the returned members were writable: {led}'
    # A returned relay is no member of the new order: it keeps the rights it left with and
    # changes none, so it cannot undo what the lone leader decided. The way back carries them.
    def refused():
        return ask(0, '/admin/api/mcp/issue-token', dict(client_id='through-a-returned-member', role='client', ttl_days=1), control)

    until('a returned member refuses a right change', lambda: refused()[0] != 200, 30)
    print(f'three returned: {len(samples)} answers, none writable; one leader; a right change on a returned member answers {refused()}', flush=True)

    # The way back has two steps. The command brings the candidates back under the fourth node, so
    # they receive the rights it changed; the node signs the saved order once a majority holds them.
    current = serials()[LONE]
    restored = command('', '--restore', '--yes')
    assert restored.returncode == 0, restored.stderr
    assert f'Готово: serial {current + 1}' in restored.stdout and 'кандидаты вернулись под этим узлом' in restored.stdout, restored.stdout
    transition = {node['name']: (0 if member == LONE else node['priority'] + 1, ['candidate']) for member, node in enumerate(nodes)}
    assert order() == transition and saved.read_bytes() == previous, order()
    again = command('', '--restore', '--yes')
    assert again.returncode == 1 and 'уже возвращается' in again.stderr, again.stderr
    # The node signs the saved order as soon as a majority holds its rights, so the transition
    # order may be over before every status file names the fourth node again.
    wait('every node reads the way back', lambda: all(serial > current for serial in serials()))
    print(f'every node read the way back (leader now {sorted(set(roles()))}); a repeated restore changes nothing', flush=True)
    # A majority holds the rights of the fourth node: it signs the saved order and drops the saved file.
    until('the node returns the previous order', lambda: order() == candidates and not saved.exists(), 120)
    wait('the previous order returns', lambda: roles() == [first] * 4 and serials() == [current + 2] * 4)
    wait('the first member writes again', lambda: writable(0) is True)
    assert writable(LONE) is False, 'the fourth node still writes after the restore'
    until('the first member changes a right again', lambda: issue(0, 'restored')[0] == 200, 60)
    # What the owner changed while alone must not be undone by the way back: every member that
    # holds rights admits its token.
    until('the followers hold the rights of the first member', shared, 60)
    answers = []
    for _ in range(15):  # a member answers once its loaded rights match the file; never hammer the entrance
        answers = [admitted(member, client)[0] for member in HOLDERS]
        if answers == [200] * 3:
            break
        time.sleep(2)
    assert answers == [200] * 3, f'the right made alone is answered {answers}'
    assert command('', '--restore', '--yes').returncode == 1 and not saved.exists(), 'a second restore was not refused'
    print(f'the previous order returned: the first member leads and writes, the right made alone is answered {answers}', flush=True)


if __name__ == '__main__':
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument('binary', type=Path)
    parser.add_argument('mesh', type=Path)
    args = parser.parse_args()
    args.binary, args.mesh = args.binary.resolve(strict=True), args.mesh.resolve(strict=True)
    with TemporaryDirectory(prefix='gptadmin-manual-leader-') as tmp, ExitStack() as resources:
        print('stand directory', tmp, flush=True)
        main(Path(tmp), resources, args.binary, args.mesh, member_recovery=True, update=exercise,
             third_member=True, fourth_member=True, direct=True, roster_seconds=3600)
    print('One command made the fourth node the leader; three returned to one leader; the previous order returned with the right made alone', flush=True)
