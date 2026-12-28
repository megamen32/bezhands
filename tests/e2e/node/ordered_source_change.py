"""The coordinator role moves while a plain member keeps working, or sleeps.

A member trusts one control source, the coordinator it was enrolled with. The
successor must keep that name, or the member refuses it as a foreign server and
its queue closes. No installation pin is set here: the network keeps the name.
With --lost-entry the shared address stops answering first. The member then has
to find the coordinator at the address each candidate states for itself.
Run inside a fresh network namespace:
sudo unshare -n python3 ordered_source_change.py NODE MESH_BIN_DIR [--asleep | --lost-entry]
"""
import argparse
from contextlib import ExitStack
import json
from pathlib import Path
import re
import subprocess as sp
from tempfile import TemporaryDirectory
import time

from ordered_ingress import start_ingress
from ordered_mesh import main, stop, wait

ENTRY = 'https://localhost:4444'
TARGET = 'shell:m'
# The addresses of a, b and c themselves, past the shared entry.
OWN = 'https://localhost:4450', 'https://localhost:4445', 'https://localhost:4446'


def explain(root):
    """What every node holds and what it last complained about."""
    for name in 'abcm':
        state = root / name / 'auth-continuity' / 'state.json'
        print(f'--- {name}', json.dumps(json.loads(state.read_text())) if state.exists() else 'no rights')
        lines = (root / name / 'dev.log').read_text().splitlines()
        print(*[line[:300] for line in lines if 'ingress request' not in line and 'auth_audit' not in line and '<' not in line][-15:], sep='\n')


def exercise(root, *rest):
    try:
        scenario(root, *rest)
    except AssertionError:
        explain(root)
        raise


