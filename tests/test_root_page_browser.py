"""The root page of the phone in a real Chromium: passkey, request, one tap."""

from __future__ import annotations

import json
import os
import shutil
import signal
import socket
import subprocess
import time
import urllib.parse
import urllib.request
from pathlib import Path

import pytest
from playwright.sync_api import expect, sync_playwright

ROOT = Path(__file__).resolve().parents[1]
IDENTITY = {"server_id": "box-id", "public_key": "box-key", "fingerprint": "box-print"}


def _call(url, token, body=None):
    request = urllib.request.Request(url, data=None if body is None else json.dumps(body).encode(),
                                     headers={"Authorization": f"Bearer {token}", "Content-Type": "application/json"})
    with urllib.request.build_opener(urllib.request.ProxyHandler({})).open(request, timeout=20) as response:
        return json.loads(response.read() or b"{}")


def _poll(base):
    """The executor of the machine: the next command, or None."""
    query = urllib.parse.urlencode({**IDENTITY, "timeout": 1, "build_version": 1279, "default_user": "agent", "os": "linux", "root_door": 1,
                                    "durable_accept": 1, "protected_output": 1, "local_filter": 1})
    job = _call(f"{base}/queue/box?{query}", "shell")
    if not job.get("id"):
        return None
    _call(f"{base}/queue/box/accept", "shell", {"id": job["id"]})
    return job


def _ask_root(base, command):
    return _call(f"{base}/mcp-relay/call", "ctl", {"target": "shell:box", "tool": "shell_exec", "arguments": {"cmd": command, "run_as_user": "root"}})


def _picture(page, name):
    folder = os.environ.get("BEZHANDS_PAGE_PICTURES")
    if folder:
        Path(folder).mkdir(parents=True, exist_ok=True)
        page.screenshot(path=str(Path(folder) / f"{name}.png"), full_page=True)


@pytest.mark.requires_browser
@pytest.mark.skipif(os.environ.get("GPTADMIN_BROWSER_TESTS") != "1", reason="opt-in browser acceptance lane")
def test_owner_answers_root_requests_from_the_phone_page(tmp_path: Path) -> None:
    chrome = os.environ.get("GPTADMIN_CI_BROWSER_EXECUTABLE") or shutil.which("google-chrome") or shutil.which("chromium")
    if not chrome:
        pytest.fail("Google Chrome or Chromium is required for browser acceptance")
    binary = tmp_path / "gptadmin-hub"
    subprocess.run(["go", "build", "-buildvcs=false", "-o", str(binary), "./cmd/gptadmin-hub"], cwd=ROOT / "go-hub", check=True, timeout=120)
    with socket.socket() as sock:
        sock.bind(("127.0.0.1", 0))
        port = int(sock.getsockname()[1])
    base = f"http://localhost:{port}"
    (tmp_path / "config").mkdir()
    env = {**os.environ, "GPTADMIN_HUB_HOST": "127.0.0.1", "GPTADMIN_HUB_PORT": str(port), "PORT": str(port), "CTL_TOKEN": "ctl", "SHELL_TOKEN": "shell",
           "ADMIN_PASSWORD": "pw", "OAUTH_CLIENT_SECRET": "browser-test", "PUBLIC_ORIGIN": base, "MCP_RESOURCE": base,
           "GPTADMIN_CONFIG_DIR": str(tmp_path / "config"), "GPTADMIN_ROOT": str(ROOT), "GPTADMIN_INSTRUCTION_CONTEXT_REQUIRED": "0",
           "NO_PROXY": "localhost,127.0.0.1", "no_proxy": "localhost,127.0.0.1", "HTTP_PROXY": "", "HTTPS_PROXY": "", "ALL_PROXY": ""}
    process = subprocess.Popen([str(binary)], cwd=ROOT, env=env, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL, start_new_session=True)
    try:
        deadline = time.monotonic() + 15
        while True:
            try:
                _call(f"{base}/version", "ctl")
                break
            except OSError:
                if time.monotonic() > deadline:
                    pytest.fail("disposable Hub did not become ready")
                time.sleep(0.1)
        _poll(base)
        _call(f"{base}/mcp-relay/call", "ctl", {"target": "hub", "tool": "approve_pending_server", "arguments": {"server_id": "shell:box"}})
        _poll(base)
        with sync_playwright() as playwright:
            _browse(playwright, chrome, base)
    finally:
        if process.poll() is None:
            os.killpg(os.getpgid(process.pid), signal.SIGTERM)
            try:
                process.wait(timeout=5)
            except subprocess.TimeoutExpired:
                os.killpg(os.getpgid(process.pid), signal.SIGKILL)
                process.wait(timeout=5)


