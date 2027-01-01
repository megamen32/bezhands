#!/usr/bin/env python3
"""Run the published Full as a first-time user on a disposable GitHub VM."""
from contextlib import contextmanager
import json
import os
from pathlib import Path
import platform
import re
from secrets import token_hex
import shutil
import subprocess
import sys
import tempfile
from urllib.parse import urlsplit

from stranger_mcp import HTTP, connect, expect, login

ROOT = Path(__file__).resolve().parents[3]
sys.path.insert(0, str(ROOT / "scripts"))
from live_canary_native import exact_stdout

DOC = ROOT / "docs/STRANGER_INSTALL_ACCEPTANCE.md"
ROUTE_DOC = ROOT / "docs/STRANGER_HTTPS.md"
ROUTE_DRIVER = Path(__file__).with_name("stranger_https.sh")
REPORT = Path("stranger-install-report.md")
STAGES = (
    "published_full", "independent_https_route", "runner", "install", "https",
    "login", "mcp_oauth", "shell", "stdio_add", "stdio_call", "revoke", "uninstall",
)
SITE_INSTALL = "curl -fsSL https://became.bezrabotnyi.com/install.sh | bash"


class Report:
    def __init__(self, os_name):
        self.os_name = os_name
        self.results = {stage: "NOT RUN" for stage in STAGES}
        self.flush()

    def flush(self):
        questions = DOC.read_text().split("## Что пока приходится угадывать", 1)[1]
        rows = [f"| {stage} | {state} |" for stage, state in self.results.items()]
        REPORT.write_text("\n".join([
            f"# BezHands — published Full newcomer journey ({self.os_name})", "",
            "| Step | Result |", "| --- | --- |", *rows, "",
            "## Что пока приходится угадывать", questions,
        ]))

    @contextmanager
    def step(self, stage):
        self.results[stage] = "STARTED"
        self.flush()
        try:
            yield
        except Exception as error:
            # Raw process output, paths, response JSON and exception values may contain credentials.
            reason = str(error) if type(error) is RuntimeError else type(error).__name__
            self.results[stage] = "FAIL — " + reason
            self.flush()
            print(f"::error title={stage}::{reason}", file=sys.stderr)
            raise
        else:
            if self.results[stage] == "STARTED":
                self.results[stage] = "PASS"
            self.flush()


def command(argv, *, env=None, timeout=30, check=True):
    proc = subprocess.run(argv, env=env, stdin=subprocess.DEVNULL, capture_output=True,
                          text=True, timeout=timeout)
    if check and proc.returncode:
        # Never include arguments or logs from the install, adapter or product.
        raise RuntimeError(f"command exited with status {proc.returncode}; see step and newcomer notes")
    return proc


def latest_full():
    versions = command(["gh", "api", "--paginate", "repos/megamen32/bezhands/releases?per_page=100",
                        "--jq", '.[] | select(.draft == false and .prerelease == false) | .tag_name'],
                       timeout=90).stdout.splitlines()
    numbers = [int(tag[1:]) for tag in versions if re.fullmatch(r"v[1-9][0-9]*", tag)]
    expect(numbers, "no stable numeric Full release found")
    return f"v{max(numbers)}"


def runner_env(os_name, parent, uid):
    expect(parent.get("GITHUB_ACTIONS") == "true" and parent.get("RUNNER_ENVIRONMENT") == "github-hosted",
           "requires a disposable GitHub-hosted VM")
    allowed = {"PATH", "HOME", "USER", "LOGNAME", "TMPDIR", "LANG", "LC_ALL", "XDG_RUNTIME_DIR",
               "DBUS_SESSION_BUS_ADDRESS"}
    env = {key: value for key, value in parent.items() if key in allowed}
    if os_name == "Linux":
        expect(Path("/proc/1/comm").read_text().strip() == "systemd" and
               Path("/sys/fs/cgroup/cgroup.controllers").is_file(), "Ubuntu VM needs systemd and cgroup v2")
        env.setdefault("XDG_RUNTIME_DIR", f"/run/user/{uid}")
        command(["systemctl", "--user", "show-environment"], env=env)
    else:
        expect(os_name == "Darwin", "only Ubuntu and macOS have a Full journey adapter")
        command(["launchctl", "print", f"gui/{uid}"], env=env)
    return env


def installed_version(cli, env):
    version = json.loads(command([cli, "--json", "version"], env=env).stdout)["version"]
    match = re.fullmatch(r"v?([0-9]+(?:\.[0-9]+)*)", version)
    expect(match is not None, "installed version is not a stable version")
    return "v" + match.group(1).replace(".", "")


def origin_from(url):
    parsed = urlsplit(url)
    expect(parsed.scheme == "https" and parsed.hostname and not parsed.username and not parsed.password
           and parsed.path in ("", "/") and not parsed.query and not parsed.fragment,
           "bezhands urls did not give a plain public HTTPS origin")
    return parsed._replace(path="").geturl()


def password_from(filename):
    # Setup points to this one entry. No other credential is passed to the remote client.
    fields = (line.partition("=") for line in Path(filename).read_text().splitlines())
    values = [value.strip().strip("\\\"'") for key, separator, value in fields
              if separator and key == "ADMIN_PASSWORD"]
    expect(len(values) == 1 and values[0], "no initial admin password at the location reported by BezHands")
    return values[0]


