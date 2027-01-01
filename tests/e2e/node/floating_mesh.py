"""Call a floating MCP server while the Hubs that call it lead, die and return.

Three voting Hubs with their real mesh daemons and one HTTP MCP server that
counts what it executed. No numbered call may run twice, whatever happens to the
Hubs, and a new call must work as soon as some Hub leads again.
Run inside a fresh network namespace:
sudo unshare -n python3 floating_mesh.py NODE MESH_BIN_DIR
"""
import argparse
from collections import Counter
from contextlib import ExitStack
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
import json
import os
from pathlib import Path
import secrets
import signal
import subprocess as sp
from tempfile import TemporaryDirectory
import threading
import time
from urllib.error import HTTPError
from urllib.request import Request, urlopen
import uuid

from ordered_ingress import start_ingress
from ordered_mesh import main, stop, wait
from ordered_slow_commit import daemon

ENTRY = 'http://192.0.2.3:4447'
SERVER = 'http://192.0.2.1:4600/mcp'


def uuid7():
    raw = bytearray(int(time.time() * 1000).to_bytes(6, 'big') + secrets.token_bytes(10))
    raw[6], raw[8] = raw[6] & 0x0f | 0x70, raw[8] & 0x3f | 0x80
    return str(uuid.UUID(bytes=bytes(raw)))


class Counting(BaseHTTPRequestHandler):
    """add runs at once, hold runs and answers only after release."""
    executed, release = [], threading.Event()

    def do_POST(self):
        request = json.loads(self.rfile.read(int(self.headers['Content-Length'])))
        if 'id' not in request:
            self.send_response(202)
            self.end_headers()
            return
        method, params = request['method'], request.get('params', {})
        if method == 'initialize':
            result = dict(protocolVersion=params['protocolVersion'], capabilities=dict(tools={}), serverInfo=dict(name='counter', version='1'))
        elif method == 'tools/list':
            schema = dict(type='object', properties=dict(mark=dict(type='string')))
            result = dict(tools=[dict(name=name, description=name, inputSchema=schema) for name in ('add', 'hold')])
        elif method != 'tools/call':
            result = {}
        else:
            mark = params['arguments']['mark']
            self.executed.append(mark)
            if params['name'] == 'hold':
                self.release.wait(120)
            result = dict(content=[dict(type='text', text='done ' + mark)])
        body = json.dumps(dict(jsonrpc='2.0', id=request['id'], result=result)).encode()
        try:
            self.send_response(200)
            self.send_header('Content-Type', 'application/json')
            self.send_header('Content-Length', str(len(body)))
            self.end_headers()
            self.wfile.write(body)
        except OSError:
            pass  # the Hub that asked is gone

    def log_message(self, *_):
        pass


def report_resume_failure(root, nodes):
    names = {node['node_id']: node['name'] for node in nodes}
    for member in (nodes[0], nodes[2]):
        name = member['name']
        directory = root / name
        try:
            view = daemon(directory, 'GET', '/v1/status')
            table = {
                names[node_id]: {key: peer.get(key) for key in ('status', 'misses', 'withdrawn')}
                for node_id, peer in view['alive_table'].items() if node_id in names
            }
            coordinator = view['roles']['coordinator']['owner_node_id']
            print(f"{name} mesh: coordinator={names.get(coordinator)} epoch={view['epoch']} peers={table}", flush=True)
        except (OSError, ValueError, KeyError, AssertionError) as error:
            print(f'{name} mesh: status unavailable ({type(error).__name__})', flush=True)
        try:
            with (directory / 'dev.log').open('rb') as log:
                log.seek(max(0, log.seek(0, os.SEEK_END) - 65536))
                lines = log.read().decode(errors='replace').splitlines()
            for line in [line for line in lines if 'local state blocked for' in line][-4:]:
                print(f'{name} Hub: {line}', flush=True)
        except OSError as error:
            print(f'{name} Hub: log unavailable ({type(error).__name__})', flush=True)


