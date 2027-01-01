#!/usr/bin/env python3
# Wire and journal contract on disposable Nodes with a deterministic stdio child.
# Optional --agent-desktop exercises the real provider against a disposable X11 window.
import argparse
from contextlib import ExitStack
from http.cookiejar import CookieJar
import json
import os
from pathlib import Path
import subprocess
import sys
from tempfile import TemporaryDirectory
from urllib.error import HTTPError
from urllib.parse import urlencode
from urllib.request import HTTPCookieProcessor, ProxyHandler, Request, build_opener

from topology_fixture import Hub, wait
from unified_mcp_cli_real import NoRedirect, wait_for_writer

PNG = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+jR1cAAAAASUVORK5CYII="


def fixture_child(path):
    tools = ["desktop_status", "desktop_list_displays", "desktop_screenshot", "desktop_mouse_click"]
    for line in sys.stdin:
        request = json.loads(line)
        if "id" not in request:
            continue
        method = request["method"]
        name = request.get("params", {}).get("name")
        result = {}
        if method == "initialize":
            result = {"protocolVersion": request["params"]["protocolVersion"], "capabilities": {"tools": {}},
                      "serverInfo": {"name": "screen-fixture", "version": "1"}}
        elif method == "tools/list":
            result = {"tools": [{"name": t, "inputSchema": {"type": "object"}} for t in tools]}
        elif method == "tools/call":
            blocks = []
            if name == "desktop_status":
                state = (path / "state").read_text().strip() if (path / "state").exists() else ""
                value = {"platform": "macos", "tracing": False,
                         "session": {"state": "screen_locked" if state == "locked" else "unlocked"},
                         "permissions": {
                             "accessibility": {"state": "denied" if state == "input" else "granted"},
                             "screen_recording": {"state": "denied" if state == "screen" else "granted"}}}
            elif name == "desktop_list_displays":
                value = [{"id": "test", "bounds": {"x": -10, "y": 2, "width": 1, "height": 1}}]
            elif name == "desktop_screenshot":
                assert request["params"]["arguments"] == {"screen": 0}
                value = {"width": 1, "height": 1}
                blocks = [{"type": "image", "mimeType": "image/png", "data": PNG}]
            elif name == "desktop_mouse_click":
                with (path / "clicks").open("a") as out:
                    print(request["params"]["arguments"]["xy"], file=out)
                value = {"disposition": {"delivery": "delivered_verified"}}
            else:
                raise AssertionError(name)
            result = {"structuredContent": {"ok": True, "data": value}, "content": blocks}
        print(json.dumps({"jsonrpc": "2.0", "id": request["id"], "result": result}), flush=True)


class Client:
    def __init__(self, node, token, human=False):
        self.node = node
        self.serial = 0
        self.max_frame_bytes = 0
        self.context = ""
        self.headers = {"Authorization": "Bearer " + token, "Content-Type": "application/json"}
        cookies = CookieJar()
        self.opener = build_opener(ProxyHandler({}), HTTPCookieProcessor(cookies), NoRedirect())
        if human:
            try:
                self.opener.open(Request(node.origin + "/admin/login",
                                         data=urlencode({"password": node.owner}).encode()), timeout=10).close()
            except HTTPError as exc:
                assert exc.code == 302
                exc.close()
            assert list(cookies), "admin login did not issue a cookie"
            self.headers["Origin"] = node.origin
        self.context = self.call("tools/call", {"name": "discover", "arguments": {}})["result"]["structuredContent"]["context"]

    def call(self, method, params):
        self.serial += 1
        params = dict(params)
        if self.context:
            params["_meta"] = {"io.gptadmin/context": self.context}
        body = {"jsonrpc": "2.0", "id": self.serial, "method": method, "params": params}
        req = Request(self.node.origin + "/mcp", headers=self.headers, data=json.dumps(body).encode())
        with self.opener.open(req, timeout=16) as response:
            if params.get("name") == "desktop_screen":
                assert response.headers["Cache-Control"] == "no-store"
            raw = response.read()
            if params.get("name") == "desktop_screen" and params["arguments"]["action"] == "frame":
                self.max_frame_bytes = max(self.max_frame_bytes, len(raw))
            return json.loads(raw)

    def screen(self, action, session, *, denied=False, via_panel=False, **args):
        arguments = {"machine": self.node.target, "session": session, "action": action, **args}
        if via_panel:
            body = {"target": "hub", "method": "tools/call", "name": "desktop_screen", "arguments": arguments}
            headers = dict(self.headers)
            del headers["Authorization"]  # The panel uses its password-verified cookie.
            req = Request(self.node.origin + "/admin/api/mcp/tool", headers=headers, data=json.dumps(body).encode())
            with self.opener.open(req, timeout=16) as response:
                assert response.headers["Cache-Control"] == "no-store"
                raw = response.read()
                if action == "frame":
                    self.max_frame_bytes = max(self.max_frame_bytes, len(raw))
                reply = json.loads(raw)
        else:
            reply = self.call("tools/call", {"name": "desktop_screen", "arguments": arguments})
        assert "error" not in reply, reply.get("error")
        result = reply["result"]
        assert bool(result.get("isError")) is denied, result["content"]
        payload = result["structuredContent"]
        if action != "frame":
            assert "frame" not in payload
        return payload


