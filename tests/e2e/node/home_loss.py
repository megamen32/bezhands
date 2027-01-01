"""All of home is lost: three candidates go away, a standby outside home serves.

The fixture of ordered_entry: candidates a, b and c, the public entry on
192.0.2.6:443, and here also the standby d (192.0.2.5) and a machine outside
home that checks signed access. b joined without ordered_node_id, as members
of older releases did. Run inside a disposable network namespace; only GitHub
runs it.
"""
from contextlib import ExitStack
import base64
import hashlib
import re
from urllib.parse import parse_qs, urlencode, urlsplit
import http.client
import json
import os
from pathlib import Path
import ssl
import subprocess as sp
import sys
import tempfile
import threading
import time
from urllib.error import HTTPError, URLError
from urllib.request import Request, urlopen

from ordered_entry import start_leaf
from ordered_mesh import main, stop

ENTRY = 'https://localhost'
WRITER = 'https://192.0.2.2:4300'
SPARE_URL = 'https://192.0.2.5:4303'
SPARE = 3  # namespace of the standby
FAILED = (HTTPError, URLError, OSError, http.client.HTTPException, ValueError)


class Refused(Exception):
    """The command did not run; the text says why."""


def until(label, predicate, seconds=60):
    end, last = time.monotonic() + seconds, None
    while time.monotonic() < end:
        try:
            if predicate():
                return
        except FAILED + (Refused, AssertionError) as error:
            last = str(error)[:400]
        time.sleep(.25)
    raise AssertionError((label, last))


def call(context, method, url, bearer, body=None, timeout=10, headers=None):
    """(status, reply) for any answer, an exception only without one."""
    request = Request(url, None if body is None else json.dumps(body).encode(), method=method,
                      headers={'Authorization': 'Bearer ' + bearer, 'Content-Type': 'application/json', **(headers or {})})
    try:
        with urlopen(request, context=context, timeout=timeout) as reply:
            status, raw = reply.status, reply.read()
    except HTTPError as error:
        status, raw = error.code, error.read()
    try:
        return status, json.loads(raw)
    except ValueError:
        return status, raw.decode(errors='replace')


def served_by(root, context):
    """Which node answered TLS at the entry: the entry passes TLS through."""
    link = http.client.HTTPSConnection('localhost', context=context, timeout=4)
    try:
        link.connect()
        der = link.sock.getpeercert(True)
    finally:
        link.close()
    for name in 'abcd':
        if ssl.PEM_cert_to_DER_cert((root/name/'tls.crt').read_text()) == der:
            return name
    return '?'


def journal(path):
    return path.read_text().split() if path.exists() else []


class Machine:
    """Runs one marker command and reads its effect in the machine's journal."""

    def __init__(self, root, context, target, log):
        self.root, self.context, self.target, self.log = root, context, target, log

    def run(self, bearer, marker, url=ENTRY, *, background=False):
        body = dict(target=self.target, tool='shell_exec', background=background, idempotency_key=marker, arguments=dict(
            argv=['/bin/sh', '-c', f'echo {marker} >> {self.log}'], timeout=5, run_as_user='root'))
        status, reply = call(self.context, 'POST', url + '/mcp-relay/call', bearer, body, timeout=20)
        if status != 200:
            raise Refused(f'{status} {json.dumps(reply)[:600]}')
        job = reply.get('job_id') or reply.get('task_id')
        deadline = time.monotonic() + 30
        while reply.get('status') in ('queued', 'running') and time.monotonic() < deadline:
            time.sleep(.2)
            status, reply = call(self.context, 'GET', f'{url}/mcp-relay/job/{job}?detail=full', bearer)
            if status != 200:
                raise Refused(f'job {status} {json.dumps(reply)[:400]}')
        runs = journal(self.log).count(marker)
        assert runs <= 1, (marker, 'executed twice')
        if not runs:
            raise Refused(json.dumps(reply)[:900])
        return job if background else reply

    def refuse(self, bearer, marker, words, url=ENTRY):
        try:
            reply = self.run(bearer, marker, url)
        except Refused as error:
            text = str(error)
            assert marker not in journal(self.log), (marker, 'refused but executed')
            assert any(word in text for word in words), (marker, text)
            return text[:200]
        raise AssertionError((marker, 'executed', reply))


