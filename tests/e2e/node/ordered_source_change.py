"""The coordinator role moves while a plain member keeps working, or sleeps.

A member trusts one control source, the coordinator it was enrolled with. The
successor must keep that name, or the member refuses it as a foreign server and
its queue closes. No installation pin is set here: the network keeps the name.
With --lost-entry the shared address refuses everybody with a 503 while the
coordinator is well. The member then has to find the coordinator at the address
each candidate states for itself; with --own-addresses so have the voters.
With --own-addresses every voter states its own address while the shared one
works, and one voter is tied to the first coordinator's: the shape of a real
fleet. A member must keep the shared address, and the tied voter must follow the
role. With --stall N the first coordinator's disk stops N times instead of the
program; the role may move once.
With --fall b or c another server stops first and stays off for --observe
seconds. The entry lives on b: without it the client must find another way.
With --other-key c signs sign-ins with a secret of its own, and the coordinator
must name it, and only it, while c still follows.
With --waiting the member is away or refused while commands are sent to it, and
the role stays. What waited too long must not run after the coordinator or the
member restarts, and the panel cancels only what has not started.
Run inside a fresh network namespace:
sudo unshare -n python3 ordered_source_change.py NODE MESH_BIN_DIR [--asleep | [--lost-entry] --own-addresses [--stall N]]
"""
import argparse
from collections import Counter
from contextlib import ExitStack
import json
from pathlib import Path
import re
import signal
import subprocess as sp
from tempfile import TemporaryDirectory
import threading
import time

from ordered_ingress import start_ingress
from ordered_mesh import main, stop, wait
from ordered_slow_commit import CLIENT, daemon, status_of, stop_disk
from topology_fixture import Service, secret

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
        crash = next((i for i, line in enumerate(lines) if line.startswith(('panic:', 'fatal error:'))), None)
        if crash is not None:
            print('CRASHED', *lines[crash:crash + 12], sep='\n')
        print(*[line[:300] for line in lines if 'ingress request' not in line and 'auth_audit' not in line and '<' not in line][-15:], sep='\n')


def exercise(root, *rest):
    try:
        scenario(root, *rest)
    except AssertionError:
        explain(root)
        raise


