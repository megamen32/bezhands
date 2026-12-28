"""Cut one member off the network for a while and let it come back.

Its programs keep running, so the former coordinator never sees itself lose the
role. While it is alone it must change nothing and extend no signed decision;
the two others must go on. After the return it must take over what they decided
before anybody can use a revoked token through it.
Run inside a fresh network namespace: sudo unshare -n python3 ordered_cut_off.py NODE MESH_BIN_DIR [--cut b]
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

import ordered_slow_commit
from ordered_ingress import start_ingress
from ordered_mesh import main, stop, wait

HELLO = dict(jsonrpc='2.0', id=1, method='initialize', params=dict(
    protocolVersion='2025-03-26', capabilities={}, clientInfo=dict(name='cut-off', version='1')))


def exercise(root, stack, namespaces, nodes, processes, configs, token, in_node, owner, reader_ready):
    start_ingress(root, namespaces[1][0], nodes, stack, stop, fleet=True)
    ordered_slow_commit.follow_any_coordinator(root, stack, namespaces, nodes, processes, configs)
    control = configs[0]['CTL_TOKEN']
    cut = 'abc'.index(args.cut)
    others = [member for member in range(3) if member != cut]

    def ask(member, path, body=None, bearer='', method=None):
        request = Request(f'http://127.0.0.1:{4300 + member}{path}', None if body is None else json.dumps(body).encode(),
                          {'Content-Type': 'application/json', 'Authorization': 'Bearer ' + bearer}, method=method)
        with in_node(member):
            try:
                with urlopen(request, timeout=12) as reply:
                    return reply.status, json.loads(reply.read() or b'null')
            except HTTPError as error:
                return error.code, None

    def issue(member, name):
        status, answer = ask(member, '/admin/api/mcp/issue-token', dict(client_id=name, role='client', ttl_days=1), control)
        return answer if status == 200 else None

    def admitted(member, client):
        return ask(member, '/mcp', HELLO, client['access_token'])[0]

    def roles():
        return [owner(member) for member in range(3)]

    def generations():
        return {json.loads((root / node['name'] / 'auth-continuity/state.json').read_text())['generation'] for node in nodes}

    def link(action):
        for chain, side in (('INPUT', '-i'), ('OUTPUT', '-o')):
            sp.run(namespaces[cut][0] + ['iptables', action, chain, '!', side, 'lo', '-j', 'DROP'], check=True)
    first = nodes[0]['node_id']
    wait('the first member coordinates', lambda: roles() == [first] * 3)
    clients = {}
    for name in ('kept', 'revoked'):
        wait('a token is issued', lambda: clients.update({name: issue(0, name)}) or clients[name])
    wait('every member knows both', lambda: all(admitted(member, client) == 200 for member in range(3) for client in clients.values()))

    link('-I')
    begin, revoked, alone = time.monotonic(), None, []
    while time.monotonic() - begin < args.seconds:
        alone.append(issue(cut, 'alone'))
        if revoked is None and any(ask(member, '/admin/api/clients/' + clients['revoked']['token_id'], None, control, 'DELETE')[0] == 200
                                   for member in others):
            revoked = round(time.monotonic() - begin)
        time.sleep(1)
    signs = ask(cut, '/healthz')[1]['connection_rights']['signer']
    print(f'the others revoked a token after {revoked} s; the member alone issued {sum(map(bool, alone))} of {len(alone)}, '
          f'signs decisions: {signs}, admits the live token: {admitted(cut, clients["kept"])}', flush=True)
    assert revoked is not None, 'the majority could not write'
    assert not any(alone), 'a member without a majority issued a token'
    assert signs is False, 'a member without a majority extends signed decisions'
    assert admitted(cut, clients['kept']) == 200, 'a live connection must work on the member alone'

    link('-D')
    begin = time.monotonic()
    wait('the revocation arrives', lambda: admitted(cut, clients['revoked']) == 401)
    learned = round(time.monotonic() - begin, 1)
    wait('the first member coordinates again', lambda: roles() == [first] * 3 and issue(0, 'after'))
    print(f'the revocation arrived {learned} s after the return, writes work after {round(time.monotonic() - begin, 1)} s', flush=True)
    wait('all agree', lambda: len(generations()) == 1)
    assert [admitted(member, clients['kept']) for member in range(3)] == [200] * 3
    assert [admitted(member, clients['revoked']) for member in range(3)] == [401] * 3


if __name__ == '__main__':
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument('binary', type=Path)
    parser.add_argument('mesh', type=Path)
    parser.add_argument('--cut', choices='abc', default='a', help='a coordinates first')
    parser.add_argument('--seconds', type=float, default=25)
    args = ordered_slow_commit.args = parser.parse_args()
    args.binary, args.mesh = args.binary.resolve(strict=True), args.mesh.resolve(strict=True)
    with TemporaryDirectory(prefix='gptadmin-cut-off-') as tmp, ExitStack() as resources:
        main(Path(tmp), resources, args.binary, args.mesh, member_recovery=True, update=exercise, third_member=True, fleet=True)