class Load:
    """An allowed connection that keeps sending commands to the outside machine."""

    def __init__(self, machine, bearer):
        self.machine, self.bearer = machine, bearer
        self.ran, self.jobs, self.lost, self.stopped = [], [], 0, threading.Event()
        self.why = None  # what the last lost command was told
        self.thread = threading.Thread(target=self.loop, daemon=True)

    def loop(self):
        for attempt in range(100000):
            if self.stopped.is_set():
                return
            marker = f'load-{attempt}-{os.urandom(4).hex()}'
            try:
                job = self.machine.run(self.bearer, marker, background=True)
                if not job:
                    raise Refused('background command returned no job handle')
                self.jobs.append(job)
                self.ran.append(marker)
            except FAILED + (Refused,) as error:
                self.why = str(error)
                self.lost += 1  # a node that goes away drops a request
                time.sleep(.2)

    def more(self, count):
        goal = len(self.ran) + count

        def reached():
            if len(self.ran) < goal:
                raise Refused(self.why)
            return True
        return reached

    def __enter__(self):
        self.thread.start()
        return self

    def __exit__(self, *_):
        self.stopped.set()
        self.thread.join(60)


def start_outside(root, stack, binary, context, admin):
    """A machine outside home that checks signed access, polling via the entry."""
    home = root/'outside'
    home.mkdir(mode=0o700)
    (home/'no-children.json').write_text('{}')
    status, info = call(context, 'GET', WRITER + '/admin/api/agents/connect-info', admin)
    assert status == 200 and info['shell_token'], (status, info)
    env = dict(PATH=os.environ['PATH'], HOME=str(home), SSL_CERT_FILE=str(root/'ca'), NO_PROXY='*',
               SHELL_NAME='outside', SHELL_IDENTITY_DIR=str(home), SHELL_SPOOL_DIR=str(home/'spool'),
               SHELL_DEFAULT_HOME=str(home), SHELL_DEFAULT_CWD=str(home), SHELLMCP_MCP_CONFIG=str(home/'no-children.json'),
               HUB_URL=ENTRY, SHELLMCP_TOKEN=info['shell_token'], SHELLMCP_MODE='long_poll', SHELLMCP_QUEUE='1',
               SHELLMCP_HEARTBEAT='0', SHELLMCP_SELF_REPAIR_DISABLE='1', SHELLMCP_CONNECTION_RIGHTS_KEY='home')
    log = stack.enter_context((home/'dev.log').open('ab'))
    process = sp.Popen([str(binary.with_name('shellmcp'))], cwd=home, env=env, stdout=log, stderr=log)
    stack.callback(stop, process)
    approve(context, admin, 'shell:outside')
    return Machine(root, context, 'shell:outside', home/'journal')


def approve(context, admin, target):
    def row():
        status, servers = call(context, 'GET', WRITER + '/servers', admin)
        return next((r for r in servers.get('servers', []) if r['server_id'] == target), None) if status == 200 else None
    until(f'{target} registered', row)
    if row()['status'] == 'awaiting_approval':
        status, reply = call(context, 'POST', WRITER + '/mcp-relay/call', admin, dict(
            target='hub', tool='approve_pending_server', arguments=dict(server_id=target)))
        assert status == 200 and reply['status'] == 'completed', (status, reply)
    until(f'{target} online', lambda: row()['status'] == 'online')


