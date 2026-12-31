#!/usr/bin/env python3
"""Public protocol acceptance for OAuth/MCP through a state-free SNI gateway."""

import base64
from contextlib import ExitStack
import hashlib
from http.client import HTTPSConnection
import json
import os
from pathlib import Path
import socket
import ssl
import subprocess
import sys
import tempfile
from urllib.parse import parse_qs, urlencode, urlsplit

from topology_fixture import Hub, secret, wait

sys.path.insert(0, str(Path(__file__).resolve().parents[3] / "scripts"))
from live_canary_native import PROTOCOL, exact_stdout, metadata, unexecuted_context


def free_port():
    with socket.socket() as sock:
        sock.bind(("127.0.0.1", 0))
        return sock.getsockname()[1]


class Gateway:
    def __init__(self, stack, binary, root, number, nodes):
        self.binary = binary
        self.path = root / f"gateway-{number}"
        self.path.mkdir()
        self.port = free_port()
        self.cfg = json.dumps({
            "listen": f"127.0.0.1:{self.port}", "max_streams": 16, "stream_timeout": "30s",
            "routes": [{"server_name": node.hostname, "executor": urlsplit(node.origin).netloc}
                       for node in nodes],
        })
        stack.callback(self.stop)
        self.log = stack.enter_context((root / f"gateway-{number}.log").open("ab"))
        self.proc = None

    def start(self):
        assert self.proc is None
        self.proc = subprocess.Popen([self.binary, "executor-relay"], cwd=self.path,
                                     env={"BEZHANDS_EXECUTOR_RELAYS": self.cfg, "HOME": str(self.path)},
                                     stdout=self.log, stderr=self.log)
        def ready():
            assert self.proc.poll() is None, ("executor-relay exited", self.proc.returncode)
            try:
                socket.create_connection(("127.0.0.1", self.port), timeout=1).close()
            except OSError:
                return False
            return True

        wait("stateless executor-relay listener", ready)

    def stop(self):
        if self.proc is not None:
            self.proc.terminate()
            try:
                assert self.proc.wait(timeout=8) == 0, "executor-relay did not exit cleanly"
            except subprocess.TimeoutExpired:
                self.proc.kill()
                self.proc.wait()
                raise
            finally:
                self.proc = None
        assert not list(self.path.iterdir()), "gateway created local authority state"


