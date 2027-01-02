"""Full admission through the packaged node manager and native MCP on an isolated Node."""
import json
import os
from pathlib import Path
import secrets
import socket
import ssl
import subprocess as sp
import sys
import tempfile
import time
import urllib.error
import urllib.request


REPO = Path(__file__).resolve().parents[3]
sys.path.insert(0, str(REPO / "scripts"))
from live_canary_native import CanaryFailure, native_rpc
from native_full_request import issue_local_cert, receipt, run_join


def http(origin, path, token=None, body=None, method=None, *, match=None):
    headers = {"Content-Type": "application/json"}
    if match is not None:
        headers["If-Match"] = match
    if token:
        headers["Authorization"] = "Bearer " + token
    req = urllib.request.Request(origin + path, json.dumps(body).encode() if body is not None else None,
                                 headers, method=method)
    try:
        with urllib.request.urlopen(req, timeout=5, context=ssl.create_default_context(cafile=os.environ["SSL_CERT_FILE"])) as response:
            return response.status, json.load(response)
    except urllib.error.HTTPError as response:
        return response.status, json.load(response)


def assert_admitted_receipt(joined, native_id, native_fingerprint):
    assert joined["ok"] is True and joined["command"] == "join"
    assert (joined["status"], joined["request_id"]) == ("admitted", native_id)
    membership = joined["membership"]
    assert (membership["status"], membership["request_id"], membership["fingerprint"]) == (
        "admitted", native_id, native_fingerprint)


def wait_ordered_health(origin, members, writable):
    """Prove the fixture's writer state, rather than treating every 503 as quorum loss."""
    deadline = time.monotonic() + 10
    observed = {}
    while time.monotonic() < deadline:
        status, body = http(origin, "/healthz")
        ordered = body.get("ordered", {})
        observed = {key: ordered.get(key) for key in
                    ("roster_members", "write_majority", "writable", "write_error")}
        if status == 200 and observed["roster_members"] == members and observed["writable"] is writable:
            if writable or (observed["write_majority"] == members // 2 + 1 and
                            observed["write_error"] in ("ordered majority unavailable", "ordered majority timed out")):
                return
        time.sleep(.2)
    raise AssertionError(("ordered fixture writer/quorum state", members, writable, observed))