def _browse(playwright, chrome, base):
    browser = playwright.chromium.launch(headless=True, executable_path=chrome, args=["--no-sandbox"])
    context = browser.new_context(viewport={"width": 390, "height": 844}, device_scale_factor=2, locale="ru-RU")
    page = context.new_page()
    page.set_default_timeout(10000)
    problems = []
    page.on("pageerror", lambda error: problems.append(str(error)))
    page.on("console", lambda line: problems.append(line.text) if "Content Security Policy" in line.text else None)
    cdp = context.new_cdp_session(page)
    cdp.send("WebAuthn.enable")
    cdp.send("WebAuthn.addVirtualAuthenticator", {"options": {
        "protocol": "ctap2", "transport": "internal", "hasResidentKey": True, "hasUserVerification": True, "isUserVerified": True, "automaticPresenceSimulation": True}})

    page.goto(f"{base}/admin/root/")
    page.get_by_role("link", name="Войти паролем админки").click()
    page.locator("#password").fill("pw")
    page.locator('#login-form button[type="submit"]').click()
    page.wait_for_url(f"{base}/admin/root/")
    page.get_by_role("button", name="Добавить ключ").click()

    mode = page.get_by_label("Режим для box")
    expect(mode).to_have_value("open")
    mode.select_option("window")
    expect(page.get_by_role("button", name="Открыть всем на 6 часов")).to_be_visible()

    # The page picks a request up by itself.
    answer = _ask_root(base, "systemctl restart nginx\u202e")
    assert "awaiting_root" in json.dumps(answer), answer
    assert _poll(base) is None
    card = page.locator("article")
    expect(card).to_contain_text("systemctl restart nginx\\u202e")
    # The control token is no chat: a session is not offered, and the page says why.
    expect(card).to_contain_text("не называет свой чат")
    _picture(page, "root-request")
    card.get_by_role("button", name="Только эту команду").click()
    expect(page.get_by_role("heading", name="Запросов нет")).to_be_visible()
    assert _poll(base)["cmd"].startswith("systemctl restart nginx")

    _ask_root(base, "id")
    page.locator("article").get_by_role("button", name="На 6 часов всем").click()
    expect(page.get_by_role("heading", name="Открыто сейчас")).to_be_visible()
    assert _poll(base)["cmd"] == "id"
    _ask_root(base, "id -u")
    assert _poll(base)["cmd"] == "id -u"
    _picture(page, "root-open")
    page.get_by_role("button", name="Закрыть").click()
    expect(page.get_by_role("heading", name="Открыто сейчас")).to_have_count(0)

    _ask_root(base, "reboot")
    page.locator("article").get_by_role("button", name="Отказать").click()
    expect(page.get_by_role("heading", name="Запросов нет")).to_be_visible()
    assert _poll(base) is None

    # Next time the phone needs the passkey alone, for the panel and for this page.
    context.clear_cookies()
    page.goto(f"{base}/admin/login?next=%2Fadmin%2Froot%2F")
    _picture(page, "sign-in")
    page.get_by_role("button", name="Войти лицом или отпечатком").click()
    page.wait_for_url(f"{base}/admin/root/")
    context.clear_cookies()
    page.reload()
    page.get_by_role("button", name="Войти лицом или отпечатком").click()
    expect(page.get_by_label("Режим для box")).to_have_value("window")
    page.get_by_role("button", name="Открыть меню").click()
    _picture(page, "root-menu")
    expect(page.get_by_role("link", name="Журнал")).to_have_attribute("href", "/admin/#calls")
    page.keyboard.press("Escape")
    expect(page.get_by_role("link", name="Журнал")).to_have_count(0)

    # A notification opens this page; the worker shows only what the Hub sent.
    context.grant_permissions(["notifications"], origin=base)
    shown = page.evaluate("""async () => {
      const registration = await navigator.serviceWorker.ready;
      await registration.showNotification('box: нужен root', { tag: 'x' });
      return [registration.scope, (await registration.getNotifications()).length];
    }""")
    assert shown == [f"{base}/admin/root/", 1]
    manifest = page.evaluate("async () => (await fetch(document.querySelector('link[rel=manifest]').href)).json()")
    assert manifest["display"] == "standalone" and manifest["start_url"] == "/admin/"

    _ask_root(base, "apt-get upgrade -y")
    expect(page.locator("article")).to_be_visible()
    page.set_viewport_size({"width": 1280, "height": 800})
    _picture(page, "root-request-desktop")
    page.set_viewport_size({"width": 390, "height": 844})
    assert page.evaluate("document.documentElement.scrollWidth <= innerWidth"), "the page scrolls sideways on a phone"
    assert problems == []
    browser.close()
