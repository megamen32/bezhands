"""Black-box OAuth and Streamable HTTP client for the newcomer journey."""
import base64
from hashlib import sha256
from html.parser import HTMLParser
from http.cookiejar import CookieJar
import json
import re
from secrets import token_urlsafe
from urllib.error import HTTPError
from urllib.parse import parse_qs, quote, urlencode, urlsplit
from urllib.request import build_opener, HTTPCookieProcessor, HTTPRedirectHandler, Request


class NoRedirect(HTTPRedirectHandler):
    def redirect_request(self, *args):
        return None


class ConsentForm(HTMLParser):
    def __init__(self, html):
        super().__init__()
        self.fields, self.profiles = {}, set()
        self.feed(html.decode("utf-8"))

    def handle_starttag(self, tag, attrs):
        values = dict(attrs)
        if tag == "input" and values.get("type") == "hidden" and values.get("name"):
            self.fields[values["name"]] = values.get("value", "")
        if tag == "option" and values.get("value"):
            self.profiles.add(values["value"])


def expect(condition, message):
    if not condition:
        raise RuntimeError(message)


def body_json(headers, body):
    if headers.get_content_type() == "text/event-stream":
        body, = [line[6:] for line in body.splitlines() if line.startswith(b"data: ")]
    return json.loads(body)


class HTTP:
    def __init__(self, origin, browser=False):
        self.origin = origin
        adapters = [NoRedirect()]
        if browser:
            adapters.append(HTTPCookieProcessor(CookieJar()))
        self.opener = build_opener(*adapters)

    def send(self, method, path, status, *, value=None, form=False, headers=None):
        data = None
        headers = {"Accept": "application/json, text/event-stream", **(headers or {})}
        if value is not None:
            data = (urlencode(value) if form else json.dumps(value)).encode()
            headers["Content-Type"] = "application/x-www-form-urlencoded" if form else "application/json"
        request = Request(self.origin + path, data=data, headers=headers, method=method)
        try:
            response = self.opener.open(request, timeout=25)
        except HTTPError as error:
            response = error
        with response:
            statuses = status if isinstance(status, tuple) else (status,)
            expect(response.status in statuses, f"{method} returned HTTP {response.status}, expected {statuses}")
            body = response.read(512 * 1024 + 1)
            expect(len(body) <= 512 * 1024, "HTTP response exceeded test budget")
            return response.headers, body

    def json(self, *args, **kwargs):
        return body_json(*self.send(*args, **kwargs))


def login(browser, password):
    browser.send("GET", "/admin/login", 200)
    browser.send("POST", "/admin/login", 302, form=True, value={"password": password},
                 headers={"Origin": browser.origin})
    browser.json("GET", "/admin/api/clients", 200)  # proves the admin session, not just a redirect


def connect(http, browser, run_key):
    origin = http.origin
    callback = origin + "/ci-oauth-return"
    metadata = http.json("GET", "/.well-known/oauth-authorization-server", 200)
    for name, path in (("registration_endpoint", "/register"),
                       ("authorization_endpoint", "/oauth/authorize"), ("token_endpoint", "/oauth/token")):
        expect(metadata.get(name) == origin + path, "OAuth discovery points outside the expected fresh HTTPS origin")
    registration = http.json("POST", "/register", 201, value={
        "client_name": "Newcomer " + run_key, "redirect_uris": [callback], "token_endpoint_auth_method": "none"})
    verifier, state = token_urlsafe(48), token_urlsafe(32)
    challenge = base64.urlsafe_b64encode(sha256(verifier.encode()).digest()).decode().rstrip("=")
    query = {"client_id": registration["client_id"], "redirect_uri": callback, "response_type": "code",
             "resource": origin, "scope": "gptadmin.read gptadmin.exec offline_access",
             "state": state, "code_challenge": challenge, "code_challenge_method": "S256"}
    consent = ConsentForm(browser.send("GET", "/oauth/authorize?" + urlencode(query), 200)[1])
    expect({"consent", "onboarding_token"} <= consent.fields.keys() and "owner-full" in consent.profiles,
           "password-verified first consent did not offer full owner")
    headers, _ = browser.send("POST", "/oauth/authorize", 302, form=True, headers={"Origin": origin},
                              value={**query, **consent.fields, "first_choice": "profile",
                                     "customize_access": "on", "existing_profile": "owner-full",
                                     "existing_fleet_ack": "on"})
    location = urlsplit(headers["Location"])
    expect(location._replace(query="").geturl() == callback, "OAuth callback differs from registered callback")
    returned = parse_qs(location.query)
    expect(returned.get("state") == [state], "OAuth state changed")
    credentials = http.json("POST", "/oauth/token", 200, form=True, value={
        "grant_type": "authorization_code", "client_id": registration["client_id"],
        "code": returned["code"][0], "code_verifier": verifier, "redirect_uri": callback, "resource": origin})
    mcp = MCP(http, credentials["access_token"])
    mcp.initialize()
    expect("exec" in {row["name"] for row in mcp.rpc("tools/list", {})["tools"]}, "exec missing from MCP tool list")
    return mcp


