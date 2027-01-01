#!/usr/bin/env python3
"""A real hub with a lived-in admin panel, on loopback only.

Real processes: one node, separate clients, a small stdio MCP server, OAuth
connections that sign in the way Claude and ChatGPT do and really run commands.
Nothing here reads a production configuration; every credential is a fixture.

    python3 stand.py NODE_BINARY CLIENT_BINARY ADMIN_DIST [--state DIR]

Prints one JSON line with the address and the test password, then serves until
it is stopped.
"""
import argparse
import base64
import hashlib
from contextlib import ExitStack, contextmanager
from html.parser import HTMLParser
import http.cookiejar
import json
from pathlib import Path
import re
import secrets
import shutil
import signal
import ssl
import sys
import tempfile
from urllib.parse import parse_qs, urlencode, urlsplit
import urllib.error
import urllib.request

sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "node"))
from topology_fixture import Hub, wait  # noqa: E402
from https_front import serve  # noqa: E402

PASSWORD = secrets.token_urlsafe(12)
CALLBACKS = {"Claude": "https://claude.ai/api/mcp/auth_callback",
             "ChatGPT": "https://chatgpt.com/connector_platform_oauth_redirect"}
WEATHER = Path(__file__).with_name("weather_mcp.py")


class Form(HTMLParser):
    """The fields a browser would send for the first form of a page."""

    def __init__(self, page):
        super().__init__()
        self.fields, self.select = [], None
        self.feed(page)

    def handle_starttag(self, tag, attrs):
        a = dict(attrs)
        if tag == "input" and a.get("name") and "disabled" not in a:
            if a.get("type") not in ("checkbox", "radio") or "checked" in a:
                self.fields.append((a["name"], a.get("value") or ("on" if a.get("type") == "checkbox" else "")))
        elif tag == "select":
            self.select = [a.get("name"), None] if "disabled" not in a else None
        elif tag == "option" and self.select and (self.select[1] is None or "selected" in a):
            self.select[1] = a.get("value") or ""

    def handle_endtag(self, tag):
        if tag == "select" and self.select:
            self.fields.append(tuple(self.select))
            self.select = None


class StopAtCallback(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, req, fp, code, msg, headers, newurl):
        if not newurl.startswith(self.origin):
            raise urllib.error.HTTPError(newurl, 299, "callback", headers, None)
        return super().redirect_request(req, fp, code, msg, headers, newurl)


class Owner:
    """The owner's browser session, without a browser."""

    def __init__(self, hub, site, certificate):
        self.hub, self.site = hub, site
        redirects = StopAtCallback()
        redirects.origin = site
        self.opener = urllib.request.build_opener(
            urllib.request.ProxyHandler({}), redirects, urllib.request.HTTPSHandler(context=ssl.create_default_context(cafile=certificate)),
            urllib.request.HTTPCookieProcessor(http.cookiejar.CookieJar()))
        self.opener.addheaders = [("Origin", site)]
        self.send("/admin/login", {"password": PASSWORD, "next": "/admin/"})

    def send(self, path, form=None):
        data = None if form is None else urlencode(form).encode()
        with self.opener.open(self.site + path, data, timeout=15) as response:
            return response.read().decode()

    def vault(self, action, **fields):
        request = urllib.request.Request(self.site + "/admin/api/secrets", json.dumps(dict(fields, action=action)).encode(),
                                         {"Content-Type": "application/json"})
        with self.opener.open(request, timeout=15) as response:
            return json.load(response)

    def connect(self, app, alias="", profile=""):
        """Register, sign in and get a token, as a chat application does."""
        client = self.hub.request("/register", {"client_name": app, "redirect_uris": [CALLBACKS[app]]})[1]["client_id"]
        verifier = secrets.token_urlsafe(48)
        challenge = base64.urlsafe_b64encode(hashlib.sha256(verifier.encode()).digest()).rstrip(b"=").decode()
        query = dict(response_type="code", client_id=client, redirect_uri=CALLBACKS[app], state="s",
                     scope="gptadmin.read gptadmin.exec offline_access", code_challenge=challenge, code_challenge_method="S256")
        fields = dict(Form(self.send("/oauth/authorize?" + urlencode(query))).fields)
        for _ in range(4):
            if "password" in fields:
                fields["password"] = PASSWORD
            if alias and "connection_alias" in fields:
                fields["connection_alias"] = alias
            if profile and "first_choice" in fields:
                fields.update(first_choice="profile", customize_access="on", existing_profile=profile, existing_fleet_ack="on")
            try:
                fields = dict(Form(self.send("/oauth/authorize", fields)).fields)
            except urllib.error.HTTPError as callback:
                code = parse_qs(urlsplit(callback.filename).query).get("code")
                if callback.code != 299 or not code:
                    raise AssertionError((callback.code, callback.read()[:600]))
                break
        else:
            raise AssertionError("consent did not finish")
        request = urllib.request.Request(self.hub.origin + "/oauth/token", urlencode(dict(
            grant_type="authorization_code", code=code[0], client_id=client, redirect_uri=CALLBACKS[app], code_verifier=verifier)).encode())
        with urllib.request.urlopen(request, timeout=15) as response:
            return Chat(self.hub, app, client, json.load(response)["access_token"])


