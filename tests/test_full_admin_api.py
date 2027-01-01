"""`full api`: the owner reaches any admin API route of the local Full from the CLI."""
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
import io
import json
from pathlib import Path
import sys
import threading
from unittest.mock import patch

import pytest

sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "scripts"))
import gptadmin_node_manage as manager  # noqa: E402

EX_USAGE, EX_PREFLIGHT, EX_RUNTIME = 2, 3, 4


class FakeHub:
    """A loopback stand-in for the Hub's admin API: records requests, answers from a script."""

    def __init__(self):
        self.requests, self.answers = [], {}
        hub = self

        class Handler(BaseHTTPRequestHandler):
            def handle_one(self):
                body = self.rfile.read(int(self.headers.get("Content-Length") or 0))
                hub.requests.append({"method": self.command, "path": self.path,
                                     "headers": {k.lower(): v for k, v in self.headers.items()}, "body": body})
                status, payload = hub.answers.get(self.path, (200, {"ok": True, "path": self.path}))
                if status == 302:
                    self.send_response(302)
                    self.send_header("Location", "/admin/api/other-route")
                    self.send_header("Content-Length", "0")
                    self.end_headers()
                    return
                self.send_response(status)
                self.send_header("Content-Type", "application/json")
                self.send_header("Content-Length", str(len(payload)))
                self.end_headers()
                self.wfile.write(payload)

            do_GET = do_POST = do_PUT = do_DELETE = do_PATCH = handle_one

            def log_message(self, *unused):
                pass

        self.server = ThreadingHTTPServer(("127.0.0.1", 0), Handler)
        self.port = self.server.server_address[1]
        threading.Thread(target=self.server.serve_forever, daemon=True).start()

    def answer(self, path, status, payload):
        self.answers[path] = (status, payload if isinstance(payload, bytes) else json.dumps(payload).encode())

    def close(self):
        self.server.shutdown()
        self.server.server_close()


@pytest.fixture
def stand(tmp_path):
    hub = FakeHub()
    config = tmp_path / "etc"
    (config / "full").mkdir(parents=True)
    env = config / "full" / "gptadmin.env"
    env.write_text(f"HUB_HOST=127.0.0.1\nPORT={hub.port}\nCTL_TOKEN=owner-secret\n")
    yield hub, manager.Layout(config_root=config), env
    hub.close()


def run(layout, *argv):
    """Run `full api …` as the script's entry point does; return its exit code and stdout."""
    out = io.StringIO()
    with patch.object(manager, "Layout", lambda: layout), patch.object(manager, "require_root"), patch("sys.stdout", out):
        code = 0
        try:
            manager.main(["api", *argv])
        except SystemExit as stopped:
            code = stopped.code
    return code, out.getvalue()


def test_full_api_sends_the_owner_token_to_the_loopback_hub_and_prints_status_and_body(stand):
    hub, layout, _ = stand
    hub.answer("/admin/api/settings?limit=1", 200, {"schema": {"a": 1}})
    code, out = run(layout, "GET", "/admin/api/settings?limit=1")
    assert (code, json.loads(out)) == (0, {"status": 200, "body": {"schema": {"a": 1}}})
    request = hub.requests[0]
    assert (request["method"], request["path"]) == ("GET", "/admin/api/settings?limit=1")
    assert (request["headers"]["authorization"], request["headers"]["accept"]) == ("Bearer owner-secret", "application/json")


def test_full_api_sends_a_json_object_body(stand):
    hub, layout, _ = stand
    code, out = run(layout, "PUT", "/admin/api/machine-display", "--name", "full", "--body", '{"names": {"a": "b"}}')
    assert code == 0 and json.loads(out)["status"] == 200
    request = hub.requests[0]
    assert (request["method"], request["body"], request["headers"]["content-type"]) == ("PUT", b'{"names": {"a": "b"}}', "application/json")


def test_full_api_reads_a_screen_frame_larger_than_the_ordinary_response_limit(stand):
    hub, layout, _ = stand
    path = "/admin/api/mcp/tool"
    body = json.dumps({"target": "hub", "method": "tools/call", "name": "desktop_screen",
                       "arguments": {"action": "frame", "machine": "shell:box", "session": "window"}})
    # This fixture tests the CLI reader, not the validity of an image from a provider.
    frame = {"data": "A" * (6 * 1024 * 1024)}
    hub.answer(path, 200, {"result": {"structuredContent": {"frame": frame}}})
    code, out = run(layout, "POST", path, "--body", body)
    assert code == 0
    payload = json.loads(out)
    assert payload["body"] is not None, "CLI discarded a frame inside the screen wire ceiling"
    assert payload["body"]["result"]["structuredContent"]["frame"] == frame

    # Over the frame wire limit the CLI must not return a successful empty result.
    hub.answer(path, 200, b" " * (8 * 1024 * 1024 + 16 * 1024 + 1))
    code, out = run(layout, "POST", path, "--body", body)
    assert (code, json.loads(out)) == (EX_RUNTIME, {"status": 200, "body": None, "incomplete": True})


def test_full_api_never_follows_redirects_and_fails_on_http_errors(stand):
    hub, layout, _ = stand
    hub.answer("/admin/api/update", 302, None)
    code, out = run(layout, "POST", "/admin/api/update")
    assert (code, json.loads(out)["status"]) == (EX_RUNTIME, 302)
    assert [r["path"] for r in hub.requests] == ["/admin/api/update"], "the redirect target was requested"
    hub.answer("/admin/api/registry-maintenance", 500, {"detail": "boom"})
    code, out = run(layout, "POST", "/admin/api/registry-maintenance")
    assert (code, json.loads(out)) == (EX_RUNTIME, {"status": 500, "body": {"detail": "boom"}})


def test_full_api_refuses_bad_input_before_any_request(stand):
    hub, layout, _ = stand
    for argv in (("GET", "/mcp"), ("GET", "/admin/api/../mcp"), ("GET", "/admin/api/a b"), ("GET", "/admin/api/x#y"),
                 ("POST", "/admin/api/settings", "--body", "{"), ("POST", "/admin/api/settings", "--body", "[1]")):
        assert run(layout, *argv)[0] == EX_USAGE, argv
    assert hub.requests == []


def test_full_api_refuses_a_remote_listener_and_a_missing_credential(stand):
    hub, layout, env = stand
    env.write_text(f"HUB_HOST=hub.example.com\nPORT={hub.port}\nCTL_TOKEN=owner-secret\n")
    assert run(layout, "GET", "/admin/api/overview")[0] == EX_PREFLIGHT
    env.write_text(f"HUB_HOST=127.0.0.1\nPORT={hub.port}\n")
    assert run(layout, "GET", "/admin/api/overview")[0] == EX_PREFLIGHT
    assert hub.requests == []


def test_full_api_is_a_full_subcommand():
    args = manager.build_parser().parse_args(["api", "PATCH", "/admin/api/x", "--name", "full", "--body", "{}"])
    assert (args.func, args.method, args.path, args.name, args.body) == (manager.cmd_api, "PATCH", "/admin/api/x", "full", "{}")