def settings(node, slot):
    def call(tool, args):
        value = node.api("/mcp-relay/call", {"target": "hub", "tool": tool, "arguments": args, "detail": "full"})
        return value.get("response") or value.get("result") or value
    current = call("settings_get", {})
    call("settings_set", {"expected_revision": current["revision"], "settings": {
        "preferred_slots": {node.target: {"computer_use": slot}}}})


def node_with_children(stack, root, binary, real):
    node = Hub(stack, root, "screen-fixture", binary)
    cfg = node.path / "ordered.json"
    cfg.write_text('{"node_id":"screen-fixture"}')
    fixture = node.path / "provider-fixture"
    fixture.mkdir()
    cmd = [sys.executable, "-u", str(Path(__file__).resolve()), "--fixture-child", str(fixture)]
    definitions = [{"ref": ref, "transport": "stdio", "enabled": True,
                    "command": command[0], "args": command[1:]}
                   for ref, command in (("agent-desktop", [str(real), "mcp", "--headed"] if real else cmd),
                                        ("nova", cmd))]
    spec = node.path / "shellmcp-mcp.json"
    spec.write_text(json.dumps(definitions))
    node.env.update(GPTADMIN_AUTH_MODE="writer", GPTADMIN_NODE_PEERS="{}",
                    GPTADMIN_MESH_MODE="ordered", GPTADMIN_ORDERED_CONFIG_FILE=str(cfg),
                    SHELL_HOST="127.0.0.1", SHELL_PORT="0", HB_INTERVAL_S="1", ROOTD_AUTO_UPDATE="0",
                    ADMIN_PASSWORD=node.owner, SHELLMCP_MCP_CONFIG=str(spec))
    for key in ("DISPLAY", "XAUTHORITY", "DBUS_SESSION_BUS_ADDRESS", "XDG_RUNTIME_DIR"):
        if real and key in os.environ:
            node.env[key] = os.environ[key]
    node.start()
    wait_for_writer(node)
    return node, fixture


def screen_journal(node):
    page = node.api("/admin/api/calls?" + urlencode({"machine": node.name, "tool": "desktop_screen"}))
    assert len(page["machines"]) == 1 and not page["machines"][0]["problem"] and not page["machines"][0]["off"]
    return page["calls"], page["machines"][0]["bytes"]


def disk_snapshot(node):
    # These are the documented on-disk call journal and response outbox.
    # Measure before asking /admin/api/calls to flush its gzip writer again.
    return {str(p.relative_to(node.path)): p.stat().st_size
            for directory in ("calls", "spool/outbox")
            for p in (node.path / directory).rglob("*") if p.is_file()}


def assert_no_screen_audit(audit, offset):
    with audit.open("rb") as stream:
        stream.seek(offset)
        rows = [json.loads(line) for line in stream]
    assert not [row["name"] for row in rows
                if row.get("fields", {}).get("path") == "/mcp"
                or row.get("fields", {}).get("tool") == "desktop_screen"]


