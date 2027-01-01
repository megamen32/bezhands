"""A provisioned entry observer samples both addresses without an enable switch.

Run inside a fresh network namespace with the packaged Node and MeshD.
"""
from contextlib import ExitStack
import json
from pathlib import Path
import subprocess
import sys
from tempfile import TemporaryDirectory

from ordered_mesh import main, stop, wait
from ordered_slow_commit import daemon


def exercise(root, stack, namespaces, nodes, processes, configs, token, in_node, owner, reader_ready):
    directory = root / 'b'
    site, addresses = 'qa.test', ['192.0.2.1', '192.0.2.2']
    watch = directory / 'entry-watch.json'
    watch.write_text(json.dumps(dict(Site=site, Addresses=addresses, Service='bezhands-https')))
    config = directory / 'ordered.json'
    config.write_text(json.dumps(dict(json.loads(config.read_text()),
                                      observer_config=str(directory / 'meshd.toml'))))
    for process in reversed(processes[1]):
        stop(process)

    def samples():
        try:
            status = daemon(directory, 'GET', '/v1/status')
        except (ConnectionError, TimeoutError):
            return False
        external = (status.get('https_entry') or {}).get('external') or []
        return {(row['site'], row['address']) for row in external if isinstance(row.get('ok'), bool)} == {
            (site, address + ':443') for address in addresses
        }

    def start(env):
        log = stack.enter_context((directory / 'observer-default.log').open('ab'))
        process = subprocess.Popen([*namespaces[1][0], str(binary)], cwd=directory,
                                   env=env, stdout=log, stderr=log)
        stack.callback(stop, process)
        return process

    # First prove the same settings are valid through the existing explicit path.
    opt_in = start(dict(configs[1], BEZHANDS_ENTRY_WATCH=str(watch)))
    wait('explicit entry watcher samples both configured addresses', samples)
    stop(opt_in)
    (directory / 'core.sock').unlink(missing_ok=True)

    # No DNS changes are required to check actual observations on this stand.
    start(configs[1])
    wait('default entry watcher samples both configured addresses without BEZHANDS_ENTRY_WATCH', samples)
    print('MeshD sampled both configured entry addresses without a watcher enable switch.')


if __name__ == '__main__':
    binary, mesh = (Path(arg).resolve(strict=True) for arg in sys.argv[1:])
    with TemporaryDirectory(prefix='gptadmin-entry-watch-') as tmp, ExitStack() as resources:
        main(Path(tmp), resources, binary, mesh, member_recovery=True, third_member=True, update=exercise)