def scenario(root, stack, namespaces, nodes, processes, configs, token, in_node, owner, reader_ready):
    from gptadmin_node_manage import RuntimeFailure, http_json, perform_join
    home = root / 'm'
    home.mkdir(mode=0o700)
    control = configs[0]['CTL_TOKEN']
    source = json.loads((root / 'a' / 'shellmcp_identity.json').read_text())['server_id']

    def start(name, command, env, namespace=()):
        log = stack.enter_context((root / name / 'dev.log').open('ab'))
        process = sp.Popen([*namespace, *map(str, command)], cwd=root / name, env=env, stdout=log, stderr=log)
        stack.callback(stop, process)
        return process

    def start_hub(i):
        processes[i] = processes[i][0], start(nodes[i]['name'], [args.voter_binary], configs[i], namespaces[i][0])

    def coordinates(i, members):
        return lambda: all(owner(j) == nodes[i]['node_id'] for j in members)

    # The entry follows the coordinator, as the public address does.
    start_ingress(root, namespaces[1][0], nodes, stack, stop, fleet=True)
    config = root / 'nginx.conf'
    fixed = 'location / { proxy_pass http://192.0.2.2:4300; }'
    text = config.read_text()
    assert text.count(fixed) == 1
    shared = 'location / { proxy_pass http://192.0.2.3:4447; }'
    text = text.replace(fixed, shared).replace('events {', 'worker_shutdown_timeout 1s;\nevents {', 1)
    first = (f'  server {{ listen 127.0.0.1:4450 ssl; ssl_certificate {root}/nginx.crt;'
             f' ssl_certificate_key {root}/nginx.key;\n    {fixed} }}\n')
    end = text.rindex('}')
    text = text[:end] + first + text[end:]
    config.write_text(text)
    sp.run(['nginx', '-c', str(config), '-s', 'reload'], check=True)
    # Like the live location, this one also carries the members' WebSockets.
    inner = root / 'writer.conf'
    wait('ordered entry', lambda: (root / 'writer.pid').read_text().strip())  # nginx makes the file before it writes the number
    inner.write_text(inner.read_text().replace('proxy_next_upstream off;', '''proxy_next_upstream off;
      proxy_http_version 1.1;
      proxy_set_header Host $http_host;
      proxy_set_header Upgrade $http_upgrade;
      proxy_set_header Connection $http_connection;'''))
    sp.run([*namespaces[1][0], 'nginx', '-c', str(inner), '-s', 'reload'], check=True)
    for i, env in enumerate(configs):
        env.update(GPTADMIN_NODE_PUBLIC_URL=OWN[i] if args.lost_entry else ENTRY)
        stop(processes[i][1])
        start_hub(i)

    asked = [ENTRY]

    def ask(path, body=None, bearer=control):
        return http_json('GET' if body is None else 'POST', asked[0] + path, token=bearer, body=body, timeout=8)

    grants = []

    def grant():
        status, answer = ask('/admin/api/nodes/grant', dict(name=TARGET, ttl_minutes=5))
        grants.append(answer.get('grant') if status == 200 else None)
        return grants[-1]
    wait('the entry works', lambda: ask('/admin/api/nodes')[0] == 200)
    wait('the entry grants enrollment', grant)
    joins = []

    def join():
        # The voters have just restarted: the entry may refuse one request, without
        # a body, while they agree on the coordinator. Such a request reached no node.
        try:
            joins.append(perform_join(ENTRY, grants[-1], home / 'node-identity.json', 'm', ['https://localhost:4999'], None, None))
        except RuntimeFailure as error:
            if not str(error).endswith('HTTP 503 None'):
                raise
            print('the entry refused the join for a moment', flush=True)
        return joins
    wait('the member joins', join)
    joined = joins[-1]
    assert joined['writer_id'] == source, joined['writer_id']
    env = {key: value for key, value in configs[1].items() if not key.startswith(('GPTADMIN_LEGACY', 'GPTADMIN_NODE_PEERS', 'GPTADMIN_MESH', 'GPTADMIN_ORDERED'))}
    env.update(HOME=str(home), GPTADMIN_ROOT=str(home), GPTADMIN_CONFIG_DIR=str(home), GPTADMIN_HUB_HOST='127.0.0.1',
               GPTADMIN_HUB_PORT='4310', GPTADMIN_AUTH_MODE='reader', GPTADMIN_AUTH_SOURCE_ID=source, SHELL_NAME='m',
               GPTADMIN_NODE_PUBLIC_URL='https://localhost:4999', SHELL_DEFAULT_USER='root',
               SHELL_DEFAULT_HOME=str(home), SHELL_DEFAULT_CWD=str(home))
    env.pop('GPTADMIN_NODE_WRITER_CONNECT_TO', None)
    env['GPTADMIN_MESH_MODE'] = 'standalone'
    member = start('m', [args.binary], env)

    def command():
        """'ran', or why the network refused one command for the member."""
        try:
            status, answer = ask('/mcp-relay/call', dict(target=TARGET, tool='shell_exec', arguments=dict(
                argv=['/bin/echo', 'member-ran'], timeout=5, run_as_user='root')), token)
        except OSError as error:
            return type(error).__name__
        text = json.dumps(answer)
        return 'ran' if 'member-ran\\n' in text else f'{status} ' + str(answer.get('detail') or answer.get('error') or answer.get('status'))[:90]

    def state():
        status, answer = ask('/admin/api/nodes')
        row = next((r for r in (answer or {}).get('nodes', []) if r['name'] == TARGET), {})
        return {key: row.get(key) for key in ('state', 'routing_ready')} if status == 200 and answer else status

    def rights():
        saved = json.loads((home / 'auth-continuity' / 'state.json').read_text())
        return saved['writer_id'], saved['generation']

    def refusals():
        return len(re.findall('control source differs|control snapshot writer mismatch', (home / 'dev.log').read_text()))

    def observe(label, seconds, strict=True):
        begin, rows = time.monotonic(), []
        while time.monotonic() - begin < seconds:
            rows.append((round(time.monotonic() - begin, 1), command()))
            time.sleep(1)
        ran = [at for at, row in rows if row == 'ran']
        print(f'{label}: {len(ran)} of {len(rows)} commands ran, last at {max(ran, default=None)} s, '
              f'refused {sorted({row for _, row in rows if row != "ran"})}, member {state()}, rights {rights()}, '
              f'member refused its server {refusals()} times', flush=True)
        if strict:
            assert rows[-1][1] == 'ran', f'{label}: the member lost its commands: {rows[-1]}'
            assert refusals() == 0, f'{label}: the member refused its lawful server'

    def new_rights(name):
        """A change made by the present coordinator must reach the member."""
        def issue():
            return ask('/admin/api/mcp/issue-token', dict(client_id=name, role='client', ttl_days=1))[0] == 200
        wait(f'rights issued for {name}', issue)
        end = time.monotonic() + 25
        while time.monotonic() < end:
            if name in json.dumps([json.loads(p.read_text()) for p in home.glob('auth-continuity/slot-*/mcp_tokens_state.json')]):
                return True
            time.sleep(.5)
        return False

    def approve():
        status, answer = ask('/mcp-relay/call', dict(target='hub', tool='approve_pending_server', arguments=dict(server_id=TARGET)), token)
        done = status == 200 and answer.get('status') == 'completed'
        return done or command() == 'ran'
    wait('the owner approves the member', approve)
    wait('member serves commands', lambda: command() == 'ran')
    observe('before', 4)
    assert new_rights('before')
    if args.lost_entry:
        saved = json.loads((home / 'node-identity.json').read_text())
        print('the member knows', saved['writer_url'], 'and', saved.get('writer_candidates'), flush=True)
        assert saved['writer_url'] == ENTRY
        config.write_text(text.replace(shared, 'location / { return 502; }'))
        sp.run(['nginx', '-c', str(config), '-s', 'reload'], check=True)
        asked[0] = OWN[0]
        observe('entry lost', args.observe, not args.report)
        kept = new_rights('entry-lost')
        print(f'rights issued without the entry reached the member: {kept}', flush=True)
        assert kept or args.report
    if args.asleep:
        stop(member)
    for process in processes[0]:
        stop(process)
    wait('the successor coordinates', coordinates(2, (1, 2)))
    if args.lost_entry:
        asked[0] = OWN[2]
    wait('the entry follows it', lambda: ask('/healthz')[0] == 200)
    if args.asleep:
        time.sleep(3)
        member = start('m', [args.binary], env)
        wait('member returned', lambda: member.poll() is None)
        time.sleep(5)
    observe('successor', args.observe, not args.report)
    kept = new_rights('successor')
    print(f'rights issued by the successor reached the member: {kept}', flush=True)
    assert kept or args.report
    if args.lost_entry:
        return
    (root / 'a' / 'core.sock').unlink(missing_ok=True)
    mesh = start('a', [args.mesh / 'meshd', '--config', root / 'a' / 'meshd.toml'], configs[0], namespaces[0][0])
    wait('restarted observer', (root / 'a' / 'core.sock').exists)
    processes[0] = mesh, None
    start_hub(0)
    wait('the first coordinator returns', coordinates(0, (0, 1, 2)))
    try:
        wait('the entry follows it back', lambda: command() == 'ran' or args.report)
    except AssertionError as error:
        raise AssertionError(command()) from error
    observe('returned', 12, not args.report)
    kept = new_rights('returned')
    print(f'rights issued after the return reached the member: {kept}', flush=True)
    assert kept or args.report


if __name__ == '__main__':
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('binary', type=Path)
    parser.add_argument('mesh', type=Path)
    parser.add_argument('--voter-binary', type=Path, help='the three voters run this release, the member runs NODE')
    parser.add_argument('--asleep', action='store_true', help='the member is off while the role moves')
    parser.add_argument('--lost-entry', action='store_true', help='the shared address stops answering before the role moves')
    parser.add_argument('--observe', type=float, default=40)
    parser.add_argument('--report', action='store_true', help='print what happens instead of failing')
    args = parser.parse_args()
    args.binary, args.mesh = args.binary.resolve(strict=True), args.mesh.resolve(strict=True)
    args.voter_binary = (args.voter_binary or args.binary).resolve(strict=True)
    with TemporaryDirectory(prefix='gptadmin-source-') as tmp, ExitStack() as resources:
        main(Path(tmp), resources, args.voter_binary, args.mesh, member_recovery=True, update=exercise,
             third_member=True, fleet=True)