def run(binary, real):
    with TemporaryDirectory(prefix="desktop-screen-contract-") as path, ExitStack() as stack:
        root = Path(path)
        if real:
            assert os.environ.get("DISPLAY"), "--agent-desktop requires a disposable X server"
            clicks = root / "physical-clicks"
            ready = root / "window-ready"
            gui = """import pathlib, sys, tkinter
root = tkinter.Tk()
root.geometry('180x180+10+10')
def record(e):
    with pathlib.Path(sys.argv[1]).open('a') as out:
        print(f'{e.x_root},{e.y_root}', file=out)
root.bind('<Button-1>', record)
root.update()
pathlib.Path(sys.argv[2]).touch()
root.mainloop()
"""
            win = subprocess.Popen([sys.executable, "-c", gui, str(clicks), str(ready)])
            stack.callback(win.wait, 10)
            stack.callback(win.terminate)
            wait("window mapped", ready.exists)
        node, fixture = node_with_children(stack, root, binary, real)
        human = Client(node, node.owner, human=True)
        tools = human.call("tools/list", {})["result"]["tools"]
        assert sum(row["name"] == "desktop_screen" for row in tools) == 1, "desktop_screen missing from /mcp tools/list"
        token = node.api("/admin/api/mcp/issue-token", {
            "client_id": "screen-agent", "access_mode": "full", "role": "client"})["access_token"]
        agent = Client(node, token)
        wait("selected Agent Desktop child catalog", lambda: agent.screen("frame", "agent").get("frame"))
        audit = node.path / "audit.jsonl"
        before = audit.stat().st_size
        storage_before = disk_snapshot(node)
        for _ in range(100 if real else 1):
            af = agent.screen("frame", "agent")["frame"]
        assert_no_screen_audit(audit, before)
        assert disk_snapshot(node) == storage_before, "Agent Desktop frames grew journal or saved answers"
        assert agent.screen("take", "agent")["controller"] == "you"
        hf = human.screen("frame", "window")["frame"]
        assert human.screen("click", "window", denied=True, frame=hf["id"], x=0, y=0)["controller"] == "agent"
        assert human.screen("take", "window")["controller"] == "you", "explicit human takeover failed"
        assert agent.screen("take", "agent")["controller"] == "person"
        assert agent.screen("click", "agent", denied=True, frame=af["id"], x=0, y=0)["controller"] == "person"
        _, bypass = node.request("/mcp-relay/call", {"target": "control:" + node.name, "tool": "mcp_call",
            "arguments": {"ref": "agent-desktop", "name": "desktop_mouse_click", "arguments": {"xy": "35,35"}}},
            token=token)
        assert "controlled by a person" in json.dumps(bypass), "ordinary provider calls must honor screen ownership"
        assert human.screen("click", "window", frame=hf["id"], x=35 if real else 0, y=35 if real else 0)["controller"] == "you"
        if real:
            wait("native Agent Desktop click", clicks.exists)
            assert clicks.read_text().splitlines() == ["35,35"]
            assert not (fixture / "clicks").exists()
        else:
            assert (fixture / "clicks").read_text().splitlines() == ["-10.000000,2.000000"]
        human.screen("click", "window", denied=True, frame=hf["id"], x=0, y=0)
        if real:
            assert clicks.read_text().splitlines() == ["35,35"]
        human.screen("release", "window")
        agent.screen("release", "agent")
        settings(node, "nova")

        journal_before, _ = screen_journal(node)
        storage_before = disk_snapshot(node)
        audit = node.path / "audit.jsonl"
        before = audit.stat().st_size
        last = None
        for _ in range(100):
            frame = human.screen("frame", "nova-window")["frame"]
            assert frame["data"] == PNG and frame["mime"] == "image/png"
            assert frame["width"] == frame["height"] == 1 and frame["id"] != last
            last = frame["id"]
        assert_no_screen_audit(audit, before)
        assert disk_snapshot(node) == storage_before, "100 frames grew journal or saved answers"
        assert screen_journal(node)[0] == journal_before
        assert human.screen("take", "nova-window")["controller"] == "you"
        human.screen("click", "nova-window", frame=last, x=0, y=0)
        expected = 1 if real else 2
        assert (fixture / "clicks").read_text().splitlines() == ["-10.000000,2.000000"] * expected
        human.screen("release", "nova-window")
        summaries, _ = screen_journal(node)
        assert len(summaries) == 3, "missing or duplicated screen sessions in the call journal"
        summary, = [row for row in summaries if row["at"] >= max(r["at"] for r in summaries)]
        assert summary["arguments"]["frames"] == 100 and summary["state"] == "completed"
        assert summary["arguments"]["started"] <= summary["arguments"]["ended"]
        assert summary["answer_bytes"] == 0
        samples = {PNG.encode(), af["data"].encode()}
        for file in node.path.rglob("*"):
            if file.is_file() and not file.is_symlink():
                content = file.read_bytes()
                assert all(sample not in content for sample in samples), "frame persisted in Node state"

        panel = human.screen("frame", "panel-window", via_panel=True)["frame"]
        assert panel["data"] == PNG
        assert human.screen("take", "panel-window", via_panel=True)["controller"] == "you"
        assert human.screen("click", "panel-window", via_panel=True, frame=panel["id"], x=0, y=0)["controller"] == "you"
        assert (fixture / "clicks").read_text().splitlines() == ["-10.000000,2.000000"] * (expected + 1)
        human.screen("release", "panel-window", via_panel=True)

        for mode, reason in (("locked", "asleep_or_locked"), ("screen", "screen_permission")):
            (fixture / "state").write_text(mode)
            assert human.screen("frame", "problems")["problem"] == reason
        (fixture / "state").write_text("input")
        human.screen("frame", "problems")
        assert human.screen("take", "problems")["problem"] == "input_permission"
        human.screen("release", "problems")

        restricted = node.api("/admin/api/mcp/issue-token", {
            "client_id": "screen-restricted", "access_mode": "readonly", "role": "client"})["access_token"]
        denied = Client(node, restricted)
        assert denied.call("tools/call", {"name": "desktop_screen", "arguments": {
            "machine": node.target, "session": "denied", "action": "frame"}})["error"]["code"] == -32003
        settings(node, "disabled")
        assert human.screen("frame", "disabled") == {"controller": "none", "problem": "slot_unavailable"}
        print("PASS /mcp: capture, click, exclusive mouse, 100 frames without persistence, permission refusals, slot selection"
              + (" (real Agent Desktop in X11, Nova protocol fixture)" if real else " (provider protocol fixtures)")
              + f"; max frame response {max(agent.max_frame_bytes, human.max_frame_bytes)} bytes")


if __name__ == "__main__":
    parser = argparse.ArgumentParser()
    parser.add_argument("node", type=Path, nargs="?")
    parser.add_argument("--agent-desktop", type=Path)
    parser.add_argument("--fixture-child", type=Path)
    ns = parser.parse_args()
    if ns.fixture_child:
        fixture_child(ns.fixture_child)
    else:
        run(ns.node, ns.agent_desktop)
