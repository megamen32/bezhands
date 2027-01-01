"""Run inside the same disposable network namespace as ordered_mesh."""
from contextlib import ExitStack
import http.client
import json
import os
from pathlib import Path
import socket
import ssl
import subprocess
import sys
import tempfile
import threading

from ordered_mesh import main, stop, wait


# The client uses SNI localhost. A TCP hop from loopback gives the leaf a
# non-loopback client address without overriding the leaf's wildcard listener.
ENTRY_PORT = 4458


def start_leaf(root, stack, binary, mesh, nodes):
    """The public entry on 192.0.2.1:443; it learns the nodes from the signed list."""
    leaf = root/'leaf'
    env = dict(PATH=os.environ['PATH'], HOME=str(leaf), GPTADMIN_CONFIG_DIR=str(leaf),
               GPTADMIN_ROOT=str(leaf), GPTADMIN_MESH_MODE='ordered', SHELL_NAME='edge',
               GPTADMIN_MESHD_BIN=str(mesh/'meshd'), GPTADMIN_MESH_ROSTER_BIN=str(mesh/'mesh-roster'),
               PUBLIC_ORIGIN='https://localhost')
    proc = subprocess.Popen([binary], cwd=leaf, env=env)
    stack.callback(stop, proc)
    # Clients of the test ask for https://localhost, but a node takes no loopback
    # client from the entry. This hop gives them the address of the bridge.
    hop = subprocess.Popen(['socat', f'TCP4-LISTEN:{ENTRY_PORT},bind=127.0.0.1,reuseaddr,fork', 'TCP4:192.0.2.1:443'],
                           stderr=subprocess.DEVNULL)
    stack.callback(stop, hop)
    generated = leaf/'leaf.toml'
    wait('first leaf configuration', generated.exists)
    assert nodes[1]['node_id'] not in generated.read_text()
    wait('signed roster pulled from first candidate', lambda: nodes[1]['node_id'] in generated.read_text())
    return generated


def exercise(root, stack, namespaces, nodes, processes, configs, token, in_node, owner, reader_ready):
    start_leaf(root, stack, binary, mesh, nodes)

    # Capture both the public TCP socket and mesh UDP on the leaf.
    capture = stack.enter_context(socket.socket(socket.AF_PACKET, socket.SOCK_RAW, socket.htons(3)))
    capture.settimeout(.2)
    finished = threading.Event()
    marker = os.urandom(16).hex().encode()
    seen = set()

    def record():
        while not finished.is_set():
            try:
                packet = capture.recv(65536)
            except TimeoutError:
                continue
            if marker in packet or token.encode() in packet or b'POST /mcp-relay/call' in packet:
                seen.add('plaintext')
            if len(packet) > 54 and packet[12:14] == b'\x08\x00':
                if packet[23] == 6 and packet[36:38] == b'\x01\xbb':
                    seen.add('https')
                if packet[23] == 17 and 4103 in (int.from_bytes(packet[34:36], 'big'), int.from_bytes(packet[36:38], 'big')):
                    seen.add('mesh')

    worker = threading.Thread(target=record)
    worker.start()
    stack.callback(worker.join)
    stack.callback(finished.set)
    context = ssl.create_default_context(cafile=str(root/'ca'))

    def command(name):
        client = http.client.HTTPSConnection('localhost', ENTRY_PORT, context=context, timeout=4)
        try:
            client.connect()
            expected = ssl.PEM_cert_to_DER_cert((root/name/'tls.crt').read_text())
            if client.sock.getpeercert(True) != expected:
                return False
            body = json.dumps(dict(target='hub', tool='expose_service', arguments=dict(action='list')))
            client.request('POST', '/mcp-relay/call', body, {'Authorization': 'Bearer '+token,
                           'Content-Type': 'application/json', 'X-Test-Marker': marker.decode()})
            reply = client.getresponse()
            if reply.status != 200:
                return False
            result = json.load(reply)
            return result['status'] == 'completed' and result['response']['exposures'] == []
        except (OSError, http.client.HTTPException):
            return False
        finally:
            client.close()

    wait('command over leaf to original writer', lambda: command('a'))
    for process in processes[0]:
        process.kill()
        process.wait()
    wait('command over leaf to newly learned successor', lambda: command('b'))
    finished.set()
    worker.join()
    assert seen == {'https', 'mesh'}, seen
    print('Leaf passed TLS to both writers; no plaintext command or credential in capture')


def watch_with_default(root, stack, binary, mesh):
    # This node supervises its own daemon. Only the data file and the exact
    # DNS provider scope are supplied; there is no watcher environment switch.
    watch = root/'watch'
    watch.mkdir()
    calls, helper = watch/'dns-calls', watch/'dns-helper'
    helper.write_text(
        '#!/usr/bin/python3\nimport json, sys\n'
        'from pathlib import Path\n'
        'request = json.load(sys.stdin)\n'
        f'with Path({str(calls)!r}).open("a") as out:\n'
        '    out.write(json.dumps(request) + "\\n")\n'
        'print(json.dumps(dict(ok=True, values=["192.0.2.90"])))\n')
    helper.chmod(0o700)
    site = 'entry.fixture.test'
    (watch/'entry-watch.json').write_text(json.dumps(dict(
        Site=site, Addresses=['192.0.2.90', '192.0.2.91'])))
    env = dict(PATH=f'{mesh}:{os.environ["PATH"]}', HOME=str(watch),
               GPTADMIN_CONFIG_DIR=str(watch), GPTADMIN_ROOT=str(watch),
               GPTADMIN_HUB_HOST='127.0.0.1', GPTADMIN_HUB_PORT='4399',
               GPTADMIN_FRP_DNS_PROVIDER='exec', GPTADMIN_FRP_DNS_NAME=site,
               GPTADMIN_FRP_DNS_ZONE='fixture.test', GPTADMIN_FRP_DNS_HELPER=str(helper))
    with (watch/'node.log').open('w+') as log:
        node = subprocess.Popen([binary], cwd=watch, env=env, stdout=log, stderr=log)
        stack.callback(stop, node)
        try:
            wait('default entry watcher read its DNS pool',
                 lambda: calls.exists() and calls.read_bytes().endswith(b'\n'))
        except AssertionError:
            log.seek(0)
            print(log.read()[-6000:], flush=True)
            raise
    requests = [json.loads(line) for line in calls.read_text().splitlines() if line]
    assert requests and all(request == dict(action='read_a_pool', name=site)
                            for request in requests), requests
    print('Default entry watcher read its scoped DNS pool without changing it on an unconfirmed diagnosis', flush=True)


if __name__ == '__main__':
    binary, mesh = (Path(arg).resolve(strict=True) for arg in sys.argv[1:])
    os.environ['GPTADMIN_QA_LEAF_ENTRY'] = '1'
    with tempfile.TemporaryDirectory() as tmp, ExitStack() as resources:
        root = Path(tmp)
        main(root, resources, binary, mesh, member_recovery=True, third_member=True,
             direct=True, update=exercise)
        watch_with_default(root, resources, binary, mesh)