def exercise(root, stack, namespaces, nodes, processes, configs, token, in_node, owner, reader_ready):
    control = configs[0]['CTL_TOKEN']
    server = ThreadingHTTPServer(('192.0.2.1', 4600), Counting)
    server.daemon_threads = True
    threading.Thread(target=server.serve_forever, daemon=True).start()
    start_ingress(root, namespaces[1][0], nodes, stack, stop, fleet=True)

    def launch(i, command):
        log = stack.enter_context((root / nodes[i]['name'] / 'dev.log').open('ab'))
        process = sp.Popen([*namespaces[i][0], *map(str, command)], cwd=root / nodes[i]['name'], env=configs[i], stdout=log, stderr=log)
        stack.callback(stop, process)
        return process

    def start(i):
        directory = root / nodes[i]['name']
        (directory / 'core.sock').unlink(missing_ok=True)
        mesh = launch(i, [args.mesh / 'meshd', '--config', directory / 'meshd.toml'])
        wait('the mesh daemon', (directory / 'core.sock').exists)
        processes[i] = mesh, launch(i, [args.binary])

    def kill(*members):
        for i in members:
            for process in processes[i]:
                process.send_signal(signal.SIGKILL)
        for i in members:
            for process in processes[i]:
                process.wait()

    def leads(i, members=(0, 1, 2)):
        return lambda: all(owner(j) == nodes[i]['node_id'] for j in members)

    def call(tool, mark, key='', target='mcp:net:counter', arguments=None, bearer=token, timeout=40):
        body = dict(target=target, tool=tool, arguments=arguments or dict(mark=mark), timeout=20)
        if key:
            body['idempotency_key'] = key
        request = Request(ENTRY + '/mcp-relay/call', json.dumps(body).encode(), {'Content-Type': 'application/json', 'Authorization': 'Bearer ' + bearer})
        try:
            with urlopen(request, timeout=timeout) as reply:
                return reply.status, json.load(reply)
        except HTTPError as error:
            raw = error.read()
            try:
                return error.code, json.loads(raw)
            except ValueError:
                return error.code, {}
        except OSError as error:
            return 0, dict(error=type(error).__name__)

    def said(answer):
        status, body = answer
        failure = body.get('error')
        code = failure.get('code') if isinstance(failure, dict) else failure
        return f"{status} {body.get('status')} {code or ''} {str(failure)[:150] if failure else ''}".strip()

    def ran(mark):
        return Counting.executed.count(mark)

    def until_runs(label, prefix, seconds=30, key=lambda: ''):
        """New calls until one runs; how long that took."""
        begin, answers = time.monotonic(), []
        while time.monotonic() - begin < seconds:
            mark = f'{prefix}-{len(answers)}'
            answer = call('add', mark, key())
            answers.append(said(answer))
            if ran(mark):
                print(f'{label}: a new call ran after {time.monotonic() - begin:.1f} s, before that {dict(Counter(answers[:-1]))}', flush=True)
                return True
            time.sleep(.5)
        print(f'{label}: NO new call ran in {seconds} s: {dict(Counter(answers))}', flush=True)
        failures.append(label)
        return False

    failures = []
    wait('the entry works', lambda: call('expose_service', '', target='hub', arguments=dict(action='list'))[0] == 200)

    def record():
        answer = call('floating_mcp', '', target='control:hub', arguments=dict(action='set', name='counter', url=SERVER, headers=dict(Authorization='Bearer secret-of-the-server')), bearer=control)
        if answer[0] != 200 or answer[1].get('status') == 'failed':
            print('set:', said(answer), flush=True)
            return False
        return True
    wait('the server belongs to the network', record)
    assert until_runs('three Hubs', 'first')
    started = []
    for n in range(20):
        begin = time.monotonic()
        answer = call('add', f'pace-{n}', f'pace-{n}')
        started.append(time.monotonic() - begin)
        assert ran(f'pace-{n}') == 1, said(answer)
    print(f'20 numbered calls, median {sorted(started)[10] * 1000:.0f} ms', flush=True)
    repeated = call('add', 'pace-0', 'pace-0')
    print('a repeat with all Hubs up:', said(repeated), flush=True)
    assert ran('pace-0') == 1

    # 1. The answer is lost with the leading Hub, the client repeats the key.
    asked = threading.Thread(target=call, args=('hold', 'lost', 'lost'), daemon=True)
    asked.start()
    wait('the held call runs', lambda: ran('lost') == 1)
    kill(0)
    wait('the successor leads', leads(2, (1, 2)))
    until_runs('after the leader died', 'successor')
    until_runs('after the leader died, numbered', 'successor-key', key=uuid7)
    for _ in range(3):
        print('the lost call repeated:', said(call('hold', 'lost', 'lost', timeout=60)), flush=True)
    assert ran('lost') == 1, 'a lost call ran twice'
    Counting.release.set()
    start(0)
    wait('the first Hub leads again', leads(0))
    print('the lost call repeated after the return:', said(call('hold', 'lost', 'lost')), flush=True)
    assert ran('lost') == 1, 'a lost call ran twice after the return'
    until_runs('after the return', 'returned', key=uuid7)

    def direct(member, mark, key):
        body = dict(target='mcp:net:counter', tool='add', arguments=dict(mark=mark), idempotency_key=key, timeout=10)
        request = Request(f'http://127.0.0.1:{4300 + member}/mcp-relay/call', json.dumps(body).encode(), {'Content-Type': 'application/json', 'Authorization': 'Bearer ' + token})
        with in_node(member):
            try:
                return urlopen(request, timeout=20).status
            except (HTTPError, OSError) as error:
                return getattr(error, 'code', type(error).__name__)
    # 2. A frozen former leader wakes up and both try the same key.
    resumed_at = None
    try:
        for process in processes[0]:
            process.send_signal(signal.SIGSTOP)
        _, hub = processes[0]
        wait('the former Hub is stopped', lambda: os.waitid(os.P_PID, hub.pid, os.WSTOPPED | os.WNOHANG))
        stopped_at = time.monotonic()
        wait('the successor leads', leads(2, (1, 2)))

        waiting = [sp.Popen([*namespaces[0][0], 'curl', '-s', '-m', '20', '-o', '/dev/null', '-H', 'Authorization: Bearer ' + token, '-H', 'Content-Type: application/json',
                             '-d', json.dumps(dict(target='mcp:net:counter', tool='add', arguments=dict(mark=f'both-{n}'), idempotency_key=f'both-{n}')),
                             'http://127.0.0.1:4300/mcp-relay/call']) for n in range(5)]
        # The successor can take over before the Hub's own 10 s pause detector
        # trips. Hold SIGSTOP across that threshold and its 500 ms polling
        # interval, as well as giving the queued clients a second to connect.
        time.sleep(max(1, stopped_at + 12 - time.monotonic()))
        resumed_at = time.monotonic()
        for process in reversed(processes[0]):
            process.send_signal(signal.SIGCONT)
        print(f'former leader: STOP to CONT took {resumed_at - stopped_at:.3f} s', flush=True)
        for n in range(5):
            direct(2, f'both-{n}', f'both-{n}')
        for process in waiting:
            process.wait()
        print('one key at the woken former leader and at its successor, runs:', [ran(f'both-{n}') for n in range(5)], flush=True)
        assert max(ran(f'both-{n}') for n in range(5)) <= 1
        # Five minutes pass here: a node that stood still leads no sooner. It says so
        # up to half a second after it wakes, and the calls above may end before that.
        wait('the woken Hub keeps the role away', lambda: daemon(root / 'a', 'GET', '/v1/status')['alive_table'][nodes[0]['node_id']]['withdrawn'])
        daemon(root / 'a', 'POST', '/v1/withdraw', dict(for_ms=0))
        wait('the first Hub leads again', leads(0))
    except Exception:
        if resumed_at is None:
            for process in reversed(processes[0]):
                if process.poll() is None:
                    process.send_signal(signal.SIGCONT)
        report_resume_failure(root, nodes)
        raise

    # 3. An update restarts the Hubs one after another.
    for i in (1, 2, 0):
        stop(processes[i][1])
        processes[i] = processes[i][0], launch(i, [args.binary])
        until_runs(f'{nodes[i]["name"]} updated', f'update-{i}', key=uuid7)
    print('a key from before the update:', said(call('add', 'pace-3', 'pace-3')), flush=True)
    assert ran('pace-3') == 1

    # 4. The power fails everywhere.
    Counting.release.clear()
    number = uuid7()
    threading.Thread(target=call, args=('hold', 'dark', number), daemon=True).start()
    wait('the held call runs', lambda: ran('dark') == 1)
    kill(0, 1, 2)
    Counting.release.set()
    for i in range(3):
        start(i)
    wait('somebody leads after the outage', lambda: owner(1) and call('expose_service', '', target='hub', arguments=dict(action='list'))[0] == 200)
    until_runs('after the outage, no number', 'dawn')
    # A client's clock may be off, so a number counts as new only half a minute later.
    until_runs('after the outage, a client number', 'dawn-key', key=uuid7, seconds=60)
    print('the call from before the outage repeated:', said(call('hold', 'dark', number)), flush=True)
    print('a plain key from before the outage repeated:', said(call('add', 'pace-5', 'pace-5')), flush=True)
    assert ran('dark') == 1 and ran('pace-5') == 1, 'a call from before the outage ran twice'

    twice = [mark for mark, times in Counter(Counting.executed).items() if times > 1]
    print(f'{len(Counting.executed)} calls ran, twice: {twice}', flush=True)
    assert not twice and not failures, (twice, failures)


if __name__ == '__main__':
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('binary', type=Path)
    parser.add_argument('mesh', type=Path)
    args = parser.parse_args()
    args.binary, args.mesh = args.binary.resolve(strict=True), args.mesh.resolve(strict=True)
    with TemporaryDirectory(prefix='gptadmin-floating-') as tmp, ExitStack() as resources:
        main(Path(tmp), resources, args.binary, args.mesh, member_recovery=True, update=exercise, third_member=True, fleet=True)
