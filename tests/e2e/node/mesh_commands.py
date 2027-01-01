"""Commands between two real Nodes over meshd: direct, relay and HTTPS.

Every command appends its own nonce to a ledger on the executor. The ledger,
not a counter in the product, proves that nothing ran twice while the direct
path and then meshd itself were taken away under load.
"""
import json
import os
import shlex
import socket
import ssl
import struct
import subprocess
import threading
import time
import uuid
from collections import Counter
from urllib.error import HTTPError, URLError
from urllib.request import Request, urlopen

from ordered_ws_recovery import wait_event


ETH_P_ALL = 3
RELAY_URL = 'http://192.0.2.1:3340/'


def start_relay(root, binary, stack, stop):
    config = root / 'relay.toml'
    config.write_text('http_bind_addr = "192.0.2.1:3340"\nenable_relay = true\n'
                      'enable_quic_addr_discovery = false\nenable_metrics = false\n')
    log = stack.enter_context((root / 'relay.log').open('ab'))
    stack.callback(stop, subprocess.Popen([binary, '--dev', '--config-path', config], stdout=log, stderr=log))


class Wire:
    """What a machine between the Nodes sees, by kind of traffic."""

    def __init__(self, interface='lan0'):
        self.bytes, self.readable, self.stopping = Counter(), Counter(), threading.Event()
        # A bridge port hands its frames only to listeners for every protocol.
        self.socket = socket.socket(socket.AF_PACKET, socket.SOCK_RAW, socket.htons(ETH_P_ALL))
        self.socket.bind((interface, ETH_P_ALL))
        self.socket.settimeout(.5)
        self.thread = threading.Thread(target=self.read, daemon=True)
        self.thread.start()

    @staticmethod
    def kind(protocol, ports):
        if protocol == 17 and ports & {4100, 4101}:
            return 'direct'
        if protocol == 6 and 3340 in ports:
            return 'relay'
        return 'http' if protocol == 6 and ports & {4300, 4301} else None

    def read(self):
        while not self.stopping.is_set():
            try:
                frame = self.socket.recv(65536)
            except TimeoutError:
                continue
            packet = frame[14:]
            if frame[12:14] != b'\x08\x00' or packet[9] not in (6, 17):
                continue
            header = (packet[0] & 15) * 4
            ports = set(struct.unpack('!HH', packet[header:header + 4]))
            if name := self.kind(packet[9], ports):
                self.bytes[name] += len(packet) - header
                self.readable[name] += packet.count(b'/ledger') + packet.count(b'done-')

    def judge(self):
        self.stopping.set()
        self.thread.join(5)
        print('MESH COMMANDS wire:', {name: dict(bytes=size, readable=self.readable[name]) for name, size in self.bytes.items()}, flush=True)
        assert self.readable['http'], 'the recorder missed the plain HTTP hop, so it proves nothing'
        for name in ('direct', 'relay'):
            assert self.bytes[name] > 10000 and not self.readable[name], name


class Traffic:
    """Callers that never retry, so each nonce is offered exactly once."""

    def __init__(self, send, ledger, workers=3):
        self.send, self.ledger = send, ledger
        self.results, self.lock, self.stopping = {}, threading.Lock(), threading.Event()
        self.serial = 0
        self.threads = [threading.Thread(target=self.loop, daemon=True) for _ in range(workers)]
        for thread in self.threads:
            thread.start()

    def loop(self):
        while not self.stopping.is_set():
            with self.lock:
                self.serial += 1
                nonce = f'{self.ledger.parent.name}-{self.serial:05d}'
            started = time.monotonic()
            outcome = self.send(nonce, self.ledger)
            with self.lock:
                self.results[nonce] = (outcome, time.monotonic() - started)
                if time.monotonic() - started > 5:
                    print(f'MESH COMMANDS slow: {nonce} {outcome} {time.monotonic() - started:.1f}s', flush=True)
            if outcome != 'ok':
                time.sleep(.1)

    def completed(self):
        with self.lock:
            return sum(outcome == 'ok' for outcome, _ in self.results.values())

    def advance(self, label, count=12):
        base = self.completed()
        wait_event(f'{label}: {count} more commands on {self.ledger.parent.name}',
                   lambda: self.completed() >= base + count, 45)

    def judge(self):
        self.stopping.set()
        for thread in self.threads:
            thread.join(timeout=60)
        assert not any(thread.is_alive() for thread in self.threads), 'traffic did not stop'
        runs = Counter(self.ledger.read_text().splitlines())
        repeated = {nonce: count for nonce, count in runs.items() if count != 1}
        assert not repeated, ('commands ran more than once', repeated)
        assert set(runs) <= set(self.results), 'unknown commands ran'
        outcomes = Counter(outcome for outcome, _ in self.results.values())
        for nonce, (outcome, _) in self.results.items():
            if outcome == 'ok':
                assert runs[nonce] == 1, ('acknowledged command did not run', nonce)
            if outcome == 'refused':
                assert runs[nonce] == 0, ('refused command ran', nonce)
        slowest = max(seconds for _, seconds in self.results.values())
        return dict(outcomes), sum(runs.values()), slowest


