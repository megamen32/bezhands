"""Probe the TLS sign-in address without client retries while its local Node restarts."""
import argparse
from contextlib import ExitStack
import json
from pathlib import Path
import ssl
import subprocess
from tempfile import TemporaryDirectory
import threading
import time
from urllib.error import HTTPError, URLError
from urllib.request import urlopen

from ordered_ingress import start_ingress
from ordered_mesh import main, stop, wait

PATH = '/.well-known/oauth-authorization-server'
ENTRY = 'https://192.0.2.3:4447'
LOCAL = 1


def exercise(root, stack, namespaces, nodes, processes, configs, token, in_node, owner, reader_ready):
    start_ingress(root, namespaces[LOCAL][0], nodes, stack, stop, tls=True)
    context = ssl.create_default_context(cafile=str(root / 'writer.crt'))

    def document(url, tls=None):
        try:
            with urlopen(url + PATH, timeout=4, context=tls) as response:
                return response.status, json.load(response)
        except HTTPError as error:
            with error:
                return error.code, None
        except (URLError, OSError, ValueError) as error:
            return type(error).__name__, None

    expected = document('http://192.0.2.2:4300')
    assert expected[0] == 200 and expected[1]['issuer'] == 'https://qa.test', expected
    wait('initial metadata through TLS', lambda: document(ENTRY, context) == expected)
    samples, done = [], threading.Event()

    def probe():
        while not done.is_set():
            start = time.monotonic()
            samples.append((start, document(ENTRY, context)))
            done.wait(max(0, .1 - (time.monotonic() - start)))

    thread = threading.Thread(target=probe)
    thread.start()
    try:
        wait('requests before stop', lambda: len(samples) >= 3)
        stop(processes[LOCAL][1])
        down = time.monotonic()
        wait('requests while the local Node is stopped', lambda: sum(t >= down for t, _ in samples) >= 8)
        up = time.monotonic()
        directory = root / nodes[LOCAL]['name']
        log = stack.enter_context((directory / 'restart.log').open('ab'))
        node = subprocess.Popen(namespaces[LOCAL][0] + [str(binary)], cwd=directory,
                                env=configs[LOCAL], stdout=log, stderr=log)
        stack.callback(stop, node)
        with in_node(LOCAL):
            wait('restarted Node serves its own metadata',
                 lambda: document('http://127.0.0.1:4301') == expected)
        ready = time.monotonic()
        wait('requests after restart', lambda: sum(t >= ready for t, _ in samples) >= 3)
    finally:
        done.set()
        thread.join()

    failed = [status for _, (status, data) in samples if (status, data) != expected]
    assert not failed, f'OAuth discovery failed during restart: {failed}'
    offline = sum(down <= t < up for t, _ in samples)
    print(f'OAuth discovery: {len(samples)} valid TLS responses, {offline} while the local Node was stopped, zero 5xx')


if __name__ == '__main__':
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('binary', type=Path)
    parser.add_argument('mesh', type=Path)
    args = parser.parse_args()
    binary, mesh = args.binary.resolve(strict=True), args.mesh.resolve(strict=True)
    with TemporaryDirectory(prefix='oauth-discovery-restart-') as tmp, ExitStack() as stack:
        main(Path(tmp), stack, binary, mesh, member_recovery=True, update=exercise)