class Origin(Hub):
    def __init__(self, stack, root, name, binary, cert, key, hostname):
        super().__init__(stack, root, name, binary)
        self.hostname = hostname
        self.issuer = f"https://{hostname}"
        self.callback = self.issuer + "/connect/callback"
        self.tls = ssl.create_default_context(cafile=str(cert))
        self.password = secret()
        self.env.update(GPTADMIN_ORIGIN_TLS_HOSTS=hostname, GPTADMIN_ORIGIN_TLS_CERT=str(cert),
                        GPTADMIN_ORIGIN_TLS_KEY=str(key), PUBLIC_ORIGIN=self.issuer,
                        MCP_RESOURCE=self.issuer, ADMIN_PASSWORD=self.password,
                        GPTADMIN_AUTH_MODE="writer", GPTADMIN_MESH_MODE="off")
        self.clients = {}
        self.profile_version = None

    def prepare_clients(self, count):
        for _ in range(count):
            self.clients["gateway-client-" + secret()] = {
                "role": "client", "redirect_uris": [self.callback], "created_at": 1,
            }
        (self.path / "oauth_clients_state.json").write_text(json.dumps({"clients": self.clients}))

    def http(self, port, path, *, token=None, body=None, form=None, method=None, extra=None):
        headers = {"Accept": "application/json", "Content-Type": "application/json"}
        headers.update(extra or {})
        if token:
            headers["Authorization"] = "Bearer " + token
        if form is not None:
            body = urlencode(form)
            headers["Content-Type"] = "application/x-www-form-urlencoded"
        elif body is not None:
            body = json.dumps(body)
        with ExitStack() as stack:
            conn = HTTPSConnection(self.hostname, timeout=12, context=self.tls)
            stack.callback(conn.close)
            # Dial the chosen gateway, but preserve the normal URL host, TLS
            # identity verification and SNI. No proxy trust or TLS termination.
            conn._create_connection = lambda _addr, timeout, source: socket.create_connection(
                ("127.0.0.1", port), timeout, source)
            conn.request(method or ("POST" if body is not None else "GET"), path, body, headers)
            with conn.getresponse() as res:
                raw = res.read()
                return res.status, (json.loads(raw) if raw and res.status != 302 and
                                    "application/json" in res.getheader("Content-Type", "") else {}), res.headers

    def admin(self, port, path, **kwargs):
        status, data, _ = self.http(port, "/admin/api/" + path, token=self.owner, **kwargs)
        assert status == 200, (self.name, path.split("/")[0], status)
        return data

    def connect(self, port, client):
        profile = {"id": "executor-application", "name": "Executor application",
                   "instruction_set_id": "default", "access_mode": "full", "approval_mode": "unrestricted",
                   "allowed_targets": [self.target], "allowed_tools": ["*"]}
        if self.profile_version is None:
            self.admin(port, "access-profiles/" + profile["id"], method="PUT", body=profile,
                       extra={"If-Match": "*"})
            self.profile_version = self.admin(port, "access-profiles/" + profile["id"])["version"]
        self.admin(port, "client-bindings/" + client, method="PUT",
                   body={"profile_id": profile["id"], "profile_version": self.profile_version,
                         "binding_revision": 0, "confirm": True})
        verifier = secret() + secret()
        challenge = base64.urlsafe_b64encode(hashlib.sha256(verifier.encode()).digest()).decode().rstrip("=")
        fields = {"client_id": client, "redirect_uri": self.callback, "resource": self.issuer}
        status, _, headers = self.http(port, "/oauth/authorize", form={
            **fields, "response_type": "code", "scope": "gptadmin.read gptadmin.exec offline_access",
            "state": secret(), "code_challenge": challenge, "code_challenge_method": "S256",
            "password": self.password,
        })
        assert status == 302, ("authorize", self.name, status)
        code = parse_qs(urlsplit(headers["Location"]).query)["code"][0]
        status, data, _ = self.http(port, "/oauth/token", form={
            **fields, "grant_type": "authorization_code", "code": code, "code_verifier": verifier,
        })
        assert status == 200 and data.get("access_token"), ("token", self.name, status)
        return data["access_token"]

    def execute(self, port, token, marker):
        command = {"argv": ["/bin/sh", "-c", 'printf x >> "$1"; cat "$1"', "fixture", str(marker)],
                   "timeout": 5}
        options = {"idempotency_key": marker.name}
        code = ("return await mcp.tasks.start(" + json.dumps(self.target) + ", 'shell_exec', "
                + json.dumps(command) + ", " + json.dumps(options) + ");")
        serial = 0

        def rpc(method, params, context=""):
            nonlocal serial
            serial += 1
            status, data, _ = self.http(port, "/mcp", token=token, body={
                "jsonrpc": "2.0", "id": serial, "method": method,
                "params": {**params, "_meta": metadata(context)},
            }, extra={"MCP-Protocol-Version": PROTOCOL, "Mcp-Method": method,
                      "Mcp-Name": params.get("name") or params.get("taskId", "")})
            if status != 200:
                return status, {}
            result = data.get("result")
            assert isinstance(result, dict), ("MCP result", method, self.name)
            return status, result.get("structuredContent", result)

        params = {"name": "exec", "arguments": {"code": code}}
        status, reply = rpc("tools/call", params)
        if status != 200:
            assert not marker.exists(), "denied call produced an effect"
            return status
        if context := unexecuted_context({"structuredContent": reply}):
            status, reply = rpc("tools/call", params, context)
        assert status == 200 and reply.get("status") == "completed", ("start", self.name, reply.get("status"))
        identity = reply["result"]["taskId"]

        def finished():
            status, result = rpc("tasks/get", {"taskId": identity})
            assert status == 200 and result.get("taskId") == identity
            if result.get("status") == "working":
                return False
            assert result.get("status") == "completed" and exact_stdout(result) == "x"
            return True

        wait("addressed MCP completion", finished)
        assert marker.read_text() == "x", "command did not execute exactly once on the addressed node"
        return status


