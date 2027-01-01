"""Observe a real meshd HTTPS probe with no legacy entry watcher switch."""
from contextlib import ExitStack
import json
import os
from pathlib import Path
import socket
import subprocess
import sys
import tempfile
import time
from urllib.request import urlopen

from ordered_mesh import run, stop, wait


def exercise(root, stack, binary):
    # Both listeners and all child processes are confined to the CI namespace.
    try:
        assert os.stat('/proc/self/ns/net').st_ino != os.stat('/proc/1/ns/net').st_ino
    except PermissionError:
        assert {name for _, name in socket.if_nameindex()} == {'lo'}
    run('ip', 'link', 'set', 'lo', 'up')
    origin = stack.enter_context(socket.socket())
    origin.bind(('127.0.0.2', 443))
    origin.listen()

    config = root / 'entry-watch.json'
    config.write_text(json.dumps(dict(Site='watch.fixture.invalid', Service='web',
                                      Addresses=['127.0.0.2'])))
    env = dict(PATH=os.environ['PATH'], HOME=str(root), GPTADMIN_CONFIG_DIR=str(root),
               GPTADMIN_ROOT=str(root), GPTADMIN_ENV_FILE=str(root / 'no-env'),
               GPTADMIN_HUB_HOST='127.0.0.1', GPTADMIN_HUB_PORT='4830',
               GPTADMIN_MESH_MODE='ordered', SHELL_NAME='entry-watch-fixture',
               CTL_TOKEN='fixture-only-ctl', SHELL_TOKEN='fixture-only-shell',
               OAUTH_CLIENT_SECRET='fixture-only-oauth')
    log_path = root / 'node.log'
    with log_path.open('wb') as log:
        node = subprocess.Popen([binary], cwd=root, env=env, stdout=log, stderr=log)
    stack.callback(stop, node)

    def listening():
        assert node.poll() is None, log_path.read_text()[-4000:]
        with urlopen('http://127.0.0.1:4830/version', timeout=1) as reply:
            return isinstance(json.load(reply), dict)

    wait('Node version endpoint ready before the watcher assertion', listening)
    wait('managed meshd socket ready before the watcher assertion',
         (root / 'ordered-mesh' / 'core.sock').is_socket)

    # Count bytes from the configured address, not a Hub flag or a generated
    # file. The isolated origin need not have a publicly trusted certificate
    # to show that meshd made a TLS observation attempt.
    deadline = time.monotonic() + 45
    while time.monotonic() < deadline:
        origin.settimeout(max(.01, deadline - time.monotonic()))
        try:
            client, _ = origin.accept()
        except TimeoutError:
            break
        with client:
            client.settimeout(1)
            try:
                if client.recv(1) == b'\x16':
                    print('Default entry watcher contacted the configured origin over TLS', flush=True)
                    return
            except TimeoutError:
                pass
    assert listening(), 'Node stopped before the watcher assertion'
    raise AssertionError('managed meshd did not probe entry-watch.json without BEZHANDS_ENTRY_WATCH')


if __name__ == '__main__':
    executable = Path(sys.argv[1]).resolve(strict=True)
    with tempfile.TemporaryDirectory() as tmp, ExitStack() as resources:
        exercise(Path(tmp), resources, executable)
