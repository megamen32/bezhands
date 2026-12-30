"""Disposable TLS nginx and a separately enrolled WebSocket Node fixture."""
import json
import os
import re
import socket
import subprocess
from urllib.parse import urlencode
from urllib.request import Request, install_opener, urlopen

from gptadmin_node_manage import perform_join
from topology_fixture import Hub, Service, wait


class ExecutorIdentityRefused(AssertionError):
    """The pending executor does not carry the fingerprint it enrolled with."""


def pending_executor(servers, target):
    return next((row for row in servers
                 if row.get('server_id') == target and row.get('status') == 'awaiting_approval'), None)


def approve_remote_executor(api, target, fingerprint, wait_for=wait):
    """Approve the pending remote executor only when the hub sees the exact
    fingerprint the Node enrolled with; any other identity is refused."""
    wait_for('remote executor pending approval', lambda: pending_executor(api('/servers')['servers'], target))
    seen = ((pending_executor(api('/servers')['servers'], target) or {}).get('meta') or {}).get('fingerprint')
    if not fingerprint or seen != fingerprint:
        raise ExecutorIdentityRefused('remote executor fingerprint does not match its enrolled identity; not approved')
    context = api('/mcp-relay/servers').get('context', '')
    approval = api('/mcp-relay/call', {'target': 'hub', 'tool': 'approve_pending_server',
                                       'arguments': {'server_id': target}, 'context': context, 'detail': 'full'})
    if (approval.get('response') or {}).get('ok') is not True:
        raise AssertionError('hub did not accept the remote executor approval')
    wait_for('remote executor approved', lambda: any(
        row.get('server_id') == target and row.get('status') == 'online' for row in api('/servers')['servers']))


def start_remote_ingress(hub, root, stack, binary, port):
    cert, key = root / 'ingress.crt', root / 'ingress.key'
    subprocess.run(['openssl', 'req', '-x509', '-newkey', 'rsa:2048', '-nodes', '-days', '1',
                    '-subj', '/CN=localhost', '-addext', 'subjectAltName=DNS:localhost',
                    '-keyout', str(key), '-out', str(cert)], check=True, capture_output=True)
    config = root / 'ingress-nginx.conf'
    config.write_text(f'''pid {root}/ingress.pid;
master_process off;
error_log {root}/ingress-error.log;
events {{ worker_connections 128; }}
http {{
  access_log {root}/ingress-access.log;
  client_body_temp_path {root}/client-body;
  proxy_temp_path {root}/proxy;
  fastcgi_temp_path {root}/fastcgi;
  uwsgi_temp_path {root}/uwsgi;
  scgi_temp_path {root}/scgi;
  map $http_upgrade $connection_upgrade {{ default upgrade; '' close; }}
  server {{ listen 127.0.0.1:{port} ssl;
    ssl_certificate {cert}; ssl_certificate_key {key};
    location / {{ if (-f {root}/writer-route-isolated) {{ return 503; }}
      proxy_http_version 1.1; proxy_set_header Upgrade $http_upgrade;
      proxy_set_header Connection $connection_upgrade; proxy_read_timeout 60s;
      proxy_next_upstream off; proxy_pass {hub.origin}; }}
  }}
}}''')
    nginx = subprocess.Popen([os.environ.get('GPTADMIN_QA_NGINX', 'nginx'), '-c', str(config), '-g', 'daemon off;'],
                             stdout=subprocess.DEVNULL, stderr=subprocess.PIPE)
    def stop_nginx():
        if nginx.poll() is None:
            nginx.terminate()
        nginx.wait(timeout=10)
    stack.callback(stop_nginx)
    def listening():
        if nginx.poll() is not None:
            raise RuntimeError('isolated nginx exited: ' + nginx.stderr.read(1000).decode(errors='replace'))
        try:
            with socket.create_connection(('127.0.0.1', port), timeout=.5):
                return True
        except OSError:
            return False
    wait('isolated TLS nginx', listening)
    previous_cert = os.environ.get('SSL_CERT_FILE')
    os.environ['SSL_CERT_FILE'] = str(cert)
    # Since Python 3.12 the first urlopen() reads the trusted certificates for all later ones.
    install_opener(None)
    def restore_cert():
        if previous_cert is None:
            os.environ.pop('SSL_CERT_FILE', None)
        else:
            os.environ['SSL_CERT_FILE'] = previous_cert
        install_opener(None)
    stack.callback(restore_cert)
    remote = Hub(stack, root, 'remote', binary)
    remote.owner = hub.owner
    origin = f'https://localhost:{port}'
    remote.env.update(SSL_CERT_FILE=str(cert), GPTADMIN_AUTH_MODE='reader', GPTADMIN_MESH_MODE='legacy',
                      GPTADMIN_NODE_PUBLIC_URL=remote.origin, GPTADMIN_NODE_HEARTBEAT_INTERVAL_S='1',
                      PUBLIC_ORIGIN=origin, MCP_RESOURCE=origin + '/mcp', CTL_TOKEN=hub.owner,
                      GPTADMIN_INSTRUCTION_CONTEXT_REQUIRED='0')
    grant = hub.api('/admin/api/nodes/grant', {'name': remote.target, 'ttl_minutes': 5})
    joined = perform_join(origin, grant['grant'], remote.path / 'node-identity.json',
                          remote.name, [remote.origin], None, None)
    remote.env['GPTADMIN_AUTH_SOURCE_ID'] = joined['writer_id']
    Service.start(remote)
    def remote_online():
        if remote.proc.poll() is not None:
            raise RuntimeError('separate remote Node exited')
        return any(row.get('name') == remote.target and row.get('outbound_ws') and row.get('routing_ready')
                   for row in hub.api('/admin/api/nodes').get('nodes', []))
    try:
        wait('remote Node WebSocket through nginx', remote_online)
    except Exception:
        log = remote.path / 'runtime.log'
        if log.exists():
            lines = log.read_text(errors='replace').splitlines()[-12:]
            print('remote log:', '\n'.join(re.sub(r'[A-Za-z0-9_./+=-]{24,}', '[redacted]', line) for line in lines), flush=True)
        raise
    print('verified: separate remote Node is online via nginx WebSocket', flush=True)
    identity = json.loads((remote.path / 'shellmcp_identity.json').read_text())
    node_key = json.loads((remote.path / 'node-identity.json').read_text())['node_key']
    query = urlencode({k: identity[k] for k in ('server_id', 'fingerprint', 'public_key')})
    req = Request(origin + '/admin/api/nodes/executor/queue/remote/durable-capability?' + query,
                  headers={'Authorization': 'Bearer ' + node_key})
    with urlopen(req, timeout=5) as response:
        assert json.load(response).get('status') == 'awaiting_approval'
    approve_remote_executor(hub.api, remote.target, identity['fingerprint'])
    print('verified: remote executor approved by its enrolled fingerprint', flush=True)
    return origin, remote.target, remote