def service_present(os_name, env, uid):
    if os_name == "Linux":
        result = command(["systemctl", "--user", "show", "gptadmin-hub.service", "--property=LoadState", "--value"],
                         env=env, check=False)
        expect(result.stdout.strip() in {"loaded", "not-found"}, "cannot verify the systemd service state")
        return result.stdout.strip() == "loaded"
    command(["launchctl", "print", f"gui/{uid}"], env=env)
    return command(["launchctl", "print", f"gui/{uid}/com.gptadmin.hub"], env=env, check=False).returncode == 0


def child_result(value, marker):
    if isinstance(value, dict):
        if value.get("isError") is True:
            return False
        return (value.get("type") == "text" and value.get("text") == marker
                or any(child_result(value[key], marker) for key in ("content", "structuredContent", "result", "response")
                       if key in value))
    if isinstance(value, list):
        return any(child_result(row, marker) for row in value)
    return False


def journey(report, os_name, env, release, state, uid):
    run_key = "newcomer-" + token_hex(12)
    home = Path(env["HOME"])
    cli = home / ".local/bin/bezhands"
    installed = home / ".local/share/gptadmin"
    config = home / ".config/gptadmin"
    route_started = False
    install_started = False
    try:
        with report.step("install"):
            expect(not any(path.exists() for path in (cli, installed, config)) and
                   not shutil.which("bezhands"), "runner already has BezHands")
            # No TTY on Actions. Do not start the product's hosted default FRP before the approved route.
            bootstrap = {**env, "GPTADMIN_SETUP_TUNNEL": "none", "GPTADMIN_INSTALL_ROLE": "full"}
            install_started = True
            command(["bash", "-o", "pipefail", "-c", SITE_INSTALL], env=bootstrap, timeout=720)
            expect(installed_version(cli, env) == release, "site command did not install the newest stable Full")
            expect(service_present(os_name, env, uid), "installed hub service not found")
        with report.step("https"):
            route_started = True
            command(["bash", ROUTE_DRIVER, "start", state], env=env, timeout=240)
            urls = json.loads(command([cli, "urls", "--all", "--json"], env=env).stdout)
            origin = origin_from(urls["public_hub_url"])
            targets = [row["name"] for row in urls["endpoints"]
                       if row.get("kind") == "shellmcp" and row.get("status") == "online"]
            expect(len(targets) == 1 and re.fullmatch(r"shell:[a-zA-Z0-9_.-]+", targets[0]),
                   "bezhands urls did not identify one online local client")
            target, = targets
            http, browser = HTTP(origin), HTTP(origin, browser=True)
            http.send("GET", "/healthz", 200)  # standard certificate and hostname verification
        with report.step("login"):
            login(browser, password_from(urls["env_file"]))
        with report.step("mcp_oauth"):
            mcp = connect(http, browser, run_key)
            control = connect(http, browser, run_key + "-control")
        with report.step("shell"):
            marker = token_hex(16)
            result = mcp.tool(target, "shell_exec", {"cmd": "printf %s " + marker, "timeout": 5})
            expect(exact_stdout(result) == marker, "successful command stdout did not match the fresh marker")
        with report.step("stdio_add"):
            fixture = state / "newcomer_child.py"
            shutil.copyfile(Path(__file__).with_name("stranger_child.py"), fixture)
            command([cli, "mcp", "add", run_key, "--", sys.executable, "-u", fixture], env=env, timeout=60)
        with report.step("stdio_call"):
            marker = token_hex(16)
            result = mcp.tool(f"mcp:{target}:{run_key}", "echo_marker", {"marker": marker})
            expect(child_result(result, marker), "stdio child did not return this call's marker")
        with report.step("revoke"):
            mcp.revoke(browser, run_key)
            expect("exec" in {row["name"] for row in control.rpc("tools/list", {})["tools"]},
                   "independent OAuth control connection no longer works")
    finally:
        if install_started and (route_started or cli.exists()):
            with report.step("uninstall"):
                # Clean up both resources even when one cleanup command fails.
                try:
                    if route_started:
                        command(["bash", ROUTE_DRIVER, "stop", state], env=env, timeout=120)
                finally:
                    expect(cli.exists(), "installation did not leave an uninstall CLI")
                    command([cli, "uninstall"], env=env, timeout=120)
                    expect(not any(path.exists() for path in (cli, installed, config)),
                           "uninstall left the CLI, installation directory or settings")
                    expect(not service_present(os_name, env, uid), "uninstall left the hub service")


def main():
    os_name, uid = platform.system(), os.getuid()
    report = Report(os_name)
    try:
        with report.step("published_full"):
            release = latest_full()
            report.results["published_full"] = "PASS — " + release
        with report.step("independent_https_route"):
            expect(ROUTE_DOC.is_file() and ROUTE_DRIVER.is_file(),
                   "no documented public HTTPS route without a domain or owner infrastructure; see newcomer notes")
        with report.step("runner"):
            env = runner_env(os_name, os.environ, uid)
        with tempfile.TemporaryDirectory(prefix="bezhands-newcomer-") as directory:
            journey(report, os_name, env, release, Path(directory), uid)
    except Exception:
        return 1
    return 0


if __name__ == "__main__":
    sys.exit(main())
