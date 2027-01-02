"""The isolated Full admission fixtures must not reuse a previous Node's TLS trust."""
import contextlib
import http.server
import json
import os
from pathlib import Path
import ssl
import sys
import tempfile
import threading
import unittest
from unittest import mock
import urllib.error
import urllib.request

NODE_TESTS = Path(__file__).resolve().parent / "e2e" / "node"
with mock.patch.object(sys, "path", [str(NODE_TESTS), *sys.path]):
    from full_admission import http as fixture_http
    from native_full_request import issue_local_cert


@contextlib.contextmanager
def local_https(root):
    root.mkdir()
    cert, key = root / "tls.crt", root / "tls.key"
    issue_local_cert(cert, key)

    class Health(http.server.BaseHTTPRequestHandler):
        def log_message(self, *_):
            pass

        def do_GET(self):
            assert self.path == "/healthz"
            payload = json.dumps({"ok": True}).encode()
            self.send_response(200)
            self.send_header("Content-Length", str(len(payload)))
            self.end_headers()
            self.wfile.write(payload)

    with http.server.HTTPServer(("127.0.0.1", 0), Health) as server:
        context = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
        context.load_cert_chain(cert, key)
        server.socket = context.wrap_socket(server.socket, server_side=True)
        worker = threading.Thread(target=server.serve_forever)
        worker.start()
        try:
            yield f"https://127.0.0.1:{server.server_port}", cert
        finally:
            server.shutdown()
            worker.join(timeout=5)


class FullAdmissionFixtureTLS(unittest.TestCase):
    def assert_rejects_ca(self, origin):
        with self.assertRaises(urllib.error.URLError) as refusal:
            fixture_http(origin, "/healthz")
        self.assertIsInstance(refusal.exception.reason, ssl.SSLCertVerificationError)

    def test_each_fresh_fixture_trusts_only_its_current_certificate(self):
        with tempfile.TemporaryDirectory(prefix="full-admission-tls-") as directory, \
                mock.patch.object(urllib.request, "_opener", None), \
                mock.patch.dict(os.environ, {"NO_PROXY": "*"}):
            root = Path(directory)
            with local_https(root / "first") as (first_origin, first_cert), \
                    local_https(root / "second") as (second_origin, second_cert):
                os.environ["SSL_CERT_FILE"] = str(first_cert)
                self.assertEqual(fixture_http(first_origin, "/healthz"), (200, {"ok": True}))
                self.assert_rejects_ca(second_origin)
                os.environ["SSL_CERT_FILE"] = str(second_cert)
                self.assertEqual(fixture_http(second_origin, "/healthz"), (200, {"ok": True}))
                self.assert_rejects_ca(first_origin)


if __name__ == "__main__":
    unittest.main()