def start_standby(root, stack, namespaces, binary, mesh, configs, admin):
    """Join d as standby with the shipped helper, then start its meshd and Node."""
    d = root/'d'
    spare = json.loads((d/'standby.json').read_text())
    sys.path.insert(0, str(Path(__file__).resolve().parents[3]/'scripts'))
    from gptadmin_node_manage import perform_join
    status, grant = call(ssl_context(root), 'POST', WRITER + '/admin/api/nodes/grant', admin, dict(name='shell:d', ttl_minutes=5))
    assert status == 200, ('standby grant', status, grant)
    # The fixture runs meshd itself, so the writer is started without observer_config.
    # A join reads the domain key from there; on a real node it is always set.
    writer = root/'a'/'ordered.json'
    started_with = writer.read_text()
    writer.write_text(json.dumps(dict(json.loads(started_with), observer_config=str(root/'a'/'meshd.toml'))))
    try:
        perform_join(WRITER, grant['grant'], d/'node-identity.json', 'd', [SPARE_URL], '192.0.2.2', None,
                     spare['node_id'], config=d, pin=spare['domain'], ordered_role='standby')
    finally:
        writer.write_text(started_with)
    mesh_cfg = dict(key_path=str(d/'node.key'), domain_pubkey=spare['domain'], roster_file=str(root/'signed'),
                    roster_cache=str(d/'cache'), status_file=str(d/'status'), use_n0_public_relays=False,
                    bind_addr=spare['addrs_hint'][0])
    (d/'mesh.json').write_text(json.dumps(mesh_cfg))
    daemon = dict(mesh_cfg, socket_path=str(d/'core.sock'), load_interval_secs=2)
    (d/'meshd.toml').write_text('\n'.join(f'{k} = {json.dumps(v)}' for k, v in daemon.items()) +
                                f'\n[services]\ngptadmin-control = "{d}/control.sock"\n'
                                f'\n[stream_services]\ngptadmin-hub = "{d}/hub.sock"\nbezhands-https = "{d}/entry.sock"\n')
    # Outside home it has no private HTTPS peers and reaches the others by meshd alone.
    (d/'ordered.json').write_text(json.dumps(dict(
        node_id=spare['node_id'], status_file=str(d/'status'), node_config=str(d/'mesh.json'),
        mesh_socket=str(d/'core.sock'), service_socket=str(d/'control.sock'))))
    inherited = {'ADMIN_PASSWORD', 'OAUTH_CLIENT_SECRET', 'GPTADMIN_NODE_PEERS',
                 'GPTADMIN_READER_OFFLINE_SHARED_SIGNER', 'GPTADMIN_MESH_MODE'}
    env = {k: v for k, v in configs[1].items() if k not in inherited}
    env.update(HOME=str(d), GPTADMIN_ROOT=str(d), GPTADMIN_CONFIG_DIR=str(d), GPTADMIN_HUB_HOST='0.0.0.0',
               GPTADMIN_HUB_PORT='4303', SHELL_NAME='d', SHELL_TOKEN=os.urandom(32).hex(),
               GPTADMIN_ORIGIN_TLS_HOSTS='192.0.2.5,localhost',
               GPTADMIN_ORIGIN_TLS_CERT=str(d/'tls.crt'), GPTADMIN_ORIGIN_TLS_KEY=str(d/'tls.key'),
               GPTADMIN_NODE_PUBLIC_URL=SPARE_URL)
    started = []
    for command in ([mesh/'meshd', '--config', d/'meshd.toml'], [binary]):
        log = stack.enter_context((d/'dev.log').open('ab'))
        process = sp.Popen(namespaces[SPARE][0] + [str(part) for part in command], cwd=d, env=env, stdout=log, stderr=log)
        stack.callback(stop, process)
        started.append(process)
    return started


def ssl_context(root):
    return ssl.create_default_context(cafile=str(root/'ca'))


def records(root, name):
    path = root/name/'connection_rights.json'
    return json.loads(path.read_text())['records'] if path.exists() else []


def revocations(root, name):
    return sum(not record['Record']['Allow'] for record in records(root, name))