class MCP:
    def __init__(self, http, token):
        self.http = http
        self.sequence = 0
        self.headers = {"Authorization": "Bearer " + token}

    def initialize(self):
        init = self.rpc("initialize", {
            "protocolVersion": "2025-06-18", "capabilities": {},
            "clientInfo": {"name": "BezHands newcomer test", "version": "1"}})
        expect(init["serverInfo"]["name"] and init["protocolVersion"], "invalid MCP initialize response")
        self.headers["MCP-Protocol-Version"] = init["protocolVersion"]
        self.http.send("POST", "/mcp", (202, 204), headers=self.headers,
                       value={"jsonrpc": "2.0", "method": "notifications/initialized"})

    def rpc(self, method, args, status=200):
        self.sequence += 1
        headers, body = self.http.send("POST", "/mcp", status, headers=self.headers, value={
            "jsonrpc": "2.0", "id": self.sequence, "method": method, "params": args})
        if status != 200:
            return headers
        if session := headers.get("Mcp-Session-Id"):
            self.headers["Mcp-Session-Id"] = session
        payload = body_json(headers, body)
        expect(payload.get("id") == self.sequence and "result" in payload and "error" not in payload,
               "MCP JSON-RPC response did not match the request")
        return payload["result"]

    def tool(self, target, tool, args):
        arguments = {"code": f"return await mcp.call({json.dumps(target)}, {json.dumps(tool)}, {json.dumps(args)});",
                     "timeout_ms": 15000}
        params = {"name": "exec", "arguments": arguments}
        result = self.rpc("tools/call", params)
        detail = result.get("structuredContent") or {}
        if result.get("isError") and detail.get("executed") is False and detail.get("context") and (
                detail.get("error") or {}).get("code") == "instructions_required":
            # The server explicitly says this operation did not execute.
            arguments["context"] = detail["context"]
            result = self.rpc("tools/call", params)
        expect(not result.get("isError"), "MCP server reported a tool error")
        return result

    def revoke(self, browser, run_key):
        token = self.headers["Authorization"].split()[1]
        encoded = token.split(".")[1]
        binding = json.loads(base64.urlsafe_b64decode(encoded + "=" * (-len(encoded) % 4)))["oauth_binding_id"]
        expect(re.fullmatch(r"[a-zA-Z0-9._-]+", binding), "invalid connection handle")
        item = quote(binding, safe="")
        access_path = "/admin/api/client-access/" + item
        # The token only supplies a handle. Use the independent password session for the write.
        revision = browser.json("GET", access_path, 200)["access"]["binding_revision"]
        request_key = run_key + "-revoke"
        receipt = browser.json("DELETE", "/admin/api/clients/" + item, 200, value={
            "binding_revision": revision, "request_key": request_key, "confirm": True},
            headers={"Origin": browser.origin})
        expect(receipt.get("request_key") == request_key and receipt.get("outcome") == "applied",
               "revocation did not return a matching receipt")
        denied = self.rpc("tools/list", {}, (401, 403))
        expect(denied.get("WWW-Authenticate", "").lower().startswith("bearer"),
               "revocation did not return an MCP bearer challenge")
        browser.json("GET", "/admin/api/clients", 200)