class Chat:
    def __init__(self, hub, app, client, token):
        self.hub, self.client, self.token = hub, client, token
        key = "com.anthropic/session" if app == "Claude" else "openai/session"
        self.meta = {key: secrets.token_hex(12)}

    def run(self, target, tool, **arguments):
        code = "return await mcp.call(%s, %s, %s)" % tuple(map(json.dumps, (target, tool, arguments)))
        body = {"jsonrpc": "2.0", "id": 1, "method": "tools/call",
                "params": {"name": "exec", "arguments": {"code": code}, "_meta": self.meta}}
        headers = {"Accept": "application/json, text/event-stream"}
        status, answer = self.hub.request("/mcp", body, self.token, headers=headers)
        context = re.search(r"ic1_[\w-]+", json.dumps(answer))
        if context:  # the first call of a chat only returns the instructions
            body["params"]["arguments"]["context"] = context[0]
            status, answer = self.hub.request("/mcp", body, self.token, headers=headers)
        return status, answer


def populate(hub, owner, workers, *, neutral_names=False):
    """Ordinary days of an ordinary owner: two chats, three machines, a few errors."""
    everything = {"instruction_set_id": "default", "access_mode": "full", "approval_mode": "bounded_autonomous",
                  "allowed_targets": ["*"], "allowed_tools": ["*"]}
    hub.api("/admin/api/access-profiles/owner-superuser", dict(everything, name="Owner"), method="PUT", headers={"If-Match": "*"})
    profile_name = "Work" if neutral_names else "Рабочие задачи"
    chat_name = "Workroom" if neutral_names else "Рабочий чат"
    hub.api("/admin/api/access-profiles/full-work", dict(everything, name=profile_name), method="PUT", headers={"If-Match": "*"})
    claude = owner.connect("Claude", profile="full-work")
    chatgpt = owner.connect("ChatGPT", profile="full-work")
    named = owner.connect("Claude", alias=chat_name, profile="full-work")
    for _ in range(3):
        owner.connect("ChatGPT", profile="full-work")
    seen = []
    for chat, worker, command in (
            (claude, workers[0], "df -h /"), (claude, workers[0], "uname -a"), (chatgpt, workers[1], "ls -la"),
            (claude, workers[1], "cat /no/such/report.txt"), (named, workers[0], "echo nightly backup finished"),
            (chatgpt, workers[0], "date")):
        seen.append(chat.run(worker.target, "shell_exec", cmd=command))
    failed = [answer for status, answer in seen if status != 200 or "error" in answer]
    assert not failed, failed[0]
    for name, scope, account, value in (("github-token", "github.com", "team-bot", "fixture-github-value"),
                                        ("postgres-main", "db.internal", "app", "fixture-postgres-value"),
                                        ("mail-smtp", "smtp.example.com", "robot@example.com", "fixture-smtp-value")):
        owner.vault("add", name=name, scope=scope, account=account, value=value, visibility="shared", confirm=True)


def weather(root):
    """Put the small MCP server where a colleague would: one command to run."""
    program = root / "weather-mcp"
    shutil.copy(WEATHER, program)
    program.chmod(0o755)
    return str(program)


@contextmanager
def stand(node, client, dist, root, *, neutral_names=False):
    with ExitStack() as stack:
        hub = Hub(stack, root, "home-server", node)
        public = root / "public"
        public.mkdir()
        shutil.copytree(dist, public / "admin")
        config = hub.path / "ordered.json"
        config.write_text(json.dumps({"node_id": hub.name}))
        config.chmod(0o600)
        site, certificate = serve(stack, root, int(hub.env["GPTADMIN_HUB_PORT"]))
        hub.env.update(PUBLIC_ORIGIN=site, GPTADMIN_MESH_MODE="ordered", GPTADMIN_NODE_PEERS="{}", GPTADMIN_ORDERED_CONFIG_FILE=str(config),
                       GPTADMIN_AUTH_MODE="writer", ADMIN_PASSWORD=PASSWORD, GPTADMIN_PUBLIC_DIR=str(public), LANG="C.UTF-8")
        # All programs here share one computer. Give each its own, so that the panel
        # shows several machines, except for the second client of the hub's machine.
        computers = {}
        for number, name in enumerate(("home-server", "macbook", "build-server", "old-laptop")):
            computers[name] = root / ("machine-id-" + name)
            computers[name].write_text(format(number + 1, "032x"))
        computers["home-server-admin"] = computers["home-server"]
        hub.env["GPTADMIN_MACHINE_ID_FILE"] = str(computers["home-server"])
        hub.start()
        wait("writer", lambda: hub.api("/healthz").get("role") == "writer")
        workers = [hub.worker(root, name, client) for name in ("macbook", "build-server", "old-laptop", "home-server-admin")]
        for worker in workers:  # the fixture default is silent clients; a panel shows living ones
            worker.stop()
            worker.env.update(SHELLMCP_HEARTBEAT="1", GPTADMIN_MACHINE_ID_FILE=str(computers[worker.target.split(":")[1]]))
            worker.start()

        populate(hub, Owner(hub, site, certificate), workers, neutral_names=neutral_names)
        workers[2].stop()
        yield site


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("node", type=Path)
    parser.add_argument("client", type=Path)
    parser.add_argument("dist", type=Path)
    parser.add_argument("--state", type=Path)
    args = parser.parse_args()
    signal.signal(signal.SIGTERM, lambda *_: sys.exit(0))
    with tempfile.TemporaryDirectory(prefix="admin-stand-", dir=args.state) as root, \
            stand(args.node, args.client, args.dist, Path(root)) as site:
        print(json.dumps({"url": site + "/admin/", "password": PASSWORD, "mcp_example": weather(Path(root)), "root": root}), flush=True)
        signal.pause()


if __name__ == "__main__":
    main()
