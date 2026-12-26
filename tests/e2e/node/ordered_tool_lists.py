"""Check that every Node offers the same tool list for one connection.

The list is chosen on the writer while all members run OLD_NODE. After the
update to NODE the reader must offer it too, also while the writer is down, and
must return to the full list once the owner switches it off.
Run inside a fresh network namespace:
sudo unshare -n python3 ordered_tool_lists.py NODE MESH_BIN_DIR --old-node NODE
"""
import argparse
from contextlib import ExitStack
import json
from pathlib import Path
import subprocess as sp
from tempfile import TemporaryDirectory
import time
from urllib.error import HTTPError
from urllib.request import Request, urlopen

from ordered_mesh import main, stop, wait

SHORT = ['discover', 'schema', 'exec', 'job']


def exercise(root, stack, namespaces, nodes, processes, configs, token, in_node, owner, reader_ready):
    def post(i, path, body):
        request = Request(f'http://127.0.0.1:{4300 + i}{path}', json.dumps(body).encode(),
                          {'Authorization': 'Bearer ' + token, 'Content-Type': 'application/json'})
        with in_node(i), urlopen(request, timeout=8) as response:
            return json.load(response)

    def hub(tool, **arguments):
        reply = post(0, '/mcp-relay/call', dict(target='control:hub', tool=tool, arguments=arguments))
        assert reply['status'] == 'completed', reply
        return reply['response']

    def offered(i):
        reply = post(i, '/mcp', dict(jsonrpc='2.0', id=1, method='tools/list', params={}))
        return [tool['name'] for tool in reply['result']['tools']]

    def choose(lists):
        deadline = time.monotonic() + 30
        while True:
            try:
                reply = hub('settings_set', settings=dict(connection_tool_lists=lists),
                            expected_revision=hub('settings_get')['revision'])
            except HTTPError as error:
                assert error.code == 503 and time.monotonic() < deadline, (error.code, error.read()[:500])
                time.sleep(.5)  # restarted members still confirm a majority
                continue
            assert reply.get('ok'), reply
            return

    def restart(i, binary):
        stop(processes[i][1])
        log = stack.enter_context((root / nodes[i]['name'] / 'tool-lists.log').open('ab'))
        node = sp.Popen(namespaces[i][0] + [str(binary)], cwd=root / nodes[i]['name'], env=configs[i], stdout=log, stderr=log)
        stack.callback(stop, node)
        processes[i] = (processes[i][0], node)

    def named(value):
        rows = value if isinstance(value, list) else value.values() if isinstance(value, dict) else ()
        if isinstance(value, dict) and value.get('client_id') == 'ordered-fixture' and value.get('token_kind') != 'oauth':
            return value['id']
        return next(filter(None, map(named, rows)), None)
    connection = named(hub('access_clients', action='list'))
    assert connection, 'the fixture token is not listed'
    full = offered(1)
    assert set(SHORT) < set(full), full
    choose({connection: SHORT})
    time.sleep(args.bound)
    print(f'before the update: a offers {len(offered(0))}, b offers {len(offered(1))}', flush=True)
    assert offered(0) == SHORT

    for i in (1, 2, 0):
        restart(i, args.binary)
    wait('writer answers after the update', lambda: offered(0) == SHORT)
    started = time.monotonic()
    wait('reader offers the list chosen before the update', lambda: offered(1) == SHORT)
    print(f'after the update: b offers {len(SHORT)} within {time.monotonic() - started:.1f}s', flush=True)

    def timed(label, lists, expected):
        choose(lists)
        started = time.monotonic()
        while offered(1) != expected:
            assert time.monotonic() - started < args.bound, (label, offered(1))
            time.sleep(.05)
        print(f'{label}: b agrees in {time.monotonic() - started:.2f}s', flush=True)
    timed('switched off', {}, full)
    timed('switched on', {connection: SHORT}, SHORT)

    stop(processes[0][1])
    assert offered(1) == SHORT
    restart(1, args.binary)
    wait('restarted reader without a writer', lambda: offered(1) == SHORT)
    print('b keeps the list while a is down', flush=True)


if __name__ == '__main__':
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('binary', type=Path)
    parser.add_argument('mesh', type=Path)
    parser.add_argument('--old-node', type=Path, required=True, help='previous release that all members start with')
    parser.add_argument('--bound', type=float, default=5)
    args = parser.parse_args()
    args.binary, args.mesh, args.old_node = (path.resolve(strict=True) for path in (args.binary, args.mesh, args.old_node))
    with TemporaryDirectory(prefix='gptadmin-tool-lists-') as tmp, ExitStack() as resources:
        main(Path(tmp), resources, args.old_node, args.mesh, member_recovery=True, update=exercise, third_member=True)
