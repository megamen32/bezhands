"""Black-box contract of the Hub page that walks a person through connecting an AI.

The Hub runs as an external process; the test only reads ``/connect`` and
``/connect.json`` over HTTP, so the same checks hold for any implementation.
"""
from __future__ import annotations

import json
import os
import re
import shutil
import signal
import socket
import subprocess
import time
import urllib.request
from pathlib import Path
from typing import Iterator

import pytest

ROOT = Path(__file__).resolve().parents[1]
ADMIN_PASSWORD = "connect-page-example-password"
CTL_TOKEN = "connect-page-made-up-ctl-token"
OAUTH_SECRET = "connect-page-made-up-oauth-secret"
PUBLIC = "https://hub.connect-page.example"

pytestmark = pytest.mark.skipif(shutil.which("go") is None, reason="go toolchain is required to build the Hub")


def _free_port() -> int:
    with socket.socket() as sock:
        sock.bind(("127.0.0.1", 0))
        return int(sock.getsockname()[1])


def _get(url: str, accept: str | None = None) -> tuple[int, str, dict[str, str]]:
    headers = {"Connection": "close", "Accept-Language": "ru"}
    if accept:
        headers["Accept"] = accept
    opener = urllib.request.build_opener(urllib.request.ProxyHandler({}))
    with opener.open(urllib.request.Request(url, headers=headers), timeout=5) as response:
        return response.status, response.read().decode("utf-8"), dict(response.headers.items())


@pytest.fixture(scope="module")
def hub_binary(tmp_path_factory: pytest.TempPathFactory) -> Path:
    binary = tmp_path_factory.mktemp("connect-page") / "bezhands-hub"
    subprocess.run(["go", "build", "-buildvcs=false", "-o", str(binary), "./cmd/gptadmin-hub"],
                   cwd=str(ROOT / "go-hub"), check=True, timeout=600)
    return binary


class Hub:
    def __init__(self, base: str, origin: str) -> None:
        self.base = base
        self.origin = origin

    def get(self, path: str, accept: str | None = None) -> tuple[int, str, dict[str, str]]:
        return _get(self.base + path, accept)


def _start(binary: Path, tmp: Path, origin_for: "callable") -> Iterator[Hub]:
    port = _free_port()
    origin = origin_for(port)
    state = tmp / "state"
    state.mkdir()
    env = {key: value for key, value in os.environ.items() if not key.lower().endswith("_proxy")}
    env.update({
        "ADMIN_PASSWORD": ADMIN_PASSWORD,
        "CTL_TOKEN": CTL_TOKEN,
        "OAUTH_CLIENT_SECRET": OAUTH_SECRET,
        "HUB_HOST": "127.0.0.1",
        "HUB_PORT": str(port),
        "GPTADMIN_HUB_HOST": "127.0.0.1",
        "GPTADMIN_HUB_PORT": str(port),
        "PORT": str(port),
        "GPTADMIN_ROOT": str(ROOT),
        "GPTADMIN_CONFIG_DIR": str(state),
        "GPTADMIN_HOME": str(tmp / "home"),
        "GPTADMIN_ARTIFACT_DIR": str(tmp / "artifacts"),
        "GPTADMIN_OUTPUT_DIR": str(tmp / "outputs"),
        "GPTADMIN_REGISTRY_STATE_FILE": str(state / "registry_state.json"),
        "PUBLIC_ORIGIN": origin,
        "MCP_RESOURCE": origin,
        "NO_PROXY": "127.0.0.1,localhost",
    })
    log = (tmp / "hub.log").open("wb")
    process = subprocess.Popen([str(binary)], cwd=str(ROOT), env=env, stdout=log, stderr=subprocess.STDOUT,
                               start_new_session=True)
    hub = Hub(f"http://127.0.0.1:{port}", origin)
    deadline = time.monotonic() + 20
    while True:
        if process.poll() is not None:
            raise AssertionError((tmp / "hub.log").read_text(errors="replace"))
        try:
            if hub.get("/version")[0] == 200:
                break
        except OSError:
            pass
        if time.monotonic() > deadline:
            raise AssertionError("hub did not start: " + (tmp / "hub.log").read_text(errors="replace"))
        time.sleep(0.1)
    try:
        yield hub
    finally:
        os.killpg(process.pid, signal.SIGTERM)
        process.wait(timeout=10)
        log.close()


@pytest.fixture(scope="module")
def public_hub(hub_binary: Path, tmp_path_factory: pytest.TempPathFactory) -> Iterator[Hub]:
    yield from _start(hub_binary, tmp_path_factory.mktemp("public-hub"), lambda _port: PUBLIC)


