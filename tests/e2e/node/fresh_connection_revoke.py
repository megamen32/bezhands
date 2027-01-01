#!/usr/bin/env python3
"""A password-verified owner can disconnect the first OAuth client in the panel."""
import base64
from contextlib import ExitStack
import hashlib
import os
from pathlib import Path
import socket
import subprocess
import sys
import tempfile
from urllib.parse import parse_qs, urlencode, urlsplit
from urllib.request import urlopen

from playwright.sync_api import expect, sync_playwright
from topology_fixture import secret, wait


def check(origin, password, browser):
    owner = browser.new_context()
    page = owner.new_page()
    page.goto(origin + "/admin/login")
    page.locator("input[name=password]").fill(password)
    page.locator("button[type=submit]").click()
    expect(page).not_to_have_url(origin + "/admin/login")
    callback = origin + "/connect/callback"
    page.route(callback + "?*", lambda route: route.fulfill(status=200, body="OAuth callback"))
    client = owner.request.post(origin + "/register", data={
        "client_name": "First connection", "redirect_uris": [callback],
    })
    expect(client).to_be_ok()
    cid = client.json()["client_id"]
    verifier = secret() + secret()
    challenge = base64.urlsafe_b64encode(hashlib.sha256(verifier.encode()).digest()).decode().rstrip("=")
    query = dict(client_id=cid, redirect_uri=callback, response_type="code", resource=origin,
                 state=secret(), scope="gptadmin.read gptadmin.exec offline_access",
                 code_challenge=challenge, code_challenge_method="S256")
    page.goto(origin + "/oauth/authorize?" + urlencode(query))
    page.get_by_role("button", name="Подтвердить и подключить", exact=True).click()
    page.wait_for_url(callback + "?*")
    issued = owner.request.post(origin + "/oauth/token", form={
        "grant_type": "authorization_code", "client_id": cid, "redirect_uri": callback,
        "code": parse_qs(urlsplit(page.url).query)["code"][0], "code_verifier": verifier, "resource": origin,
    })
    expect(issued).to_be_ok()
    mcp = browser.new_context(extra_http_headers={"Authorization": "Bearer " + issued.json()["access_token"],
                                                  "Accept": "application/json, text/event-stream"})
    try:
        rpc = {"jsonrpc": "2.0", "id": 1, "method": "tools/list"}
        expect(mcp.request.post(origin + "/mcp", data=rpc)).to_be_ok()
        page.goto(origin + "/admin/#clients")
        row = page.locator(".v2-connection-row", has_text="First connection")
        row.click()
        disconnect = page.get_by_role("button", name="Отключить подключение", exact=True)
        try:
            expect(disconnect).to_be_enabled(timeout=4000)
        except AssertionError as disabled:
            # When the button is disabled, use the same authenticated mutation
            # to distinguish an unavailable endpoint from a read-only writer.
            listed = owner.request.get(origin + "/admin/api/clients?view=connections").json()
            connection = next(item for item in listed["clients"] if item.get("id", "").startswith("oauth-connection-"))
            diagnostic = owner.request.delete(origin + "/admin/api/clients/" + connection["id"],
                                              data={"request_key": secret(), "binding_revision": connection["binding_revision"],
                                                    "confirm": True}, headers={"Origin": origin})
            raise AssertionError(f"Disconnect disabled; DELETE {diagnostic.status}: {diagnostic.text()}") from disabled
        disconnect.click()
        page.get_by_role("button", name="Подтвердить отключение", exact=True).click()
        expect(page.locator(".v2-connection-row.is-off", has_text="First connection")).to_be_visible()
        denied = mcp.request.post(origin + "/mcp", data=rpc)
        assert denied.status in (401, 403), (denied.status, denied.text())
        print(f"revoke_and_verify: panel row is-off; existing MCP token refused (HTTP {denied.status})")
    finally:
        mcp.close()
        owner.close()


def main(cli, package):
    with tempfile.TemporaryDirectory(prefix="fresh-connection-") as directory, sync_playwright() as pw, ExitStack() as stack:
        root = Path(directory)
        with socket.socket() as sock:
            sock.bind(("127.0.0.1", 0))
            port = sock.getsockname()[1]
        env = dict(PATH=os.environ["PATH"], HOME=str(root), GPTADMIN_INSTALL_MODE="user", NO_PROXY="*")
        # Use the real installer's unprivileged staging boundary. Run the
        # installed process with its emitted environment, not a test writer.
        subprocess.run(["python3", cli.resolve(), "setup", "--stage-only", "--silent",
                        "--tunnel", "none", "--no-grepmesh", "--no-browser-use", "--no-computer-use",
                        "--hub-port", str(port), "--pkg-all", package.resolve().as_uri()],
                       env=env, cwd=root, check=True, timeout=90)
        install = root / ".local/share/gptadmin"
        env.update(line.split("=", 1) for line in (root / ".config/gptadmin/gptadmin.env").read_text().splitlines())
        log_path = root / "hub.log"
        log = stack.enter_context(log_path.open("w"))
        proc = subprocess.Popen([install / "bin/gptadmin-node"], env=env, cwd=install, stdout=log, stderr=log)

        def stop():
            proc.terminate()
            try:
                proc.wait(timeout=12)
            except subprocess.TimeoutExpired:
                proc.kill()
                proc.wait()

        stack.callback(stop)
        origin = f"http://127.0.0.1:{port}"

        def ready():
            if proc.poll() is not None:
                raise AssertionError(f"installed node exited: {proc.returncode}")
            with urlopen(origin + "/healthz", timeout=2) as reply:
                return reply.status == 200

        try:
            wait("fresh installed node", ready)
            browser = pw.chromium.launch(executable_path=os.environ.get("CHROME_BIN") or None)
            stack.callback(browser.close)
            check(origin, env["ADMIN_PASSWORD"], browser)
        except Exception:
            # Print only status lines, not the auth audit or credential values.
            for line in log_path.read_text().splitlines():
                if " status=" in line and " path=/admin/api/client" in line:
                    print(line.split(" method=", 1)[-1].split(" authorization_present=", 1)[0], file=sys.stderr)
            raise


if __name__ == "__main__":
    main(*(Path(arg) for arg in sys.argv[1:]))
