"""Run only on a disposable GitHub Linux runner with a dedicated slice."""
from contextlib import ExitStack
import csv
import json
from pathlib import Path
import subprocess
import sys
import tempfile
import time

from mcp_release_run import Hub, connect_mcp, secret
from topology_fixture import execute, wait


def measure(binary, shell, output):
    with tempfile.TemporaryDirectory() as temp, ExitStack() as stack:
        hub = Hub(stack, Path(temp), 'node-100', binary)
        password = secret()
        hub.env.update(ADMIN_PASSWORD=password, GPTADMIN_NODE_BUDGET='1', GOMAXPROCS='1',
                       SHELLMCP_DEFAULT_USER='root')
        unit = 'memoryprobe.service'
        subprocess.run(['systemd-run', '--unit=' + unit, '--slice=memoryprobe.slice',
                        '--property=Delegate=cpu memory', '--working-directory=' + str(hub.path),
                        *[f'--setenv={k}={v}' for k, v in hub.env.items()], str(binary)], check=True)
        stack.callback(subprocess.run, ['systemctl', 'stop', unit], check=True)
        wait(hub.name, lambda: hub.registered(hub.name, 'online'))
        worker = hub.worker(Path(temp), 'node-200', shell)
        leaf = Path('/sys/fs/cgroup/memoryprobe.slice') / unit / 'hub'
        assert int((leaf.parent.parent / 'memory.max').read_text()) == 1 << 30
        assert int((leaf / 'memory.max').read_text()) == 256 << 20
        # The relay fixture waits for the command receipt and verifies its file on disk.
        execute(hub, hub, hub)
        call = connect_mcp(hub, password)
        start = time.monotonic()
        peaks = {'single': 0, 'catalog_200': 0}
        clients = []
        with output.open('w', buffering=1) as stream:
            rows = csv.writer(stream)
            rows.writerow(['scenario', 'elapsed_seconds', 'hub_bytes'])
            seq = 10
            while True:
                elapsed = time.monotonic() - start
                if elapsed >= 600 and not clients:
                    for _ in range(200):
                        client = connect_mcp(hub, password)
                        query = json.dumps({'query': 'shell_exec', 'target': worker.target,
                                            'detail': 'full', 'limit': 1})
                        assert client(3, 'ro', f"return await mcp.call('hub', 'search', {query})")
                        clients.append(client)
                        elapsed = time.monotonic() - start
                        current = int((leaf / 'memory.current').read_text())
                        rows.writerow(['catalog_200', round(elapsed, 3), current])
                        peaks['catalog_200'] = max(peaks['catalog_200'], current)
                scenario = 'catalog_200' if clients else 'single'
                assert call(seq, 'ro', f'return {seq}') == seq
                seq += 2
                elapsed = time.monotonic() - start
                current = int((leaf / 'memory.current').read_text())
                rows.writerow([scenario, round(elapsed, 3), current])
                peaks[scenario] = max(peaks[scenario], current)
                if elapsed >= 1800:
                    break
                time.sleep(2)
        print(f'Peak sampled hub usage: {peaks}')
        assert all(peak <= 160 << 20 for peak in peaks.values()), peaks


if __name__ == '__main__':
    measure(Path(sys.argv[1]).resolve(), Path(sys.argv[2]).resolve(), Path(sys.argv[3]))