def relaunch(root, stack, namespaces, configs, binary, mesh, processes, index):
    name = 'abc'[index]
    d = root/name
    (d/'core.sock').unlink(missing_ok=True)  # as the Node does before it starts its observer
    started = []
    for command in ([mesh/'meshd', '--config', d/'meshd.toml'], [binary]):
        log = stack.enter_context((d/'return.log').open('ab'))
        process = sp.Popen(namespaces[index][0] + [str(part) for part in command], cwd=d, env=configs[index], stdout=log, stderr=log)
        stack.callback(stop, process)
        started.append(process)
    processes[index] = tuple(started)


def connect_app(context, password, profile):
    origin = 'https://qa.test'
    callback = origin + '/connect/callback'
    status, registration = call(context, 'POST', WRITER + '/register', '', dict(redirect_uris=[callback]))
    assert status in (200, 201), status
    client = registration['client_id']
    verifier = os.urandom(32).hex()
    challenge = base64.urlsafe_b64encode(hashlib.sha256(verifier.encode()).digest()).decode().rstrip('=')
    params = dict(client_id=client, response_type='code', redirect_uri=callback, resource=origin + '/mcp',
                  state=os.urandom(16).hex(), scope='gptadmin.read gptadmin.exec offline_access',
                  code_challenge=challenge, code_challenge_method='S256')

    def request(base, path, status, form=None, cookie=''):
        url = urlsplit(base)
        conn = http.client.HTTPSConnection(url.hostname, url.port, context=context, timeout=10)
        try:
            conn.request('POST' if form else 'GET', path, urlencode(form) if form else None,
                         {'Origin': origin, 'Cookie': cookie, 'Content-Type': 'application/x-www-form-urlencoded'})
            response = conn.getresponse()
            assert response.status == status, (path.split('?')[0], response.status)
            return response.headers, response.read().decode()
        finally:
            conn.close()

    login, _ = request(WRITER, '/oauth/authorize', 303, dict(params, password=password, oauth_step='login'))
    cookie = login['Set-Cookie'].split(';')[0]
    _, page = request(WRITER, login['Location'], 200, cookie=cookie)
    fields = dict(re.findall(r'name="(consent|onboarding_token)" value="([^"]+)"', page))
    consent, _ = request(WRITER, '/oauth/authorize', 302, dict(params, **fields, connection_alias='Continuity ' + profile,
        customize_access='on', first_choice='profile', existing_profile=profile, existing_fleet_ack='on'), cookie)
    code = parse_qs(urlsplit(consent['Location']).query)['code'][0]

    def exchange(**grant):
        _, body = request(ENTRY, '/oauth/token', 200, dict(client_id=client, resource=params['resource'], **grant))
        return json.loads(body)

    tokens = exchange(grant_type='authorization_code', code=code, redirect_uri=callback, code_verifier=verifier)

    def renew(access):
        try:
            urlopen(Request(ENTRY + '/mcp', data=b'{}', headers={'Authorization': 'Bearer ' + access,
                    'Content-Type': 'application/json'}), context=context, timeout=10)
        except HTTPError as error:
            assert error.code == 401 and 'resource_metadata=' in error.headers.get('WWW-Authenticate', ''), error.code
        else:
            raise AssertionError('foreign access accepted')
        return exchange(grant_type='refresh_token', refresh_token=tokens['refresh_token'])

    return client, tokens['access_token'], renew


