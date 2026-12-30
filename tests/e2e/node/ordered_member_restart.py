"""A member restarts under a command it issued itself: nothing may be lost or repeated.

The command must finish once, its answer must stay readable by the task ID
through the writer and through the member, and the member must tell its executor
that the task is settled. Otherwise the executor resends the answer forever.
Run inside a fresh network namespace:
sudo unshare -n python3 ordered_member_restart.py NODE MESH_BIN_DIR [--released]
"""
import argparse
from contextlib import ExitStack
import json
from pathlib import Path
import subprocess as sp
from tempfile import TemporaryDirectory
import time
from urllib.error import HTTPError
from urllib.request import Request, urlopen

from ordered_mesh import main, stop, wait

WRITER, MEMBER = 0, 1


def exercise(root, stack, namespaces, nodes, processes, configs, token, in_node, owner, reader_ready):
    home = root / nodes[MEMBER]['name']
    target = 'shell:' + nodes[MEMBER]['name']

    def run(node, code):
        body = dict(jsonrpc='2.0', id=1, method='tools/call', params=dict(
            name='exec', arguments=dict(code=code, timeout_ms=20000)))
        request = Request(f'http://127.0.0.1:{4300 + node}/mcp', json.dumps(body).encode(), {
            'Content-Type': 'application/json', 'Accept': 'application/json, text/event-stream',
            'Authorization': 'Bearer ' + token})
        try:
            with in_node(node), urlopen(request, timeout=30) as reply:
                return json.load(reply)['result']['structuredContent']
        except HTTPError as error:
            return dict(status=error.code, error=error.read()[:300].decode())

    def start(command):
        # A bare running answer names the task only inside its next_call.
        return run(WRITER, 'const r = await mcp.call(%s, "shell_exec", {cmd: %s, run_as_user: "root", background: true});'
                           ' return {status: r.status, job_id: r.job_id};'
                   % (json.dumps(target), json.dumps(command)))

    def task():
        """(status, output) of the task as each node reports it."""
        rows = []
        for node in (WRITER, MEMBER):
            reply = run(node, f'return await mcp.tasks.get({json.dumps(issued)});').get('result') or {}
            rows.append((reply.get('status'), (reply.get('result') or {}).get('stdout')))
        return rows

    wait('member answers', lambda: start('true')['status'] == 'completed')
    runs = home / 'runs'
    issued = start(f'echo started >> {runs}; sleep {args.seconds}; echo finished >> {runs}; echo kept')['result']['job_id']
    wait('command started', runs.exists)
    processes[MEMBER][1].terminate()
    processes[MEMBER][1].wait(timeout=90)
    assert runs.read_text().split() == ['started'], 'the command ended before the member stopped'
    log = stack.enter_context((home / 'restart.log').open('ab'))
    process = sp.Popen(namespaces[MEMBER][0] + [str(args.binary)], cwd=home, env=configs[MEMBER], stdout=log, stderr=log)
    stack.callback(stop, process)
    wait('answer readable through both nodes', lambda: task() == [('completed', 'kept\n')] * 2)
    assert runs.read_text().split() == ['started', 'finished'], runs.read_text()

    outbox = home / 'spool' / 'outbox'
    receipt, schedule = outbox / f'{issued}.json', outbox / f'{issued}.retry'

    def settled():
        return not receipt.exists() or schedule.exists() and json.loads(schedule.read_text()).get('refusals')

    wait('member settled its own task', settled)
    if args.released:
        deadline = time.monotonic() + 240  # five refusals, 10 s to 80 s apart
        while receipt.exists():
            assert time.monotonic() < deadline, schedule.read_text()
            time.sleep(1)
        assert not schedule.exists() and task() == [('completed', 'kept\n')] * 2, task()
        print('The executor released the settled answer', flush=True)
    print('A command survived the restart of the member that issued it', flush=True)


if __name__ == '__main__':
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('binary', type=Path)
    parser.add_argument('mesh', type=Path)
    parser.add_argument('--seconds', type=int, default=6)
    parser.add_argument('--released', action='store_true', help='also wait until the executor drops the settled answer')
    args = parser.parse_args()
    args.binary, args.mesh = args.binary.resolve(strict=True), args.mesh.resolve(strict=True)
    with TemporaryDirectory(prefix='gptadmin-member-restart-') as tmp, ExitStack() as resources:
        main(Path(tmp), resources, args.binary, args.mesh, member_recovery=True, update=exercise, third_member=True)
