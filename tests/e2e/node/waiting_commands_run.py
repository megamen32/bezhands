#!/usr/bin/env python3
"""Commands that wait for a client that is off.

What waited too long, or was cancelled in the panel, must not run when the
client returns, and its author must read that it was not executed.
Run inside a fresh network namespace:
sudo unshare -n python3 waiting_commands_run.py NODE SHELLMCP
"""
from contextlib import ExitStack
import json
from pathlib import Path
import subprocess
import sys
import tempfile
import time

from topology_fixture import Hub, secret, wait


def main(node, executor):
    with tempfile.TemporaryDirectory(prefix='waiting-', dir=node.parent) as tmp, ExitStack() as stack:
        root = Path(tmp)
        hub = Hub(stack, root, 'waiting-hub', node)
        hub.env.update(ADMIN_PASSWORD=secret())
        hub.start()
        worker = hub.worker(root, 'waiting-client', executor)
        token = hub.api('/admin/api/mcp/issue-token', dict(client_id='waiting', role='owner', ttl_days=1, access_mode='full'))['access_token']
        marks = root / 'marks'
        marks.touch()

        def script(code):
            answer = hub.api('/mcp', dict(jsonrpc='2.0', id=1, method='tools/call', params=dict(name='exec', arguments=dict(code=code))), token)
            return answer['result']['structuredContent']['result']

        def arguments(name, **more):
            return dict(argv=['/bin/sh', '-c', f'echo {name} >> {marks}'], run_as_user='root', **more)

        def send(name, **more):
            answer = hub.api('/mcp-relay/call', dict(target=worker.target, tool='shell_exec', arguments=arguments(name, **more)), token)
            assert answer.get('job_id'), answer
            return answer['job_id']

        def ran():
            return sorted(marks.read_text().split())

        def waiting(body=None):
            return hub.api('/admin/api/waiting?target=' + worker.target, body)

        def not_executed(id):
            task = script(f"return await mcp.tasks.get('{id}')")
            assert task['status'] == 'cancelled' and task['statusMessage'].startswith('not executed'), task
            return task['statusMessage']

        worker.stop()
        begin = time.monotonic()
        late = send('late', timeout=5)
        send('unlimited')
        script(f"return await mcp.tasks.start('{worker.target}', 'shell_exec', {json.dumps(arguments('deferred', timeout=5))})")
        assert waiting()['waiting'] == 3, waiting()
        time.sleep(max(0, 61 - (time.monotonic() - begin)))
        worker.start()
        wait('what may wait ran', lambda: ran() == ['deferred', 'unlimited'])
        print('PASS a command that waited longer than allowed did not run. Its author reads:', not_executed(late), flush=True)

        worker.stop()
        send('short', timeout=5)
        worker.start()
        wait('a restart of the client loses nothing', lambda: 'short' in ran())

        worker.stop()
        dropped = [send('dropped', timeout=600) for _ in range(3)]
        seen = waiting()
        assert seen['waiting'] == 3, seen
        send('kept', timeout=600)
        assert waiting(dict(confirm=True, observed_at=seen['observed_at']))['cancelled'] == 3
        worker.start()
        wait('the command sent after the count ran', lambda: 'kept' in ran())
        assert ran() == ['deferred', 'kept', 'short', 'unlimited'], ran()
        for id in dropped:
            not_executed(id)
        print('PASS three commands were cancelled before they started, the one sent after the count ran', flush=True)


if __name__ == '__main__':
    subprocess.run(['ip', 'link', 'set', 'lo', 'up'], check=True)
    main(*(Path(name).resolve(strict=True) for name in sys.argv[1:3]))
