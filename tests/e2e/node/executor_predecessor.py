"""Loopback-only signed 1280 ordered topology for executor cutover acceptance."""

import json
import socket
import subprocess
import time

from topology_fixture import secret, wait


def start_ordered_1280(stack, root, nodes, binary, owner):
    roster = binary.with_name("mesh-roster")
    meshd = binary.with_name("meshd")

    def make_key(path):
        subprocess.run([roster, "keygen", "--key", path], check=True,
                       stdout=subprocess.DEVNULL, timeout=5)
        return path.with_suffix(".key.pub").read_text().strip()

    domain_key = root / "legacy.key"
    domain = make_key(domain_key)
    sockets = []
    try:
        for _ in nodes:
            sock = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
            sockets.append(sock)
            sock.bind(("127.0.0.1", 0))
        cohort = [dict(name=node.name, node_id=make_key(node.path / "node.key"),
                       priority=i, roles=["candidate"], addrs_hint=[
                           f"127.0.0.1:{sock.getsockname()[1]}"])
                  for i, (node, sock) in enumerate(zip(nodes, sockets))]
    finally:
        for sock in sockets:
            sock.close()

    now = int(time.time())
    draft, signed = root / "legacy-draft", root / "legacy-roster"
    draft.write_text(json.dumps(dict(domain_id="qa-legacy", format="mesh-roster/2",
                                     serial=1, issued_at=now, expires_at=now + 3600,
                                     max_staleness=3600, revoked_nodes=[], nodes=cohort, relays=[])))
    signed.write_bytes(subprocess.check_output([roster, "sign", draft, "--key", domain_key], timeout=5))

    writer = nodes[0]
    shared_signer = secret()
    for i, (node, member) in enumerate(zip(nodes, cohort)):
        control = node.path / "control.sock"
        config = node.path / "meshd.toml"
        settings = dict(socket_path=str(node.path / "mesh.sock"), roster_file=str(signed),
                        domain_pubkey=domain, roster_cache=str(node.path / "cache"),
                        key_path=str(node.path / "node.key"), status_file=str(node.path / "status"),
                        bind_addr=member["addrs_hint"][0], use_n0_public_relays=False, load_interval_secs=1)
        config.write_text("\n".join(f"{key} = {json.dumps(value)}" for key, value in settings.items())
                          + f"\n[services]\ngptadmin-control = {json.dumps(str(control))}\n")
        (node.path / "ordered.json").write_text(json.dumps(dict(
            node_id=member["node_id"], status_file=settings["status_file"],
            observer_config=str(config), mesh_socket=settings["socket_path"], service_socket=str(control))))
        node.owner = owner
        node.env.update(GPTADMIN_MESH_MODE="ordered", CTL_TOKEN=owner,
                        OAUTH_CLIENT_SECRET=shared_signer, GPTADMIN_MESHD_BIN=str(meshd),
                        GPTADMIN_MESH_ROSTER_BIN=str(roster))
        if i:
            identity = json.loads((writer.path / "shellmcp_identity.json").read_text())
            node.env.update(GPTADMIN_AUTH_MODE="reader", GPTADMIN_AUTH_SOURCE_ID=identity["server_id"])
        node.start(wait_for_registry=False)
        def identity_ready():
            if node.proc.poll() is not None:
                raise AssertionError(("1280 Node exited before identity", node.name,
                                      (node.path / "runtime.log").read_text()[-1500:]))
            return (node.path / "shellmcp_identity.json").exists()
        wait("1280 embedded identity", identity_ready)

    for node in nodes:
        def clustered():
            try:
                status, health, _ = node.http(node.port, "/healthz")
            except ConnectionRefusedError:
                return False
            return (status == 200 and health.get("mesh_mode") == "ordered"
                    and health.get("writer_id") == cohort[0]["node_id"]
                    and health.get("ordered", {}).get("write_majority") == len(nodes) // 2 + 1
                    and (node is not writer or health.get("role") == "writer"))
        wait("signed 1280 ordered cohort and writable leader", clustered)
