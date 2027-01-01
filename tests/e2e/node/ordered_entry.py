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


def start_leaf(root, stack, binary, mesh, nodes, *, default_entry=False):
    """The public entry learns its candidates from the signed list."""
    leaf = root/'leaf'
    env = dict(PATH=os.environ['PATH'], HOME=str(leaf), GPTADMIN_CONFIG_DIR=str(leaf),
               GPTADMIN_ROOT=str(leaf), GPTADMIN_MESH_MODE='ordered', SHELL_NAME='edge',
               GPTADMIN_MESHD_BIN=str(mesh/'meshd'), GPTADMIN_MESH_ROSTER_BIN=str(mesh/'mesh-roster'))
    if default_entry:
        env['PUBLIC_ORIGIN'] = 'https://localhost'
    else:
        env['GPTADMIN_LEAF_HTTPS_ENTRY'] = json.dumps(
            dict(listen='192.0.2.1:443', sites=['localhost'], addresses=[]))
    proc = subprocess.Popen([binary], cwd=leaf, env=env)
    stack.callback(stop, proc)
    if not default_entry:
        # Give unmodified home_loss clients a non-loopback source address.
        hop = subprocess.Popen(['socat', 'TCP4-LISTEN:443,bind=127.0.0.1,reuseaddr,fork', 'TCP4:192.0.2.1:443'],
                               stderr=subprocess.DEVNULL)
        stack.callback(stop, hop)
    generated = leaf/'leaf.toml'
    wait('first leaf configuration', generated.exists)
    assert nodes[1]['node_id'] not in generated.read_text()
    wait('signed roster pulled from first candidate', lambda: nodes[1]['node_id'] in generated.read_text())
    return generated


def exercise(root, stack, namespaces, nodes, processes, configs, token, in_node, owner, reader_ready):
    start_leaf(root, stack, binary, mesh, nodes, default_entry=True)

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
        # Keep localhost as SNI but send from the real bridge address: the
        # receiving Hub rejects forwarded loopback addresses.
        client = http.client.HTTPSConnection('localhost', context=context, timeout=4,
                                             source_address=('192.0.2.1', 0))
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


if __name__ == '__main__':
    binary, mesh = (Path(arg).resolve(strict=True) for arg in sys.argv[1:])
    os.environ['GPTADMIN_QA_LEAF_ENTRY'] = '1'
    with tempfile.TemporaryDirectory() as tmp, ExitStack() as resources:
        main(Path(tmp), resources, binary, mesh, member_recovery=True, third_member=True,
             direct=True, update=exercise)