def exercise(root, origin, ctl, env, bezhands, cert, tools, *, native_only=False):
    def issue(role, label, **extra):
        status, reply = http(origin, "/admin/api/mcp/issue-token", ctl,
                             {"client_id": "stand-" + label, "role": role, "ttl_days": 1, **extra})
        assert status == 200 and reply.get("access_token"), ("issue", label, status)
        return reply["access_token"], reply["token_id"]

    owner, _ = issue("owner", "owner")
    client, _ = issue("client", "client")
    profile_id = "stand-restricted"
    status, _ = http(origin, "/admin/api/access-profiles/" + profile_id, ctl, {
        "access_mode": "full", "approval_mode": "unrestricted",
        "allowed_targets": ["hub"], "allowed_tools": ["full_admission"],
    }, method="PUT", match="*")
    assert status == 200, ("create restricted profile", status)
    limited, _ = issue("owner", "restricted", profile_id=profile_id)
    revoked, token_id = issue("owner", "revoked")
    status, _ = http(origin, "/admin/api/clients/" + token_id, ctl, method="DELETE")
    assert status == 200, ("revoke owner credential", status)

    def rpc(method, params=None, bearer=owner):
        return native_rpc(origin + "/mcp", bearer, method, params or {}, 1)

    def call(action, *, bearer=owner, **args):
        return rpc("tools/call", {"name": "full_admission", "arguments": {"action": action, **args}},
                   bearer)["structuredContent"]

    def denied(bearer, **args):
        try:
            assert call("approve", bearer=bearer, **args)["status"] == "failed"
        except CanaryFailure as exc:
            assert str(exc) in ("native MCP RPC failure -32003", "native MCP HTTP 401", "native MCP HTTP 403")

    def join(name, invite=None, *, identity_dir=None):
        cmd = [sys.executable, str(REPO / "cli.py"), "full", "join",
               "--request-admission", "--name", name, "--url", origin, "--endpoint", "http://127.0.0.1:19000",
               "--identity-file", str(root / (identity_dir or name) / "identity.json")]
        if invite:
            cmd += ["--invitation-stdin"]
        proc = sp.run(cmd, input=invite, text=True, capture_output=True, env=env, timeout=25)
        assert not invite or invite not in proc.stderr, "invitation leaked to stderr"
        return proc

    def composition():
        page = call("list")
        if "next_call" not in page:
            return page
        next_call = page["next_call"]
        assert next_call["name"] == "expand", "composition recovery is a read"
        expanded = rpc("tools/call", next_call)["structuredContent"]
        assert "data" in expanded, "composition did not fit the recovery page"
        return expanded["data"]


    def native_admission(after):
        native_home = root / "native"
        native_id, native_fingerprint = receipt(run_join(bezhands, native_home, origin, cert), "pending")
        native_pending = composition()
        matches = [row for row in native_pending["requests"] if row["request_id"] == native_id]
        assert len(matches) == 1 and matches[0]["status"] == "pending"
        assert (matches[0]["name"], matches[0]["fingerprint"]) == ("shell:native-full", native_fingerprint)
        assert native_pending["candidates"] == after["candidates"], "pending request joined without owner"
        seed = native_home / "config" / "full-admission" / "ordered-mesh" / "node.key"
        roster_key = sp.run([tools / "mesh-roster", "keygen", "--key", seed],
                            check=True, capture_output=True, text=True, timeout=5).stdout.strip()
        assert roster_key == native_fingerprint, "staged identity is not usable by the packaged roster tool"
        for bearer in (client, limited, revoked):
            denied(bearer, request_id=native_id, fingerprint=native_fingerprint)
        assert call("approve", request_id=secrets.token_hex(16), fingerprint=native_fingerprint)["status"] == "failed"
        assert call("approve", request_id=native_id, fingerprint=secrets.token_hex(32))["status"] == "failed"
        assert call("approve", request_id=native_id, fingerprint=native_fingerprint)["status"] == "approved"
        assert call("approve", request_id=native_id, fingerprint=native_fingerprint)["status"] == "failed"
        assert receipt(run_join(bezhands, native_home, origin, cert), "approved") == (native_id, native_fingerprint)
        assert composition()["candidates"] == after["candidates"], "request command joined or changed the roster"
        native_admitted = join("native-full", identity_dir="native/config/full-admission")
        assert native_admitted.returncode == 0, native_admitted.stderr
        joined = json.loads(native_admitted.stdout)
        assert joined["name"] == "native-full"
        assert_admitted_receipt(joined, native_id, native_fingerprint)
        final = composition()
        assert final["candidates"][:-1] == after["candidates"]
        assert final["candidates"][-1]["fingerprint"] == native_fingerprint
        assert final["roster"]["serial"] == after["roster"]["serial"] + 1
        print("Full admission: native HTTPS request visible to owner; pending identity, single approval, candidate last")


    if native_only:
        after = composition()
        assert len(after["candidates"]) == 1, "native success needs a fresh one-member roster"
        wait_ordered_health(origin, 1, True)
        native_admission(after)
        return

    first = join("new-full")
    assert first.returncode == 0, ("installer request did not open a pending admission", first.stderr.strip())
    pending = json.loads(first.stdout)
    assert pending["status"] == "pending"
    request_id = pending["request_id"]
    fingerprint = pending["fingerprint"]
    assert request_id and len(fingerprint) == 64
    advertised = rpc("tools/list")["tools"]
    assert "full_admission" in {tool["name"] for tool in advertised}, "owner discovery"

    before = composition()
    row, = [item for item in before["requests"] if item["request_id"] == request_id]
    assert (row["request_id"], row["name"], row["fingerprint"], row["role"], row["position"], row["status"]) == (
        request_id, "shell:new-full", fingerprint, "candidate", "last", "pending")
    assert before["leader"] and before["roster"]["serial"] and before["roster"]["fresh"]
    assert len(before["candidates"]) >= 1
    for bearer in (client, limited, revoked):
        denied(bearer, request_id=request_id, fingerprint=fingerprint)
    assert call("approve", request_id=secrets.token_hex(16), fingerprint=fingerprint)["status"] == "failed"
    assert call("approve", request_id=request_id, fingerprint=secrets.token_hex(32))["status"] == "failed"
    assert call("approve", request_id=request_id, fingerprint=fingerprint)["status"] == "approved"
    assert call("approve", request_id=request_id, fingerprint=fingerprint)["status"] == "failed"

    for name, ttl in (("revoked", 120), ("expired", 1)):
        invitation = call("invite", name="shell:" + name, ttl_seconds=ttl, operation_key=secrets.token_hex(16))
        assert invitation["status"] == "invited"
        if name == "revoked":
            assert call("revoke", request_id=invitation["request_id"])["status"] == "revoked"
        else:
            while time.time() < invitation["expires_at"] + 1:
                time.sleep(.05)
        refused = join(name, invite=invitation["invitation_url"])
        assert refused.returncode != 0 and "HTTP 403" in refused.stderr, name

    invitation = call("invite", name="shell:invited", ttl_seconds=120, operation_key=secrets.token_hex(16))
    assert invitation["status"] == "invited"
    link = invitation["invitation_url"]
    wrong_name = join("not-invited", invite=link)
    assert wrong_name.returncode != 0 and "HTTP 403" in wrong_name.stderr, "invitation name"
    invited = join("invited", invite=link)
    assert invited.returncode == 0, ("preapproved install join", invited.stderr.strip())
    assert json.loads(invited.stdout)["status"] == "admitted"
    reused = join("invited", invite=link, identity_dir="invitation-replay")
    assert reused.returncode != 0 and "HTTP 403" in reused.stderr, "invitation reuse"

    before = composition()
    admitted = join("new-full")
    assert admitted.returncode == 0, ("approved install join", admitted.stderr.strip())
    assert json.loads(admitted.stdout)["status"] == "admitted"
    replay = join("new-full")
    assert replay.returncode != 0 and "HTTP 403" in replay.stderr, "redemption replay"
    assert (root / "new-full" / "ordered-invitation.json").is_file()
    after = composition()
    assert after["candidates"][:-1] == before["candidates"]
    assert after["candidates"][-1]["fingerprint"] == fingerprint
    assert after["candidates"][-1]["priority"] > max(x["priority"] for x in before["candidates"])
    assert after["roster"]["serial"] == before["roster"]["serial"] + 1

    # The invited and approved off-line fixture candidates are still signed
    # members. With three members but just one running Node, another write
    # must be refused. Prove the exact majority state instead of accepting an
    # arbitrary HTTP 503 or weakening ordered writer authorization.
    members = len(after["candidates"])
    assert members >= 3, ("expected signed candidates", members)
    wait_ordered_health(origin, members, False)
    refused = run_join(bezhands, root / "no-majority", origin, cert, name="no-majority")
    assert refused.returncode != 0 and "HTTP 503" in refused.stderr, "admission without the majority"
    unchanged = composition()
    assert unchanged["candidates"] == after["candidates"]
    assert unchanged["roster"]["serial"] == after["roster"]["serial"]
    assert all(row["name"] != "shell:no-majority" for row in unchanged["requests"])
    print("Full admission: owner only, single approval, candidate last, one-use invitation; replay/revoked/expired/wrong identity and no majority refused")


