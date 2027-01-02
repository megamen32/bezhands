"""Check the admission test's receipt oracle against the actual Full manager CLI."""
import copy
import http.server
import json
import os
from pathlib import Path
import ssl
import subprocess
import sys
import tempfile
import threading
import unittest
from unittest import mock

REPO = Path(__file__).resolve().parents[1]
NODE_TESTS = REPO / "tests" / "e2e" / "node"
with mock.patch.object(sys, "path", [str(NODE_TESTS), *sys.path]):
    from full_admission import assert_admitted_receipt
    from native_full_request import issue_local_cert

FINGERPRINT = "a" * 64
DOMAIN_PIN = "b" * 64


class FullAdmissionReceipt(unittest.TestCase):
    def test_manager_admitted_receipt_preserves_identity_at_both_boundaries(self):
        requests = []
        with tempfile.TemporaryDirectory(prefix="full-admission-receipt-") as directory:
            root = Path(directory)
            cert, key = root / "tls.crt", root / "tls.key"
            issue_local_cert(cert, key)
            # Replace only the external roster executable and the remote Hub.
            # The real Full manager performs both authenticated HTTPS calls,
            # persists its staged identity, and emits the real CLI envelope.
            binary = root / "package" / "bin" / "mesh-roster"
            binary.parent.mkdir(parents=True)
            binary.write_text(
                '#!/bin/sh\nset -eu\n[ "$1" = keygen ] && [ "$2" = --key ]\n'
                'umask 077\nprintf fixture-key > "$3"\nprintf "%s\\n" ' + FINGERPRINT + '\n'
            )
            binary.chmod(0o700)

            class Hub(http.server.BaseHTTPRequestHandler):
                def log_message(self, *_):
                    pass

                def do_POST(self):
                    body = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
                    requests.append((self.path, self.headers.get("Authorization"), body))
                    if self.path == "/admin/api/nodes/full-admission":
                        reply = dict(status="approved", request_id=body["node_id"],
                                     fingerprint=body["ordered_node_id"],
                                     ordered_domain_pubkey=DOMAIN_PIN)
                    elif self.path == "/admin/api/nodes/join":
                        reply = dict(writer_id="fixture-writer",
                                     ordered_invitation="fixture-invitation")
                    else:
                        self.send_error(404)
                        return
                    payload = json.dumps(reply).encode()
                    self.send_response(200)
                    self.send_header("Content-Length", str(len(payload)))
                    self.end_headers()
                    self.wfile.write(payload)

            identity = root / "config" / "identity.json"
            with http.server.HTTPServer(("127.0.0.1", 0), Hub) as hub:
                ctx = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
                ctx.load_cert_chain(cert, key)
                hub.socket = ctx.wrap_socket(hub.socket, server_side=True)
                worker = threading.Thread(target=hub.serve_forever)
                worker.start()
                try:
                    origin = f"https://127.0.0.1:{hub.server_port}"
                    result = subprocess.run(
                        [sys.executable, "-B", str(REPO / "scripts" / "gptadmin_node_manage.py"),
                         "join", "--request-admission", "--name", "native-full", "--url", origin,
                         "--endpoint", "http://127.0.0.1:19000", "--identity-file", str(identity)],
                        cwd=root, env={**os.environ, "HOME": str(root), "SSL_CERT_FILE": str(cert),
                                       "NO_PROXY": "*", "PATH": str(binary.parent) + ":" + os.environ["PATH"]},
                        capture_output=True, text=True, timeout=30,
                    )
                finally:
                    hub.shutdown()
                    worker.join(timeout=5)
            self.assertEqual(result.returncode, 0, result.stderr)
            actual = json.loads(result.stdout)
            staged = json.loads(identity.read_text())
            self.assertEqual([path for path, _, _ in requests], [
                "/admin/api/nodes/full-admission", "/admin/api/nodes/join"])
            self.assertIsNone(requests[0][1])
            self.assertTrue(requests[1][1] == "Bearer full:" + staged["node_key"])
            for _, _, body in requests:
                self.assertEqual((body["node_id"], body["ordered_node_id"], body["ordered_role"]),
                                 (staged["node_id"], FINGERPRINT, "candidate"))
            self.assertEqual(requests[1][2]["ordered_domain_pubkey"], DOMAIN_PIN)
            self.assertNotIn(staged["node_key"], result.stdout + result.stderr)

            # This is actual stdout of the manager, not fabricated by the oracle.
            assert_admitted_receipt(actual, staged["node_id"], FINGERPRINT)
            for section, key, wrong in [
                (None, "ok", False), (None, "command", "other"), (None, "status", "pending"),
                (None, "request_id", "wrong"), ("membership", "status", "pending"),
                ("membership", "request_id", "wrong"), ("membership", "fingerprint", "wrong"),
            ]:
                altered = copy.deepcopy(actual)
                target = altered if section is None else altered[section]
                target[key] = wrong
                with self.subTest(section=section, field=key), self.assertRaises((AssertionError, KeyError)):
                    assert_admitted_receipt(altered, staged["node_id"], FINGERPRINT)


if __name__ == "__main__":
    unittest.main()