def exercise(root, namespaces, in_node, run, nodes, processes, launch, stop, configs, mesh, token, bearer):
    ids = {node['name']: node['node_id'] for node in nodes}
    peers = {0: ('b', ids['b']), 1: ('a', ids['a'])}

    def admin(index, path, body=None):
        request = Request(f'http://127.0.0.1:{4300 + index}{path}',
                          None if body is None else json.dumps(body).encode(),
                          {'Authorization': 'Bearer ' + token, 'Content-Type': 'application/json'})
        with in_node_lock, in_node(index), urlopen(request, timeout=10) as reply:
            return json.load(reply)

    in_node_lock = threading.Lock()  # setns changes one thread; admin calls stay serial

    def route(index):
        status = admin(index, '/admin/api/mesh-commands')
        assert status['available'] and status['node_id'] == nodes[index]['node_id'], status
        target = 'shell:' + peers[index][0]
        matches = [row for row in status['routes'] if row['target'] == target]
        assert len(matches) == 1, (target, status)
        return matches[0]

    def result(port, target, job):
        # Only the accepted receipt is read again; the command never is.
        deadline, text = time.monotonic() + 40, ''
        body = dict(jsonrpc='2.0', id=1, method='tools/call', params=dict(name='job', arguments=dict(id=job, owner_target=target)))
        while time.monotonic() < deadline:
            request = Request(f'https://localhost:{port}/mcp', json.dumps(body).encode(), {
                'Authorization': 'Bearer ' + bearer, 'Content-Type': 'application/json',
                'Accept': 'application/json, text/event-stream'})
            try:
                with urlopen(request, timeout=20, context=trust) as reply:
                    text = reply.read().decode()
                if 'done-' in text or '"failed"' in text:
                    return text
            except (URLError, OSError) as error:
                text = repr(error)
            time.sleep(.05)
        return text

    def sender(port, target):
        def send(nonce, ledger):
            command = f'echo {nonce} >> {shlex.quote(str(ledger))}; echo done-{nonce}'
            body = dict(target=target, tool='shell_exec', arguments=dict(cmd=command, timeout=20))
            request = Request(f'https://localhost:{port}/mcp-relay/call', json.dumps(body).encode(),
                              {'Authorization': 'Bearer ' + bearer, 'Content-Type': 'application/json'})
            try:
                with urlopen(request, timeout=40, context=trust) as reply:
                    text = reply.read().decode()
            except HTTPError as error:
                body = error.read()
                receipt = json.loads(body) if body[:1] == b'{' else {'detail': repr(body[:200])}
                failures.append((round(time.monotonic() - begun, 1), target, error.code, receipt.get('detail')))
                return 'refused' if receipt.get('executed') is False else 'unknown'
            except (URLError, OSError) as error:
                failures.append((round(time.monotonic() - begun, 1), target, repr(getattr(error, 'reason', error))[:120]))
                return 'unknown'
            accepted = json.loads(text)
            if accepted.get('status') == 'running':
                text = result(port, target, accepted['job_id'])
            if f'done-{nonce}' in text:
                return 'ok'
            failures.append((round(time.monotonic() - begun, 1), target, text[:300]))
            return 'unknown'
        return send

    def latency(label):
        for port, target, name in ((4444, 'shell:b', 'b'), (4445, 'shell:a', 'a')):
            send, times = sender(port, target), []
            for number in range(8):
                started = time.monotonic()
                assert send(f'{label}-{number}', root / name / 'latency') == 'ok', failures
                times.append(round((time.monotonic() - started) * 1000))
            print(f'MESH COMMANDS latency {label} executor={name}: {sorted(times)} ms', flush=True)

    begun, failures = time.monotonic(), []
    trust = ssl.create_default_context(cafile=str(root / 'nginx.crt'))
    # Neither node has a mesh_command_routes setting or an enable command.
    # Its signed membership must provide the route to the approved peer.
    def default_routes():
        for index, (name, peer) in peers.items():
            status = admin(index, '/admin/api/mesh-commands')
            matches = [row for row in status['routes'] if row['target'] == 'shell:' + name]
            if not status['available'] or len(matches) != 1 or matches[0]['node_id'] != peer:
                return False
        return True

    wait_event('default routes to both signed peers', default_routes)

    # Automatic routing must not turn an unknown name into an executor.
    absent = root / 'b' / 'unknown-target-ledger'
    body = dict(target='shell:absent', tool='shell_exec',
                arguments=dict(cmd=f'echo unexpected > {shlex.quote(str(absent))}', timeout=20),
                idempotency_key=uuid.uuid4().hex)
    request = Request('https://localhost:4444/mcp-relay/call', json.dumps(body).encode(),
                      {'Authorization': 'Bearer ' + bearer, 'Content-Type': 'application/json'})
    try:
        with urlopen(request, timeout=40, context=trust) as reply:
            raise AssertionError(('unknown executor was admitted', reply.status, reply.read()[:300]))
    except HTTPError as error:
        assert error.code in (403, 404), (error.code, error.read()[:300])
    assert not absent.exists(), 'an unknown executor ran the command'

    latency('default-mesh')
    if os.environ.get('GPTADMIN_QA_LATENCY'):
        return
    wire = Wire()
    traffic = [Traffic(sender(4444, 'shell:b'), root / 'b' / 'ledger'),
               Traffic(sender(4445, 'shell:a'), root / 'a' / 'ledger')]

    def phase(label, kind, check):
        before = [route(index) for index in (0, 1)]
        for load in traffic:
            load.advance(label)
        after = [route(index) for index in (0, 1)]
        for index in (0, 1):
            assert kind is None or (after[index]['path'] or {}).get('kind') == kind, (label, after[index])
            check(before[index], after[index])
        print(f'MESH COMMANDS {label} at {time.monotonic() - begun:.0f}s:', [(peers[i][0], after[i]['path'], 'delivered', after[i]['delivered'],
                                           'fallback', after[i]['fallback']) for i in (0, 1)], flush=True)

    def carried(before, after):
        assert after['delivered'] >= before['delivered'] + 10, (before, after)

    def bypassed(before, after):
        assert after['fallback'] >= before['fallback'] + 10 and after['delivered'] == before['delivered'], (before, after)

    try:
        phase('direct path', 'direct', carried)
        for index, address in ((0, '192.0.2.3'), (1, '192.0.2.2')):
            run(*namespaces[index][0], 'iptables', '-I', 'OUTPUT', '-p', 'udp', '-d', address, '-j', 'DROP')
        # A Hub that met the dead path uses HTTPS for five seconds more, even when
        # iroh is on the relay already: count only once it asks the mesh again.
        wait_event('both Hubs moved to the relay', lambda: all(
            not state['down'] and (state['path'] or {}).get('kind') == 'relay' for state in map(route, (0, 1))), 40)
        phase('direct path blocked', 'relay', carried)
        print(f'MESH COMMANDS stopping meshd at {time.monotonic() - begun:.0f}s', flush=True)
        stop(processes[1][0])
        wait_event('both Hubs noticed the lost meshd', lambda: all(route(i)['down'] for i in (0, 1)), 40)
        phase('meshd stopped', None, bypassed)
        latency('https-fallback')
        (root / 'b' / 'core.sock').unlink(missing_ok=True)
        processes[1] = (launch([mesh / 'meshd', '--config', root / 'b' / 'meshd.toml'], root / 'b', configs[1], index=1), processes[1][1])
        wait_event('mesh route returned by itself', lambda: all(not route(i)['down'] for i in (0, 1)), 45)
        phase('meshd returned', 'relay', carried)
        for load in traffic:
            load.advance('mesh returned without manual enablement')
    finally:
        print('MESH COMMANDS failures:', Counter(row[1:] for row in failures).most_common(12), flush=True)
    wire.judge()
    for load in traffic:
        outcomes, runs, slowest = load.judge()
        print(f'MESH COMMANDS executor={load.ledger.parent.name}: offered={len(load.results)} {outcomes} '
              f'ran={runs} twice=0 slowest={slowest:.1f}s', flush=True)