@pytest.fixture(scope="module")
def local_hub(hub_binary: Path, tmp_path_factory: pytest.TempPathFactory) -> Iterator[Hub]:
    yield from _start(hub_binary, tmp_path_factory.mktemp("local-hub"), lambda port: f"http://127.0.0.1:{port}")


def _section(page: str, ai: str) -> str:
    match = re.search(r'<section[^>]*data-ai="' + ai + r'"[^>]*>(.*?)</section>', page, re.S)
    assert match, f"no steps for {ai}"
    return match.group(1)


def _manifest(origin: str) -> dict:
    """The answer programs read today; it must not change."""
    configs = {}
    for client in ("codex", "claude", "chatgpt", "custom"):
        config = {
            "transport": "streamable_http",
            "url": origin + "/mcp",
            "authentication": "oauth2_pkce",
            "authorization_server": origin + "/.well-known/oauth-authorization-server",
            "resource": origin,
            "first_action": {"method": "tools/call", "tool": "discover", "arguments": {}},
        }
        if client == "chatgpt":
            config["actions_openapi"] = origin + "/actions/openapi.yaml"
        configs[client] = config
    method = "OAuth Authorization Code + PKCE"
    return {
        "hub_url": origin,
        "mcp_endpoint": origin + "/mcp",
        "oauth_authorization_server": origin + "/.well-known/oauth-authorization-server",
        "oauth_protected_resource": origin + "/.well-known/oauth-protected-resource",
        "actions_openapi": origin + "/actions/openapi.yaml",
        "connection_principle": "Use this Hub URL; the client-specific protocol details are derived here.",
        "client_configs": configs,
        "clients": [
            {"id": "codex", "label": "Codex", "method": method, "endpoint": origin + "/mcp"},
            {"id": "claude", "label": "Claude-compatible", "method": method, "endpoint": origin + "/mcp"},
            {"id": "chatgpt", "label": "ChatGPT / Custom GPT", "method": method, "endpoint": origin + "/mcp"},
            {"id": "custom", "label": "Custom MCP client", "method": method, "endpoint": origin + "/mcp"},
        ],
    }


def test_page_leads_each_ai_with_this_hubs_real_address(public_hub: Hub) -> None:
    status, page, headers = public_hub.get("/connect")
    assert status == 200
    assert headers["Content-Type"].startswith("text/html")
    assert '<html lang="ru">' in page
    assert "Какой ИИ подключаете?" in page
    mcp = PUBLIC + "/mcp"
    for ai in ("chatgpt", "claude", "program"):
        steps = _section(page, ai)
        assert mcp in steps, ai
        assert "Скопировать" in steps, ai
    assert "https://chatgpt.com/" in _section(page, "chatgpt")
    assert "https://claude.ai/" in _section(page, "claude")
    assert "Подключения" in _section(page, "program")
    assert "пароль администратора" in page
    assert "Только чтение" in page
    assert "Проверьте подключение" in page
    assert "Ничего не изменяй" in page
    assert 'data-reach="missing"' not in page


def test_page_shows_no_secret_and_loads_nothing_from_outside(public_hub: Hub) -> None:
    _, page, headers = public_hub.get("/connect")
    for secret in (ADMIN_PASSWORD, CTL_TOKEN, OAUTH_SECRET, "access_token", "client_secret"):
        assert secret not in page
    assert "<script src" not in page and "<link" not in page and "@import" not in page
    assert "default-src 'none'" in headers.get("Content-Security-Policy", "")
    folded = [block for block in re.findall(r"<details[^>]*>(.*?)</details>", page, re.S)
              if "<summary>Для разработчиков</summary>" in block]
    assert len(folded) == 1
    assert "/.well-known/oauth-authorization-server" in folded[0]
    assert "/actions/openapi.yaml" in folded[0]
    outside = page.replace(folded[0], "")
    assert "/.well-known/oauth-authorization-server" not in outside
    assert "/actions/openapi.yaml" not in outside


def test_page_says_first_what_is_missing_without_public_https(local_hub: Hub) -> None:
    _, page, _ = local_hub.get("/connect")
    assert 'data-reach="missing"' in page
    assert page.index('data-reach="missing"') < page.index('data-ai="chatgpt"')
    assert "sudo bezhands tunnel enable" in page
    assert local_hub.origin + "/mcp" in _section(page, "program")