def exercise(root, stack, namespaces, nodes, processes, configs, admin, in_node, owner, reader_ready):
    context = ssl_context(root)
    start_leaf(root, stack, binary, mesh, nodes, namespaces[-1][0])
    spare = json.loads((root/'d'/'standby.json').read_text())
    until('entry learned the standby', lambda: spare['node_id'] in (root/'leaf'/'leaf.toml').read_text())

    status, reply = call(context, 'PUT', WRITER + '/admin/api/access-profiles/home-loss', admin,
                         dict(access_mode='full', approval_mode='bounded_autonomous', allowed_tools=['shell_exec'],
                              allowed_targets=['*']), headers={'If-Match': '*'})
    assert status == 200, (status, reply)
    status, reply = call(context, 'PUT', WRITER + '/admin/api/access-profiles/owner-superuser', admin,
                         dict(access_mode='full', approval_mode='bounded_autonomous', allowed_tools=['*'],
                              allowed_targets=['*']), headers={'If-Match': '*'})
    assert status == 200, (status, reply)

    def issue(name):
        status, reply = call(context, 'POST', WRITER + '/admin/api/mcp/issue-token', admin,
                             dict(client_id=name, role='client', profile_id='home-loss', access_mode='full', ttl_days=1))
        assert status == 200, (status, reply)
        return reply['access_token']
    allowed, revoked, home_only = issue('home-loss-allowed'), issue('home-loss-revoked'), issue('home-loss-home-only')

    outside = start_outside(root, stack, binary, context, admin)
    # An application with a profile, and the owner's own chat, which has none.
    apps = {name: connect_app(context, configs[0]['ADMIN_PASSWORD'], profile)
            for name, profile in (('app', 'home-loss'), ('chat', 'owner-full'))}
    for name, (_, access, _) in apps.items():
        until(name + ' at home', lambda: outside.run(access, f'{name}-home-{os.urandom(4).hex()}'))
    until('outside machine learned the home key', lambda: any((root/'outside').rglob('connection-home.pub')))
    start_standby(root, stack, namespaces, binary, mesh, configs, admin)
    until('standby holds signed decisions', lambda: len(records(root, 'd')) >= 3, 90)
    for bearer, label in ((allowed, 'allowed'), (revoked, 'to-revoke'), (home_only, 'home-only')):
        until('home runs ' + label, lambda: outside.run(bearer, f'home-{label}-{os.urandom(4).hex()}'))

    # b joined without ordered_node_id: it still gets access and keeps its heartbeat.
    member_b = Machine(root, context, 'shell:b', root/'b'/'journal')
    approve(context, admin, 'shell:b')
    until('old member b runs a command at home', lambda: member_b.run(allowed, 'b-home-' + os.urandom(4).hex()))
    status, mesh_nodes = call(context, 'GET', WRITER + '/admin/api/nodes', admin)
    row = next(r for r in mesh_nodes['nodes'] if r['name'] == 'shell:b')
    assert status == 200 and row['state'] == 'ready', (status, row)
    print('Home alive: outside machine and old member b run commands, b is ready', flush=True)

    before = revocations(root, 'd')
    status, reply = call(context, 'DELETE', WRITER + '/admin/api/clients/' + revoked.split('_')[1], admin)
    assert status == 200, (status, reply)
    until('standby received the revocation', lambda: revocations(root, 'd') == before + 1)
    leader_key = json.loads(urlopen(Request(WRITER + '/healthz'), context=context, timeout=5).read())['connection_rights']['key']

    # All of home goes away at once.
    with Load(outside, allowed) as load:
        until('commands before the outage', load.more(3))
        for pair in processes[:3]:
            for process in pair:
                process.kill()
                process.wait()
        lost = time.monotonic()
        until('entry falls back to the standby', lambda: served_by(root, context) == 'd', 120)
        first = len(load.jobs)
        until('allowed commands through the standby', load.more(3), 120)
        local = {}
        for name, (_, access, renew) in apps.items():
            local[name] = renew(access)
            assert 'refresh_token' not in local[name] and 0 < local[name]['expires_in'] <= 3600
            outside.run(local[name]['access_token'], name + '-standby')
        print('The application and the owner chat work through the standby', flush=True)
        print(f'Home lost: commands to the outside machine run through the standby after {time.monotonic() - lost:.1f}s', flush=True)
        denied = ('401', '403', 'revoked', 'unauthorized')
        print('Revoked connection refused:', outside.refuse(revoked, 'spare-revoked', denied), flush=True)
        for target in ('shell:a', 'shell:b'):
            started = time.monotonic()
            text = Machine(root, context, target, root/target[-1]/'journal').refuse(allowed, 'spare-home-' + target[-1], ('standby_refused',))
            assert time.monotonic() - started < 5, (target, 'refusal was not immediate')
            print(f'Home machine {target} refused at once:', text[:120], flush=True)
        status, reply = call(context, 'POST', ENTRY + '/admin/api/mcp/issue-token', admin,
                             dict(client_id='home-loss-new', role='client', ttl_days=1))
        assert status == 403 and 'standby_refused' in json.dumps(reply), (status, reply)
        status, reply = call(context, 'POST', ENTRY + '/register', '', dict(redirect_uris=['https://qa.test/cb']))
        assert status == 403 and 'standby_refused' in json.dumps(reply), (status, reply)
        print('New access refused by the standby', flush=True)
        spare_jobs = load.jobs[first:]

        # Home returns while the commands keep coming.
        for index in range(3):
            relaunch(root, stack, namespaces, configs, binary, mesh, processes, index)
        until('entry routes to home again', lambda: served_by(root, context) == 'a', 180)
        until('former leader leads again', lambda: all(owner(i) == nodes[0]['node_id'] for i in range(3)), 120)
        until('commands after the return', load.more(5), 120)
        for name, (_, _, renew) in apps.items():
            outside.run(renew(local[name]['access_token'])['access_token'], name + '-return')
    print(f'Home returned under load: {len(load.ran)} commands ran, {load.lost} met a change', flush=True)

    counts = {}
    for marker in journal(outside.log):
        counts[marker] = counts.get(marker, 0) + 1
    twice = [m for m, n in counts.items() if n > 1]
    assert not twice, ('executed twice', twice[:5])
    assert all(counts.get(marker) == 1 for marker in load.ran), 'a reported command is missing in the journal'

    # Nothing to merge: home's key and clients are as before, nothing new was issued.
    health = json.loads(urlopen(Request(WRITER + '/healthz'), context=context, timeout=5).read())
    assert health['connection_rights']['key'] == leader_key, 'home changed its key'
    status, clients = call(context, 'GET', WRITER + '/admin/api/clients', admin)
    assert status == 200 and 'home-loss-new' not in json.dumps(clients), (status, 'a client appeared')

    # Results of commands accepted without home are read from the standby.
    assert spare_jobs, 'no job was accepted by the standby'
    for job in spare_jobs[-3:]:
        status, reply = call(context, 'GET', f'{SPARE_URL}/mcp-relay/job/{job}?detail=full', allowed)
        assert status == 200 and reply.get('status') == 'completed', (job, status, reply)
    print('Results of commands accepted without home are readable on the standby', flush=True)

    # The owner sees in the journal who signed in through the standby, nobody else.
    def standby_sign_ins():
        status, page = call(context, 'GET', WRITER + '/admin/api/audit?security=1&limit=500', admin)
        events = page.get('events', []) if status == 200 else []
        return {e['fields'].get('client') for e in events if e.get('name') == 'standby_access'}
    until('standby sign-ins reached the owner journal', lambda: standby_sign_ins() == {'home-loss-allowed', *(app[0] for app in apps.values())}, 90)


if __name__ == '__main__':
    binary, mesh = (Path(arg).resolve(strict=True) for arg in sys.argv[1:])
    with tempfile.TemporaryDirectory() as tmp, ExitStack() as resources:
        try:
            main(Path(tmp), resources, binary, mesh, member_recovery=True, third_member=True,
                 direct=True, standby=True, entry=True, update=exercise)
        except BaseException:
            resources.close()  # stop the processes, so the logs are complete
            for log in sorted(Path(tmp).rglob('*.log')):
                lines = log.read_text(errors='replace').splitlines()
                print(f'--- {log.relative_to(tmp)} (last 40 of {len(lines)})', *lines[-40:], sep='\n', flush=True)
            raise