def scenario(root, stack, namespaces, nodes, processes, configs, token, in_node, owner, reader_ready):
    from gptadmin_node_manage import http_json, perform_join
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
    first = (f'  server {{ listen 127.0.0.1:4450 ssl; listen 192.0.2.1:4450 ssl; ssl_certificate {root}/nginx.crt;'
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
        env.update(GPTADMIN_NODE_PUBLIC_URL=OWN[i] if args.lost_entry or args.own_addresses else ENTRY)
        if i == 1 and args.own_addresses and not args.lost_entry:
            env['GPTADMIN_NODE_SEED'] = OWN[0]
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
    if args.other_key:
        def named():
            return re.findall(r'(\S+): this server signs sign-ins with another key', (root / 'a' / 'dev.log').read_text())
        time.sleep(15)
        assert not named(), named()
        configs[2]['OAUTH_CLIENT_SECRET'] = other = secret()
        stop(processes[2][1])
        start_hub(2)
        wait('the coordinator names the server with another key', named)
        time.sleep(15)
        print('servers with another key:', named(), flush=True)
        assert set(named()) == {'shell:c'} and owner(0) == nodes[0]['node_id']
        assert not any(other in (root / name / 'dev.log').read_text() for name in 'abc'), 'the secret is in a log'
        return
    if args.own_addresses:
        # Both servers that lead have two rows here, as in a grown network: the one
        # a coordinator writes for itself and the one from its enrollment.
        daemon(root / 'a', 'POST', '/v1/withdraw', dict(for_ms=600000))
        wait('the successor coordinates', coordinates(2, (0, 1, 2)))
        wait('the entry follows it', lambda: ask('/admin/api/nodes/disable', dict(node_id=source))[0] == 200)
        status, answer = ask('/admin/api/nodes/grant', dict(name='shell:a', ttl_minutes=5))
        assert status == 200, answer
        perform_join(ENTRY, answer['grant'], root / 'a' / 'node-identity.json', 'a', [OWN[0]], '192.0.2.1', None)
        assert ask('/admin/api/nodes/enable', dict(node_id=source))[0] == 200
        stop(processes[0][1])
        start_hub(0)
        wait('a follows as a member', lambda: 'shell:a' in [row['name'] for row in (ask('/admin/api/nodes')[1] or {}).get('nodes', []) if row['state'] == 'ready' and row['node_id'] != source])
        daemon(root / 'a', 'POST', '/v1/withdraw', dict(for_ms=0))
        wait('the first coordinator returns', coordinates(0, (0, 1, 2)))
    wait('the entry grants enrollment', grant)
    joined = perform_join(ENTRY, grants[-1], home / 'node-identity.json', 'm', ['https://localhost:4999'], None, None)
    assert joined['writer_id'] == source, joined['writer_id']
    env = {key: value for key, value in configs[1].items() if not key.startswith(('GPTADMIN_LEGACY', 'GPTADMIN_NODE_PEERS', 'GPTADMIN_MESH', 'GPTADMIN_ORDERED'))}
    env.update(HOME=str(home), GPTADMIN_ROOT=str(home), GPTADMIN_CONFIG_DIR=str(home), GPTADMIN_HUB_HOST='127.0.0.1',
               GPTADMIN_HUB_PORT='4310', GPTADMIN_AUTH_MODE='reader', GPTADMIN_AUTH_SOURCE_ID=source, SHELL_NAME='m',
               GPTADMIN_NODE_PUBLIC_URL='https://localhost:4999', SHELL_DEFAULT_USER='root',
               SHELL_DEFAULT_HOME=str(home), SHELL_DEFAULT_CWD=str(home))
    env.pop('GPTADMIN_NODE_WRITER_CONNECT_TO', None)
    env['GPTADMIN_MESH_MODE'] = 'standalone'
    member = start('m', [args.binary], env)

    runs, sent = root / 'runs', []
    runs.touch()

    def command(target=TARGET):
        """'ran', or why the network did not run one command for the machine."""
        number = str(len(sent))
        sent.append(target)
        try:
            status, answer = ask('/mcp-relay/call', dict(target=target, tool='shell_exec', arguments=dict(
                argv=['/bin/sh', '-c', f'echo {number} >> {runs}'], timeout=5, run_as_user='root')), token)
        except OSError as error:
            return type(error).__name__
        answer = answer or {}  # the entry's own refusal has no JSON
        outcome = str(answer.get('detail') or answer.get('error') or answer.get('status'))
        end = time.monotonic() + (8 if outcome == 'running' else 0)
        while number not in runs.read_text().split():
            if time.monotonic() >= end:
                return f'{status} {outcome[:90]}'
            time.sleep(.1)
        return 'ran'

    def state():
        status, answer = ask('/admin/api/nodes')
        row = next((r for r in (answer or {}).get('nodes', []) if r['name'] == TARGET), {})
        return {key: row.get(key) for key in ('state', 'routing_ready')} if status == 200 and answer else status

    def rights():
        saved = json.loads((home / 'auth-continuity' / 'state.json').read_text())
        return saved['writer_id'], saved['generation']

    def refusals():
        return len(re.findall('control source differs|control snapshot writer mismatch', (home / 'dev.log').read_text()))

    down = set()
    targets = (TARGET, 'shell:a', 'shell:b', 'shell:c') if args.own_addresses else (TARGET,)

    def waiting():
        """A plain client polls the network through the shared entry."""
        client = Service(stack, root, 'w', args.mesh / 'shellmcp')
        client.env.update(HUB_URL=ENTRY, SHELLMCP_TOKEN=secret(), SHELLMCP_MODE='long_poll', SHELLMCP_QUEUE='1',
                          SHELLMCP_HEARTBEAT='0', SSL_CERT_FILE=str(root / 'nginx.crt'))
        client.start()

        def approve():
            answer = ask('/mcp-relay/call', dict(target='hub', tool='approve_pending_server', arguments=dict(server_id=client.target)))
            return answer[0] == 200 and answer[1].get('status') == 'completed'
        wait('the owner approves the client', approve)
        wait('the client serves commands', lambda: command(client.target) == 'ran')

        def send(name, timeout, before='', target=client.target):
            status, answer = ask('/mcp-relay/call', dict(target=target, tool='shell_exec', arguments=dict(
                argv=['/bin/sh', '-c', f'{before} echo {name} >> {runs}'], timeout=timeout, run_as_user='root')), token)
            return answer

        def ran(name):
            return name in runs.read_text().split()

        def queued(target=client.target, body=None):
            status, answer = ask('/admin/api/waiting?target=' + target, body)
            assert status == 200, answer
            return answer

        def back(label):
            client.start()
            wait('the client serves again', lambda: command(client.target) == 'ran')
            time.sleep(3)
            print(f'{label}: ran {[line for line in runs.read_text().split() if not line.isdigit()]}', flush=True)

        def not_executed(job):
            status, answer = ask('/mcp-relay/job/' + job, bearer=token)
            print('its author reads', status, json.dumps(answer)[:300], flush=True)
            assert 'not executed' in json.dumps(answer), answer

        # The coordinator is updated while one command waits, another comes after
        # that, and the client returns when both have waited too long.
        client.stop()
        first = send('late-1', 5)
        assert first.get('job_id') and queued()['waiting'] == 1, first
        stop(processes[0][1])
        start_hub(0)
        wait('the coordinator leads again', coordinates(0, (0, 1, 2)))
        wait('the entry works again', lambda: ask('/healthz')[0] == 200)
        print(f'after the restart of the coordinator {queued()["waiting"]} commands wait', flush=True)
        late = send('late-2', 5)
        assert late.get('job_id'), late
        time.sleep(62)
        back('client returned')
        assert not ran('late-1') and not ran('late-2')
        not_executed(late['job_id'])

        # A command is running when the program stops taking new ones.
        send('started', 60, f'echo begun >> {runs}; sleep 12;')
        wait('it runs', lambda: ran('begun'))
        client.proc.send_signal(signal.SIGSTOP)
        dropped = [send(f'dropped-{i}', 600) for i in range(3)]
        seen = queued()
        cancelled = queued(body=dict(confirm=True, observed_at=seen['observed_at']))
        client.proc.send_signal(signal.SIGCONT)
        print('waited', seen['waiting'], 'cancelled', cancelled['cancelled'], flush=True)
        assert seen['waiting'] == cancelled['cancelled'] == 3
        wait('the started command ends', lambda: ran('started'))
        wait('the client serves on', lambda: command(client.target) == 'ran')
        assert not any(ran(f'dropped-{i}') for i in range(3))
        not_executed(dropped[0]['job_id'])

        # The member's own credential from another program, as after a reinstall.
        stop(member)
        key = json.loads((home / 'node-identity.json').read_text())['node_key']
        for _ in range(12):
            assert ask('/admin/api/nodes/executor/queue/m?timeout=1&server_id=other', bearer=key)[0] == 403
            time.sleep(1)
        refused = send('refused', 5, target=TARGET)
        print('a command for a refused machine reads', refused, flush=True)
        assert refused['executed'] is False and not refused.get('job_id') and queued(TARGET)['waiting'] == 0
        assert owner(2) == nodes[0]['node_id'], 'the role moved'

    def observe(label, seconds, strict=True):
        # A server whose programs are stopped has nobody to run a command.
        alive = [target for target in targets if target not in down]
        begin, rows = time.monotonic(), {target: [] for target in alive}
        while time.monotonic() - begin < seconds:
            for target in alive:
                rows[target].append((round(time.monotonic() - begin, 1), command(target)))
            time.sleep(1)
        for target, answers in rows.items():
            ran = [at for at, row in answers if row == 'ran']
            print(f'{label}, {target}: {len(ran)} of {len(answers)} commands ran, first at {min(ran, default=None)} s, last at '
                  f'{max(ran, default=None)} s, refused {sorted({row for _, row in answers if row != "ran"})}', flush=True)
        print(f'{label}: member {state()}, rights {rights()}, member refused its server {refusals()} times', flush=True)
        if strict:
            for target, answers in rows.items():
                assert answers[-1][1] == 'ran', f'{label}: {target} lost its commands: {answers[-1]}'
            assert refusals() == 0, f'{label}: the member refused its lawful server'

    def member_address():
        return json.loads((home / 'node-identity.json').read_text())['writer_url']

    def stall():
        """The first coordinator's disk stops again and again; its daemon answers on."""
        holders, done = [nodes[0]['node_id']], threading.Event()

        def follow():
            while not done.wait(.2):
                holder = owner(2)
                if holder != holders[-1]:
                    holders.append(holder)

        def write():
            with in_node(0):
                status_of('http://127.0.0.1:4300/register', CLIENT)
        watcher = threading.Thread(target=follow)
        watcher.start()
        begin = time.monotonic()
        for _ in range(args.stall):
            disk = stop_disk(stack, processes[0][1].pid, 60)
            threading.Thread(target=write, daemon=True).start()
            time.sleep(14)
            stop(disk)
            time.sleep(4)
        done.set()
        watcher.join()
        names = {node['node_id']: node['name'] for node in nodes}
        print(f'{args.stall} stops of the disk in {time.monotonic() - begin:.0f} s, coordinators:', *[names.get(h, h) for h in holders], flush=True)
        assert [names.get(h, h) for h in holders] == ['a', 'c'], 'the role must move once'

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
        if status == 200 and answer.get('status') == 'completed':
            return True
        # Its commands run before the approval too, so they prove nothing here.
        status, answer = ask('/servers')
        return status == 200 and any(row['name'] == 'm' and row['status'] == 'online' for row in answer['servers'])
    wait('the owner approves the member', approve)
    wait('member serves commands', lambda: command() == 'ran')
    observe('before', 4)
    assert new_rights('before')
    if args.waiting:
        waiting()
        return
    if args.lost_entry:
        saved = json.loads((home / 'node-identity.json').read_text())
        print('the member knows', saved['writer_url'], 'and', saved.get('writer_candidates'), flush=True)
        assert saved['writer_url'] == ENTRY
        config.write_text(text.replace(shared, 'location / { return 503; }'))
        sp.run(['nginx', '-c', str(config), '-s', 'reload'], check=True)
        asked[0] = OWN[0]
        observe('entry lost', args.observe, not args.report)
        kept = new_rights('entry-lost')
        print(f'rights issued without the entry reached the member: {kept}', flush=True)
        assert kept or args.report
    if args.fall:
        fallen = 'abc'.index(args.fall)
        for process in processes[fallen]:
            stop(process)
        if args.fall == 'b':
            asked[0] = OWN[0]
        down.add(f'shell:{args.fall}')
        observe(f'{args.fall} is down', args.observe)
        (root / args.fall / 'core.sock').unlink(missing_ok=True)
        mesh = start(args.fall, [args.mesh / 'meshd', '--config', root / args.fall / 'meshd.toml'], configs[fallen], namespaces[fallen][0])
        wait('restarted observer', (root / args.fall / 'core.sock').exists)
        processes[fallen] = mesh, None
        start_hub(fallen)
        down.clear()
        asked[0] = ENTRY
        wait('every machine is back', lambda: all(command(target) == 'ran' for target in targets))
        print(f'{args.fall} is back, the first coordinator kept the role', flush=True)
        assert owner(2) == nodes[0]['node_id']
        return
    if args.asleep:
        stop(member)
    if args.stall:
        stall()
    else:
        for process in processes[0]:
            stop(process)
        down.add('shell:a')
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
    if not args.stall:
        # An update restarts the successor while it leads. It must go on under
        # the network's name, not begin a network of its own.
        stop(processes[2][1])
        start_hub(2)
        wait('the successor leads again', coordinates(2, (1, 2)))
        wait('the entry follows it again', lambda: ask('/healthz')[0] == 200)
        observe('successor restarted', 12, not args.report)
        kept = new_rights('successor-restarted')
        print(f'rights issued by the restarted successor reached the member: {kept}', flush=True)
        assert kept or args.report, 'the member does not know the restarted successor'
    if args.own_addresses:
        print('the member keeps', member_address(), flush=True)
        assert member_address() == ENTRY or args.report, 'the successor gave the member its own address'
    if args.lost_entry:
        return
    if args.stall:
        daemon(root / 'a', 'POST', '/v1/withdraw', dict(for_ms=0))  # the wait after a stop is over
    else:
        (root / 'a' / 'core.sock').unlink(missing_ok=True)
        mesh = start('a', [args.mesh / 'meshd', '--config', root / 'a' / 'meshd.toml'], configs[0], namespaces[0][0])
        wait('restarted observer', (root / 'a' / 'core.sock').exists)
        processes[0] = mesh, None
        start_hub(0)
        down.clear()
    wait('the first coordinator returns', coordinates(0, (0, 1, 2)))
    try:
        wait('the entry follows it back', lambda: command() == 'ran' or args.report)
    except AssertionError as error:
        raise AssertionError(command()) from error
    observe('returned', max(12, args.observe) if args.own_addresses else 12, not args.report)
    kept = new_rights('returned')
    print(f'rights issued after the return reached the member: {kept}', flush=True)
    assert kept or args.report
    executed = Counter(runs.read_text().split())
    print(f'{len(sent)} commands sent, {len(executed)} ran', flush=True)
    assert max(executed.values()) == 1, f'a command ran twice: {executed.most_common(3)}'


if __name__ == '__main__':
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('binary', type=Path)
    parser.add_argument('mesh', type=Path)
    parser.add_argument('--voter-binary', type=Path, help='the three voters run this release, the member runs NODE')
    parser.add_argument('--asleep', action='store_true', help='the member is off while the role moves')
    parser.add_argument('--lost-entry', action='store_true', help='the shared address refuses everybody before the role moves')
    parser.add_argument('--own-addresses', action='store_true', help='voters state their own addresses, b is tied to the first coordinator')
    parser.add_argument('--stall', type=int, default=0, help="stop the first coordinator's disk this many times instead of its programs")
    parser.add_argument('--fall', choices=['b', 'c'], help='another server falls instead of the first coordinator; with --own-addresses')
    parser.add_argument('--waiting', action='store_true', help='commands wait for a member that is away or refused')
    parser.add_argument('--other-key', action='store_true', help='one voter has another OAUTH_CLIENT_SECRET')
    parser.add_argument('--observe', type=float, default=40)
    parser.add_argument('--report', action='store_true', help='print what happens instead of failing')
    args = parser.parse_args()
    args.binary, args.mesh = args.binary.resolve(strict=True), args.mesh.resolve(strict=True)
    args.voter_binary = (args.voter_binary or args.binary).resolve(strict=True)
    if args.own_addresses:
        OWN = tuple(url.replace('localhost', '192.0.2.1') for url in OWN)
    with TemporaryDirectory(prefix='gptadmin-source-') as tmp, ExitStack() as resources:
        main(Path(tmp), resources, args.voter_binary, args.mesh, member_recovery=True, update=exercise,
             third_member=True, fleet=True, member_urls=OWN[1:] if args.own_addresses else ())
