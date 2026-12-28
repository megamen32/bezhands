"""Run only on a disposable GitHub Linux runner with a dedicated slice."""
from contextlib import ExitStack
import csv
from pathlib import Path
import subprocess
import sys
import tempfile
import time

from mcp_release_run import Hub, connect_mcp, secret
from topology_fixture import execute, wait


def measure(binary, output):
    with tempfile.TemporaryDirectory() as temp, ExitStack() as stack:
        hub = Hub(stack, Path(temp), 'node-100', binary)
        password = secret()
        hub.env.update(ADMIN_PASSWORD=password, GPTADMIN_NODE_BUDGET='1', GOMAXPROCS='1')
        unit = 'memoryprobe.service'
        subprocess.run(['systemd-run', '--unit=' + unit, '--slice=memoryprobe.slice',
                        '--property=Delegate=cpu memory', '--working-directory=' + str(hub.path),
                        *[f'--setenv={k}={v}' for k, v in hub.env.items()], str(binary)], check=True)
        stack.callback(subprocess.run, ['systemctl', 'stop', unit], check=True)
        wait(hub.name, lambda: hub.registered(hub.name, 'online'))
        leaf = Path('/sys/fs/cgroup/memoryprobe.slice') / unit / 'hub'
        assert int((leaf.parent.parent / 'memory.max').read_text()) == 1 << 30
        assert int((leaf / 'memory.max').read_text()) == 256 << 20
        # The relay fixture waits for the command receipt and verifies its file on disk.
        execute(hub, hub, hub)
        call = connect_mcp(hub, password)
        start = time.monotonic()
        peak = 0
        with output.open('w', buffering=1) as stream:
            rows = csv.writer(stream)
            rows.writerow(['elapsed_seconds', 'hub_bytes'])
            seq = 10
            while True:
                assert call(seq, 'ro', f'return {seq}') == seq
                seq += 2
                elapsed = time.monotonic() - start
                current = int((leaf / 'memory.current').read_text())
                rows.writerow([round(elapsed, 3), current])
                peak = max(peak, current)
                if elapsed >= 1800:
                    break
                time.sleep(2)
        print(f'Peak sampled hub usage: {peak} bytes')
        assert peak <= 160 << 20


if __name__ == '__main__':
    measure(Path(sys.argv[1]).resolve(), Path(sys.argv[2]))