def addresses(root, names):
    for name in names:
        hostname = name + ".test"
        cert, key = root / (name + ".crt"), root / (name + ".key")
        subprocess.run(["openssl", "req", "-x509", "-newkey", "ec",
                        "-pkeyopt", "ec_paramgen_curve:prime256v1", "-nodes", "-days", "1",
                        "-subj", "/CN=" + hostname, "-addext", "subjectAltName=DNS:" + hostname,
                        "-keyout", key, "-out", cert], check=True, stdout=subprocess.DEVNULL,
                       stderr=subprocess.DEVNULL, timeout=5)
        yield cert, key, hostname


def exercise(binary, previous, size):
    with tempfile.TemporaryDirectory(prefix="executor-oauth-") as tmp, ExitStack() as stack:
        root = Path(tmp)
        names = [f"executor-{i}" for i in range(size)]
        identities = list(addresses(root, names))
        nodes = [Origin(stack, root, name, binary, *identity) for name, identity in zip(names, identities)]
        for node in nodes:
            node.prepare_clients(size * size + 1)
        gateways = [Gateway(stack, binary, root, i, nodes) for i in range(size)]
        for gateway in gateways:
            gateway.start()

        if previous:
            # Exercise actual mixed binaries. The prior installation uses its
            # own state and independent addresses; its listener is stopped
            # before the successor takes the executor's public origin.
            old = [Origin(stack, root, "previous-" + name, previous, *identity)
                   for name, identity in zip(names, identities)]
            for node in old:
                node.prepare_clients(1)
                node.start()
            converted = []
            for node, former in zip(nodes, old):
                prior_port = urlsplit(former.origin).port
                prior_client = next(iter(former.clients))
                bearer = former.connect(prior_port, prior_client)
                assert former.execute(prior_port, bearer, former.path / "before") == 200
                former.stop()
                node.start()
                assert node.execute(gateways[0].port, bearer, node.path / "former-credential") == 401
                for other, credential in converted:
                    marker = other.path / ("during-" + node.name)
                    assert other.execute(gateways[0].port, credential, marker) == 200
                client = next(iter(node.clients))
                credential = node.connect(gateways[0].port, client)
                assert node.execute(gateways[0].port, credential, node.path / "after") == 200
                converted.append((node, credential))
        else:
            for node in nodes:
                node.start()

        cases = 0
        available_clients = {node: iter(list(node.clients)[1:]) for node in nodes}
        for a in range(size):
            for b in range(a + 1, size):
                down = {a, b}
                for i in down:
                    gateways[i].stop()
                    nodes[i].stop()
                live = [gateway for i, gateway in enumerate(gateways) if i not in down]
                for i, node in enumerate(nodes):
                    if i in down:
                        continue
                    for hop in live:
                        client = next(available_clients[node])
                        credential = node.connect(hop.port, client)
                        assert node.execute(hop.port, credential, node.path / f"effect-{cases}") == 200
                        node.admin(hop.port, "clients/" + client, method="DELETE",
                                   body={"request_key": "revoke-" + client, "confirm": True})
                        for observer in live:
                            marker = node.path / f"denied-{cases}-{observer.port}"
                            assert node.execute(observer.port, credential, marker) == 401
                        cases += 1
                for i in down:
                    nodes[i].start()
                    gateways[i].start()
        print(f"{size} nodes, {cases} OAuth/MCP execution and revocation paths through live gateways")


if __name__ == "__main__":
    os.umask(0o077)
    assert len(sys.argv) in (2, 3), "usage: executor_oauth_relay.py NODE [PREVIOUS_NODE]"
    candidate = Path(sys.argv[1]).resolve(strict=True)
    predecessor = Path(sys.argv[2]).resolve(strict=True) if len(sys.argv) == 3 else None
    for topology in (3, 4):
        exercise(candidate, predecessor, topology)