@pytest.mark.parametrize("hub_name", ["public_hub", "local_hub"])
def test_connect_json_answer_is_unchanged(hub_name: str, request: pytest.FixtureRequest) -> None:
    hub: Hub = request.getfixturevalue(hub_name)
    for path, accept in (("/connect.json", None), ("/connect", "application/json")):
        status, body, headers = hub.get(path, accept)
        assert status == 200
        assert headers["Content-Type"].startswith("application/json")
        assert json.loads(body) == _manifest(hub.origin)


PASSWORD_ASKS = re.compile(r"(?:введите|войдите с) парол\w* администратора")


def test_every_place_asking_for_the_password_links_to_its_explanation(public_hub: Hub) -> None:
    _, page, _ = public_hub.get("/connect")
    asks = [m.end() for m in PASSWORD_ASKS.finditer(page)]
    assert len(asks) >= 3, "chatgpt, claude and program steps ask for the password"
    for ai in ("chatgpt", "claude", "program"):
        assert PASSWORD_ASKS.search(_section(page, ai)), ai
    for end in asks:
        nearby = page[end:end + 200]
        assert 'href="#admin-password"' in nearby, page[end - 80:end + 200]
        assert "задали при установке" in nearby
    block = re.search(r'<section[^>]*id="admin-password"[^>]*>(.*?)</section>', page, re.S)
    assert block and "<details" in block.group(1)
    assert "#admin-password" in page[page.index("<script>"):], "following the link opens the folded help"


def test_page_says_what_the_hub_and_its_address_are(public_hub: Hub) -> None:
    _, page, _ = public_hub.get("/connect")
    top = page[:page.index('class="pick"')]
    assert "Хаб — это BezHands на вашем сервере: через него ИИ видит ваши компьютеры" in top
    address = top.index("<code>" + PUBLIC + "</code>")
    assert "ИИ" in top[address - 120:address + 200] and "адрес" in top[address - 120:address + 200].lower()


# The chatgpt steps copy the words of became.bezrabotnyi.com/#/chatgpt; the
# sentences are frozen here so the two pages cannot drift apart.
CHATGPT_PLUGINS_STEP = ("В ChatGPT откройте страницу «Плагины» (Plugins), нажмите «+» и выберите "
                        "«Добавить свой MCP-сервер» (Add custom MCP server).")
CHATGPT_PLANS = ("Что нужно: ChatGPT Business, Enterprise или Edu и сайт chatgpt.com в браузере "
                 "компьютера. Свои MCP-подключения OpenAI разрешает только на этих планах и только "
                 "в браузере, не в приложении на телефоне. В Business подключение добавляет "
                 "администратор или владелец рабочего пространства.")
CHATGPT_AUTH = ("В поле «Аутентификация» (Authentication) выберите OAuth. Подтвердите, что понимаете "
                "риск (I understand and want to continue), и нажмите «Создать» (Create).")


def test_chatgpt_steps_follow_the_site_and_name_the_plans(public_hub: Hub) -> None:
    steps = _section(public_hub.get("/connect")[1], "chatgpt")
    assert CHATGPT_PLUGINS_STEP in steps
    assert CHATGPT_PLANS in steps
    assert CHATGPT_AUTH in steps
    assert "«URL сервера» (Server URL)" in steps


def test_developer_mode_is_one_folded_line(public_hub: Hub) -> None:
    steps = _section(public_hub.get("/connect")[1], "chatgpt")
    folded = re.findall(r"<details[^>]*>.*?</details>", steps, re.S)
    dev = [block for block in folded if "Режим разработчика" in block]
    assert len(dev) == 1, folded
    assert steps.replace(dev[0], "").count("Режим разработчика") == 0


def test_both_example_requests_only_look(public_hub: Hub) -> None:
    _, page, _ = public_hub.get("/connect")
    examples = re.findall(r'data-copy="([^"]+)"', page)
    machines = [e for e in examples if "какие машины подключены" in e]
    stalled = [e for e in examples if "сервер перестал отвечать" in e]
    assert machines and stalled
    for example in machines + stalled:
        assert "ничего не изменяй" in example.lower(), example


def test_program_steps_fold_per_program_and_never_break_commands(public_hub: Hub) -> None:
    _, page, _ = public_hub.get("/connect")
    steps = _section(page, "program")
    summaries = re.findall(r"<details[^>]*><summary>([^<]+)</summary>", steps)
    assert summaries[:3] == ["Claude Code", "Codex", "Другая программа"], summaries
    style = page[page.index("<style>"):page.index("</style>")]
    assert "break-all" not in style and "overflow-wrap:anywhere" not in style
