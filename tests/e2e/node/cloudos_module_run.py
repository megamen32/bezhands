#!/usr/bin/env python3
"""Cloud OS over real Node HTTP, with a local HTTPS release server (no GitHub dependency)."""
from contextlib import ExitStack
from hashlib import sha256
from http.cookiejar import CookieJar
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
import io
import json
from pathlib import Path
import secrets
import ssl
import subprocess
import sys
import tempfile
from threading import Thread
from urllib.error import HTTPError
from urllib.parse import urlencode
from urllib.request import HTTPCookieProcessor, Request, build_opener
from zipfile import ZIP_DEFLATED, ZipFile

from topology_fixture import Hub

MODULE = "/admin/api/modules/cloudos"
ASSET = "cloudos-ui.zip"
DESK = "/cloudos/"


def archive(version, invalid=False):
    payload = io.BytesIO()
    with ZipFile(payload, "w", ZIP_DEFLATED) as out:
        out.writestr("index.html", f"<title>Cloud OS {version}</title>")
        out.writestr(f"assets/{version}.js", f'console.log("{version}")')
        if invalid:
            out.writestr("../outside", "invalid entry")
    return payload.getvalue()


def release_server(stack, root):
    cert, key = root / "cloudos-ca.crt", root / "cloudos-ca.key"
    subprocess.run(["openssl", "req", "-x509", "-newkey", "rsa:2048", "-nodes", "-days", "1",
                    "-subj", "/CN=localhost", "-addext", "subjectAltName=IP:127.0.0.1",
                    "-keyout", str(key), "-out", str(cert)], check=True, capture_output=True)
    state = {"version": "v1.0.0", "mode": "ok", "requests": []}

    class Release(BaseHTTPRequestHandler):
        def do_GET(self):
            state["requests"].append(self.path)
            version = state["version"]
            payload = archive(version, state["mode"] == "invalid")
            if self.path == f"/megamen32/cloudos/releases/download/{version}/{ASSET}":
                if state["mode"] == "tampered":
                    payload = payload[:-1] + bytes([payload[-1] ^ 1])
            elif self.path in ("/repos/megamen32/cloudos/releases/latest",
                              f"/repos/megamen32/cloudos/releases/tags/{version}"):
                payload = json.dumps({"tag_name": version, "assets": [{
                    "name": ASSET, "size": len(payload), "digest": "sha256:" + sha256(payload).hexdigest(),
                }]}).encode()
            else:
                self.send_error(404)
                return
            self.send_response(200)
            self.send_header("Content-Length", str(len(payload)))
            self.end_headers()
            self.wfile.write(payload)

        def log_message(self, *args):
            pass

    server = stack.enter_context(ThreadingHTTPServer(("127.0.0.1", 0), Release))
    tls = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
    tls.load_cert_chain(cert, key)
    server.socket = tls.wrap_socket(server.socket, server_side=True)
    thread = Thread(target=server.serve_forever)
    thread.start()
    stack.callback(thread.join)
    stack.callback(server.shutdown)
    return state, {"GPTADMIN_CLOUDOS_RELEASE_MIRROR": f"https://127.0.0.1:{server.server_port}",
                   "SSL_CERT_FILE": str(cert)}


class Browser:
    def __init__(self, origin, password):
        self.origin = origin
        self.opener = build_opener(HTTPCookieProcessor(CookieJar()))
        self.expect(DESK, 200, b"name=\"password\"")
        self.expect("/admin/login", 503, b"CloudOS UI is not installed", "POST",
                    urlencode({"password": password, "next": DESK}).encode(),
                    {"Content-Type": "application/x-www-form-urlencoded"})

    def expect(self, path, status, marker=b"", method="GET", data=None, headers=None):
        request = Request(self.origin + path, method=method, data=data, headers=headers or {})
        try:
            response = self.opener.open(request, timeout=15)
        except HTTPError as exc:
            response = exc
        with response:
            body = response.read()
            assert response.status == status and marker in body, (method, path, status, response.status, body[:180])
            return body

    def change(self, method, status, release=None, origin=None):
        data = json.dumps(release).encode() if release else None
        return self.expect(MODULE, status, method=method, data=data,
                           headers={"Origin": origin or self.origin, "Content-Type": "application/json"})

    def installed(self, version=None):
        status = json.loads(self.expect(MODULE, 200))
        assert status.get("installed") is (version is not None) and status.get("version") == version, status
        if version:
            self.expect(DESK, 200, f"<title>Cloud OS {version}</title>".encode())
            self.expect(f"{DESK}assets/{version}.js", 200, f'console.log("{version}")'.encode())
        else:
            self.expect(DESK, 503, b"CloudOS UI is not installed")

    def install(self, status=200):
        latest = json.loads(self.expect(MODULE + "?release=latest", 200))
        self.change("PUT", status, latest)
        return latest


def install_and_update(hub, releases):
    browser = Browser(hub.origin, hub.env["ADMIN_PASSWORD"])
    browser.installed()
    assert not releases["requests"], "absent status contacted the release server"
    releases["version"] = "v1.0.0"
    release = browser.install()
    browser.change("PUT", 200, release)  # same pinned bytes; safe retry
    browser.installed("v1.0.0")
    browser.change("DELETE", 403, origin="https://another-origin.invalid")
    releases.update(version="v1.1.0", mode="tampered")
    browser.install(502)
    browser.installed("v1.0.0")
    releases["mode"] = "invalid"
    browser.install(502)
    browser.installed("v1.0.0")
    releases["mode"] = "ok"
    browser.install()
    browser.installed("v1.1.0")
    browser.expect(DESK + "assets/v1.0.0.js", 404)
    return browser


def remove_module(browser, config):
    browser.change("DELETE", 200)
    browser.change("DELETE", 200)
    browser.installed()
    modules = Path(config) / "modules"
    assert not list(modules.glob("cloudos*")), "module files remain after removal"


def main(binary):
    with tempfile.TemporaryDirectory(prefix="cloudos-module-") as tmp, ExitStack() as stack:
        root = Path(tmp)
        releases, env = release_server(stack, root)
        hub = Hub(stack, root, "cloudos-stand", binary)
        old_ui = root / "node-version" / "public" / "cloudos-ui"
        hub.env.update(env, ADMIN_PASSWORD=secrets.token_urlsafe(24), GPTADMIN_MESH_MODE="off",
                       GPTADMIN_PUBLIC_DIR=str(old_ui.parent))
        hub.start()
        browser = install_and_update(hub, releases)
        old_ui.mkdir(parents=True)
        (old_ui / "index.html").write_text("<title>Old Cloud OS must not be used</title>")
        remove_module(browser, hub.path)
        print("Cloud OS HTTP: absent, verified install/update, failed replacement preserved, removed")


if __name__ == "__main__":
    main(Path(sys.argv[1]))