def run_fixture(node, tools, *, native_only):
    with tempfile.TemporaryDirectory(prefix="full-admission-") as work:
        root = Path(work)
        cert, key = root / "tls.crt", root / "tls.key"
        issue_local_cert(cert, key)
        with socket.socket() as sock:
            sock.bind(("127.0.0.1", 0))
            port = sock.getsockname()[1]
        origin = f"https://127.0.0.1:{port}"
        node_root = root / "hub"
        node_root.mkdir()
        ctl = secrets.token_hex(32)
        env = dict(PATH=str(tools) + ":" + os.environ["PATH"], HOME=str(root), NO_PROXY="*",
                   GPTADMIN_INSTALL_MODE="user",
                   SSL_CERT_FILE=str(cert), GPTADMIN_ROOT=str(node_root), GPTADMIN_CONFIG_DIR=str(node_root),
                   GPTADMIN_ENV_FILE=str(root / "absent"), GPTADMIN_MESH_MODE="ordered",
                   GPTADMIN_MESH_ROSTER_BIN=str(tools / "mesh-roster"), GPTADMIN_MESHD_BIN=str(tools / "meshd"),
                   GPTADMIN_HUB_HOST="127.0.0.1", GPTADMIN_HUB_PORT=str(port), SHELL_NAME="original",
                   GPTADMIN_ORIGIN_TLS_HOSTS="127.0.0.1", GPTADMIN_ORIGIN_TLS_KEY=str(key),
                   GPTADMIN_ORIGIN_TLS_CERT=str(cert), PUBLIC_ORIGIN=origin, MCP_RESOURCE=origin + "/mcp",
                   CTL_TOKEN=ctl, SHELL_TOKEN=secrets.token_hex(24), OAUTH_CLIENT_SECRET=ctl,
                   GPTADMIN_INSTRUCTION_CONTEXT_REQUIRED="0", SHELLMCP_SELF_REPAIR_DISABLE="1")
        os.environ["SSL_CERT_FILE"] = str(cert)
        os.environ["NO_PROXY"] = "*"
        with (root / "node.log").open("w+") as log, sp.Popen([node], env=env, cwd=root,
                                                             stdout=log, stderr=log) as proc:
            try:
                for _ in range(120):
                    if proc.poll() is not None:
                        raise AssertionError("isolated Node exited before readiness")
                    try:
                        status, _ = http(origin, "/healthz")
                        if status == 200:
                            break
                    except (OSError, ValueError):
                        pass
                    time.sleep(.25)
                else:
                    raise AssertionError("HTTPS Node did not become ready")
                exercise(root, origin, ctl, env, node.with_name("bezhands"), cert, tools, native_only=native_only)
            finally:
                proc.terminate()
                try:
                    proc.wait(timeout=10)
                except sp.TimeoutExpired:
                    proc.kill()
                    proc.wait()


def main():
    node, tools = map(lambda value: Path(value).resolve(), sys.argv[1:3])
    run_fixture(node, tools, native_only=False)
    run_fixture(node, tools, native_only=True)


if __name__ == "__main__":
    main()
