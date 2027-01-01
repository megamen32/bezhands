"""Black-box check for the native Full request; run with the bezhands executable."""
import http.server
import json
import os
from pathlib import Path
import re
import ssl
import subprocess
import sys
import tempfile
import threading


def run_join(binary, home, origin, cert, name="native-full"):
    config = home / "config"
    env = dict(os.environ, HOME=str(home), GPTADMIN_USER_HOME=str(home), NO_PROXY="*",
               GPTADMIN_INSTALL_MODE="user", GPTADMIN_HOME=str(home / "install"),
               GPTADMIN_CONFIG_DIR=str(config), GPTADMIN_CLI_PATH=str(home / "bezhands"),
               GPTADMIN_LOG_DIR=str(home / "logs"), SSL_CERT_FILE=str(cert))
    proc = subprocess.run([binary, "setup", "--join", "--silent",
                           "--hub-url", origin, "--name", name],
                          text=True, capture_output=True, env=env, timeout=20)
    assert not (home / "install").exists() and not (home / "bezhands").exists(), "request installed a Server"
    assert not (config / "gptadmin.env").exists(), "request configured a Server"
    return proc


def receipt(result, status):
    assert result.returncode == 0, ("native request failed", result.stderr)
    data = json.loads(result.stdout)
    assert data["status"] == status
    assert re.fullmatch(r"[a-f0-9]{32}", data["request_id"])
    assert re.fullmatch(r"[a-f0-9]{64}", data["fingerprint"])
    return data["request_id"], data["fingerprint"]


def issue_local_cert(cert, key):
    subprocess.run(["openssl", "req", "-x509", "-newkey", "rsa:2048", "-nodes", "-days", "1",
                    "-subj", "/CN=127.0.0.1", "-addext", "subjectAltName=IP:127.0.0.1",
                    "-keyout", key, "-out", cert], check=True,
                   stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)


def exercise(binary, root):
    cert, key = root / "cert.pem", root / "key.pem"
    issue_local_cert(cert, key)
    requests = []

    class Inbox(http.server.BaseHTTPRequestHandler):
        def log_message(self, *_):
            pass

        def do_POST(self):
            body = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
            requests.append((self.path, self.headers.get("Authorization"), body))
            # The request was recorded but the first acknowledgement was lost.
            if len(requests) == 1:
                self.send_error(503)
                return
            data = json.dumps(dict(status="pending", request_id=body["node_id"],
                                   fingerprint=body["ordered_node_id"],
                                   ordered_domain_pubkey="1" * 64)).encode()
            self.send_response(200)
            self.send_header("Content-Length", str(len(data)))
            self.end_headers()
            self.wfile.write(data)

    with http.server.HTTPServer(("127.0.0.1", 0), Inbox) as inbox:
        tls = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
        tls.load_cert_chain(cert, key)
        inbox.socket = tls.wrap_socket(inbox.socket, server_side=True)
        origin = f"https://127.0.0.1:{inbox.server_port}"
        server = threading.Thread(target=inbox.serve_forever)
        server.start()
        try:
            first = run_join(binary, root, origin, cert)
            assert len(requests) == 1, ("native setup never sent the enrollment POST", first.stderr)
            assert first.returncode != 0 and "HTTP 503" in first.stderr
            retry = run_join(binary, root, origin, cert)
            request_id, fingerprint = receipt(retry, "pending")
            assert len(requests) == 2 and requests[0] == requests[1], "retry changed operation identity"
            path, auth, payload = requests[1]
            assert path == "/admin/api/nodes/full-admission" and auth is None
            assert (payload["name"], payload["ordered_role"], payload["node_id"], payload["ordered_node_id"]) == (
                "shell:native-full", "candidate", request_id, fingerprint)
            assert re.fullmatch(r"[a-f0-9]{64}", payload["node_key"])
            assert payload["node_key"] not in retry.stdout + retry.stderr
            changed = run_join(binary, root, origin, cert, "different")
            assert changed.returncode != 0 and len(requests) == 2, "retry rebound a staged identity"
            cleartext = run_join(binary, root, origin.replace("https:", "http:"), cert)
            assert cleartext.returncode != 0 and len(requests) == 2, "request accepted HTTP"
        finally:
            inbox.shutdown()
            server.join()
    print("Native Full request: HTTPS pending receipt, exact retry after HTTP 503, no Server installation")


if __name__ == "__main__":
    with tempfile.TemporaryDirectory(prefix="native-full-request-") as work:
        exercise(str(Path(sys.argv[1]).resolve()), Path(work))
