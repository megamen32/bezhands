#!/usr/bin/env python3
"""A stranger's whole path through the latest published BezHands release.

Everything below is what a person is told on the landing page and by the
product itself: the site command exactly as written, the installer's questions
answered with their defaults (Full, the automatic address, continue), the
/connect page, the hub's own sign-in and consent screens, ``bezhands mcp
add``, the «Подключения» screen and ``bezhands uninstall``. The MCP client is
the official MCP Inspector, the machine has no domain of its own and the whole
path runs as an ordinary user without sudo.

The report (Markdown on stdout and ``stranger-report.json`` in the work
directory) names the step that broke and lists what a newcomer has to guess.

Usage: python3 stranger_path.py [--work DIR] [--diagnose-project-relay vBUILD]
Only the standard library is imported here; Playwright is imported when the
first browser step runs.
"""
import argparse
import datetime
import fcntl
import html
import json
import os
import platform
import pty
import re
import select
import shutil
import signal
import socket
import struct
import subprocess
import sys
import termios
import threading
import time
import urllib.error
import urllib.request
from pathlib import Path

INSPECTOR_VERSION = '2.21.0'
INSPECTOR = ['npx', '--yes', '@modelcontextprotocol/inspector@' + INSPECTOR_VERSION, '--cli']
README_COMMAND = 'curl -fsSL https://became.bezrabotnyi.com/install.sh | bash'
# The README links to Install Paths for the GitHub fallback.
GITHUB_COMMAND = 'curl -s https://raw.githubusercontent.com/megamen32/bezhands/main/deploy/install.sh | bash'
ROUTES = {'site': 'команда с сайта', 'github': 'скрипт с GitHub, потому что сайт не ответил',
          'blocked': 'установка не начата'}
HTTPS_BLOCKER = (
    'В docs/ru/TUNNELS_DOCS.md описан существующий Cloudflare Quick Tunnel без домена '
    'и ретранслятора проекта, но независимый проход на опубликованном Full не подтверждён. '
    'TLS завершает Cloudflare, адрес временный, гарантий доступности и SSE нет. '
    'Обычный прогон не запускает внешний туннель; хостинговый FRP не заменяет независимую приёмку.'
)
CONNECTION = 'inspector-stranger'   # the name a person types on the consent screen
CHILD = 'stranger-child'
CHILD_SERVER = '''#!/usr/bin/env python3
# The smallest MCP server: one tool, one line of JSON per request.
import json, sys
TOOLS = [{"name": "hello", "description": "Answers with the text it was given.",
          "inputSchema": {"type": "object", "properties": {"text": {"type": "string"}}, "required": ["text"]}}]
for line in sys.stdin:
    request = json.loads(line)
    method = request.get("method")
    if request.get("id") is None:
        continue
    if method == "initialize":
        result = {"protocolVersion": "2025-03-26", "capabilities": {"tools": {}},
                  "serverInfo": {"name": "stranger-child", "version": "1"}}
    elif method == "tools/list":
        result = {"tools": TOOLS}
    elif method == "tools/call":
        result = {"content": [{"type": "text", "text": "hello " + request["params"]["arguments"].get("text", "")}],
                  "isError": False}
    else:
        result = {}
    print(json.dumps({"jsonrpc": "2.0", "id": request["id"], "result": result}), flush=True)
'''


class StepFailure(Exception):
    """A step of the path did not do what the product promises a person."""

    def __init__(self, message, go_on=False):
        super().__init__(message)
        self.go_on = go_on   # the README gives a way round: the next steps take it, the run still fails


class NotYet(LookupError):
    """The thing is not there yet; it may appear in a moment."""


# ===== Decisions (pure) =====

def parse_public_url(text):
    """The public address the installer gives a person. Pure.

    The published installer ends with "Hub URL: <address>"; from 1280 it says "Откройте <address>/connect"."""
    found = re.search(r'Откройте (https://\S+)/connect', text) or re.search(r'Hub URL: (https://\S+)', text)
    if not found:
        no_address = ('Готово, но адреса в интернете' in text or 'Hub URL: —' in text)
        raise StepFailure('the installer gave no public address' + (' (it says the server has no address yet)' if no_address else ''))
    return found.group(1).rstrip('.,;')


def is_connect_page(body):
    """Whether the hub's /connect page answered: the Russian guide from 1280 or the English page published before. Pure."""
    return 'Подключите свой ИИ' in body or 'Connect to BezHands' in body


def mcp_address_of(page_text):
    """The MCP address the /connect page gives a person, and whether the page is the published English one. Pure.

    The published page shows only the Hub URL and keeps the MCP address in its data block; the guide has a copy button."""
    shown = set(re.findall(r'data-copy="(https://[^"]+/mcp)"', page_text))
    if shown:
        if len(shown) != 1:
            raise StepFailure(f'the connect page shows {len(shown)} different MCP addresses')
        return shown.pop(), False
    block = re.search(r'id="connection-data">(.*?)</script>', page_text, re.S)
    try:
        return json.loads(html.unescape(block.group(1)))['mcp_endpoint'], True
    except (AttributeError, ValueError, KeyError, TypeError) as error:
        raise StepFailure('the connect page shows no MCP address') from error


def public_log(text):
    """An installer log that may be published with the run: credentials and long machine values hidden. Pure."""
    return redact(re.sub(r'[A-Za-z0-9_-]{32,}', '[hidden]', str(text)))


def journal(unit, lines=400):
    """What a user service wrote to the journal during this walk; '' where there is no journal. Effect."""
    try:
        return subprocess.run(['journalctl', '--user', '-u', unit, '-n', str(lines), '--no-pager', '--quiet'],
                              capture_output=True, text=True, timeout=60).stdout
    except (OSError, subprocess.TimeoutExpired):
        return ''


EXCHANGES = []   # every MCP client exchange of this run: (tool, exit code, stdout, stderr)


def exchanges_log(exchanges):
    """The MCP client's exchanges as one text that may be published. Pure."""
    blocks = [f'$ inspector → {tool} (exit {code})\n{out.strip()}\n{err.strip()}' for tool, code, out, err in exchanges]
    return public_log('\n\n'.join(blocks)) + '\n'


def env_value(text, key, default=None):
    """One value of the settings file, the way a person reads it with grep. Pure."""
    for row in text.splitlines():
        name, separator, value = row.partition('=')
        if separator and name.strip() == key:
            return value.strip().strip('"\'')
    if default is None:
        raise StepFailure(f'{key} is not in the settings file')
    return default


def redact(text):
    """Hide credential values; a report is public. Pure."""
    text = re.sub(r'(?i)((?:password|token|secret|key|verifier)["\']?\s*[=:]\s*["\']?)([^\s"\'`,;&|)]+)',
                  r'\1[hidden]', str(text))
    return re.sub(r'([?&]code=)([^&\s]+)', r'\1[hidden]', text)


def tail(text, size=600):
    """The end of a log, on one line. Pure."""
    return redact(' ⏎ '.join(str(text).strip().splitlines()[-40:]))[-size:]


def notices(page):
    """What the panel explains on this screen, on one line. Pure."""
    return cell(' '.join(page.locator('.v2-notice').all_inner_texts()), 200)


def cell(text, size=400):
    """One Markdown table cell. Pure."""
    return redact(' '.join(str(text).split())).replace('|', '\\|').replace('⏎', '·')[:size]


def result_of(envelope):
    """The tool result inside an Inspector ``--format json`` envelope. Pure."""
    return envelope.get('result', envelope) if isinstance(envelope, dict) else {}


def facade(call, tool, arguments):
    """Call a hub tool; once it may only ask for the instruction context. Pure."""
    result = result_of(call(tool, arguments))
    details = result.get('structuredContent') or {}
    asked = details.get('executed') is False and details.get('context') \
        and (details.get('error') or {}).get('code') == 'instructions_required'
    if result.get('isError') and asked:
        result = result_of(call(tool, {**arguments, 'context': details['context']}))
        details = result.get('structuredContent') or {}
    if result.get('isError'):
        raise StepFailure(f'{tool} refused: {redact(json.dumps(details or result, ensure_ascii=False)[:400])}')
    return details


def call_code(target, tool, arguments):
    """JavaScript for the hub's exec tool: one call to one target. Pure."""
    return 'return await mcp.call(%s);' % ', '.join(json.dumps(part, ensure_ascii=False) for part in (target, tool, arguments))


def rows_of(details):
    return [row for row in (details.get('servers') or []) if isinstance(row, dict)]


def machine_name(row):
    """The machine's own name behind a discover row. Pure."""
    return str(row.get('target_title') or row.get('name') or '').removeprefix('Shell: ')


def find_host(details):
    """This machine among the discover rows, online: by its full id or by the short route hint the hub gives. Pure."""
    rows = rows_of(details)
    seen = ', '.join(f"{row.get('server_id')} {row.get('status')}" for row in rows) or 'no rows'
    for row in rows:
        server_id = str(row.get('server_id', ''))
        if (server_id.startswith('shell:') or re.fullmatch(r'h[0-9a-f]{12}', server_id)) and row.get('status', 'online') == 'online':
            return server_id
    raise StepFailure('discover lists no online machine of this hub; rows: ' + redact(seen))


def find_child(details, host, name):
    """The address of a child MCP server among the discover rows: its full id or the hint the hub gives. Pure."""
    wanted = f'mcp:{host}:{name}'
    machine = next((row for row in rows_of(details) if row.get('server_id') == host), {})
    for row in rows_of(details):
        on_machine = wanted in (row.get('server_id'), row.get('id'), row.get('target')) \
            or str(row.get('server_id', '')).startswith(f'mcp:{host}:') or row.get('host') == machine_name(machine) != ''
        if on_machine and name in (row.get('name'), row.get('label'), row.get('target_title'), (row.get('meta') or {}).get('child_ref')):
            return row['server_id'] or wanted
    raise NotYet(f'discover does not list the child {name} on {host}')


def command_result(details):
    """What shell_exec answered, inside the exec answer. Pure."""
    command = details.get('result') or {}
    # A run that went well says so with status completed (a receipt says ok) and the exit code; only a refusal carries executed.
    done = details.get('status') == 'completed' or details.get('ok') is True
    if not done or details.get('ok') is False or details.get('executed') is False \
            or command.get('returncode') != 0 or command.get('ok') is False:
        raise StepFailure('the command did not run: ' + redact(json.dumps(details, ensure_ascii=False)[:400]))
    return command


def perform(name, step, world, clock=time.monotonic):
    """One step with its verdict; the report survives any failure. Pure in its decisions."""
    started = clock()
    row = {'step': name, 'status': 'passed', 'evidence': ''}
    try:
        row['evidence'] = str(step(world) or '')
    except Exception as error:
        row['status'] = 'failed'
        row['error'] = redact(str(error) if isinstance(error, StepFailure) else f'{type(error).__name__}: {error}')
        if getattr(error, 'go_on', False):
            row['go_on'] = True
    row['seconds'] = round(clock() - started, 1)
    return row


def run_scenario(steps, world, clock=time.monotonic):
    """Steps run in order while what each needs passed (a failure with a way round counts as passed); the last one always runs."""
    rows = []
    for index, (name, step) in enumerate(steps):
        if index < len(steps) - 1 and not ready(rows, name):
            rows.append({'step': name, 'status': 'skipped', 'seconds': 0, 'evidence': '', 'error': 'an earlier step failed'})
            continue
        rows.append(perform(name, step, world, clock))
    return rows


# The steps that name what they need; every other step needs all the earlier ones to pass.
NEEDS = {'call_child_mcp': ('add_child_mcp',), 'revoke_and_verify': ('login_and_connect_mcp',)}


def ready(rows, name):
    """Pure: whether a step may run on the rows before it; a failure with a way round counts as passed."""
    failed = {row['step'] for row in rows if row['status'] != 'passed' and not row.get('go_on')}
    return not (failed & set(NEEDS[name]) if name in NEEDS else failed)


def exit_code(rows):
    return 0 if all(row['status'] == 'passed' for row in rows) else 1


MARK = {'passed': '✅', 'failed': '🔴', 'skipped': '⏭'}


def render_report(rows, guesses, meta):
    """Markdown for the job summary. Pure."""
    lines = [f"# Путь новичка через BezHands — {meta['date']}, {meta['platform']}", '',
             f"Последний опубликованный выпуск ({meta['release']}), {ROUTES[meta['route']]}, без своего домена, "
             'от обычного пользователя без sudo.', '']
    if meta.get('relay_diagnostic'):
        lines += ['**Диагностика через FRP проекта; не подтверждает независимый путь.**',
                  f"Ожидался опубликованный выпуск `{meta['expected_release']}`.", '']
    lines += ['| Шаг | Итог | Секунды | Что увидел новичок |', '|---|---|---|---|']
    for row in rows:
        lines.append(f"| {row['step']} | {MARK[row['status']]} {row['status']} | {row['seconds']} | {cell(row.get('error') or row.get('evidence'))} |")
    lines += ['', '## О чём новичку приходится догадываться', '']
    lines += [f'- **{step}**: {text}' for step, text in guesses.items()] or ['- в этом прогоне не обнаружено']
    lines += ['', '## Как читать прогон', '',
              '- Обычный прогон не создаёт внешний туннель и не начинает установку до независимой приёмки.',
              '- Историческая диагностика FRP: команда из README под терминалом, на все вопросы нажат Enter.',
              '- MCP-клиент — официальный MCP Inspector (зависимость только этого теста, не продукта).',
              '- Машина без открытой сессии: linger для пользователя включён заранее, на рабочем столе это делает сама сессия.']
    return '\n'.join(lines) + '\n'


# ===== Effects =====

def run_text(argv, timeout=120, cwd=None):
    """Run a command, return (exit code, its output). Effect."""
    try:
        done = subprocess.run(argv, capture_output=True, text=True, timeout=timeout, cwd=cwd)
    except subprocess.TimeoutExpired as error:
        raise StepFailure(f'{" ".join(map(str, argv))} did not finish in {timeout}s') from error
    return done.returncode, (done.stdout or '') + (done.stderr or '')


def under_terminal(command, cwd, timeout):
    """Run the site command in a terminal, pressing Enter at every question (the recommended answer).
    The terminal is the child's controlling one: the installer reads its answers from /dev/tty. Effect."""
    pid, master = pty.fork()
    if pid == 0:   # the new session leader
        try:
            os.close(master)   # the child keeps only its own side of the terminal
        except OSError:
            pass
        try:
            os.chdir(cwd)
            os.execvp('bash', ['bash', '-c', command])
        finally:
            os._exit(127)
    fcntl.ioctl(master, termios.TIOCSWINSZ, struct.pack('HHHH', 45, 180, 0, 0))

    def ended():
        """The exit status once the child has ended, else None."""
        done, status = os.waitpid(pid, os.WNOHANG)
        return status if done else None

    stop = threading.Event()

    def press_enter():
        while not stop.is_set():
            try:
                os.write(master, b'\n')
            except OSError:
                return
            stop.wait(2)

    presser = threading.Thread(target=press_enter, daemon=True)
    presser.start()
    deadline, last_data, chunks, status = time.monotonic() + timeout, time.monotonic(), [], None
    while status is None or time.monotonic() < last_data + 3:
        if status is None:
            status = ended()
            if status is None and time.monotonic() > deadline:
                os.kill(pid, signal.SIGKILL)
                status = os.waitpid(pid, 0)[1]
                break
        if not select.select([master], [], [], 1)[0]:
            continue
        try:
            data = os.read(master, 65536)
        except OSError:
            break   # nobody holds the other side of the terminal any more
        if not data:
            break
        chunks.append(data)
        last_data = time.monotonic()
    stop.set()
    presser.join(timeout=5)
    os.close(master)
    while status is None and time.monotonic() < deadline:   # it let go of the terminal before ending
        time.sleep(1)
        status = ended()
    if status is None:
        os.kill(pid, signal.SIGKILL)
        status = os.waitpid(pid, 0)[1]
    return os.waitstatus_to_exitcode(status), b''.join(chunks).decode('utf-8', 'replace')


def https_get(url, timeout=20):
    """Status and text of a public page; a network failure raises. Effect."""
    request = urllib.request.Request(url, headers={'User-Agent': 'bezhands-stranger-path'})
    try:
        with urllib.request.urlopen(request, timeout=timeout) as answer:
            return answer.status, answer.read().decode('utf-8', 'replace')
    except urllib.error.HTTPError as error:
        return error.code, error.read().decode('utf-8', 'replace')


def wait_for(probe, seconds, every=5):
    """Ask until the answer arrives; NotYet means "soon", anything else is final. Effect."""
    deadline = time.monotonic() + seconds
    while True:
        try:
            return probe()
        except StepFailure:
            raise
        except LookupError as error:
            if time.monotonic() > deadline:
                raise StepFailure(f'{error} (waited {seconds}s)') from error
            time.sleep(every)


def use_stub_opener(directory):
    """The Inspector "opens" the sign-in page with xdg-open; the browser here is the headless one. Effect."""
    stub = Path(directory) / 'bin'
    stub.mkdir(parents=True, exist_ok=True)
    opener = stub / 'xdg-open'
    opener.write_text('#!/bin/sh\n# The real browser is the headless one the script drives.\nprintf "%s\\n" "$*" >> "$STRANGER_OPENED"\n')
    opener.chmod(0o755)
    os.environ['PATH'] = f'{stub}{os.pathsep}{os.environ["PATH"]}'
    os.environ.setdefault('STRANGER_OPENED', str(Path(directory) / 'opened.txt'))


class Inspector:
    """One run of the MCP Inspector CLI; stdout and stderr are read while it runs."""

    def __init__(self, mcp_url, tool, arguments, login):
        argv = [*INSPECTOR, '--transport', 'http', '--server-url', mcp_url, '--method', 'tools/call',
                '--tool-name', tool, '--tool-args-json', json.dumps(arguments), '--format', 'json']
        env = dict(os.environ)
        if login:   # no terminal here: allow the sign-in anyway and trace the authorization address
            env['MCP_AUTO_OPEN_ENABLED'] = 'true'
            argv.append('--oauth-debug')
        else:
            argv.append('--stored-auth-only')
        self.tool = tool
        self.process = subprocess.Popen(argv, stdin=subprocess.DEVNULL, stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True, env=env)
        self.out, self.err = [], []
        self.readers = []
        for stream, sink in ((self.process.stdout, self.out), (self.process.stderr, self.err)):
            reader = threading.Thread(target=lambda stream=stream, sink=sink: sink.extend(stream), daemon=True)
            reader.start()
            self.readers.append(reader)

    def wait_for(self, prefix, timeout):
        """The first stderr line that starts with prefix, without the prefix. Effect."""
        def found():
            return next((line[len(prefix):].strip() for line in list(self.err) if line.startswith(prefix)), None)
        deadline = time.monotonic() + timeout
        while time.monotonic() < deadline and self.process.poll() is None and found() is None:
            time.sleep(0.5)
        answer = found()
        if answer is None:
            raise StepFailure(f'the MCP client did not print "{prefix}": {tail("".join(self.err))}')
        return answer

    def finish(self, timeout):
        try:
            code = self.process.wait(timeout=timeout)
        except subprocess.TimeoutExpired:
            self.process.kill()
            raise StepFailure(f'the MCP client did not finish in {timeout}s: {tail("".join(self.err))}')
        for reader in self.readers:
            reader.join(timeout=10)
        out, err = ''.join(self.out), ''.join(self.err)
        EXCHANGES.append((self.tool, code, out, err))
        return code, out, err

    def envelope(self, timeout=300):
        """The parsed stdout envelope; exit 5 is a tool error whose payload is still read. Effect."""
        code, out, err = self.finish(timeout)
        if code not in (0, 5):
            raise StepFailure(f'the MCP client exited {code}: {tail(err)}')
        try:
            envelope = json.loads(out)
        except ValueError as error:
            raise StepFailure(f'the MCP client printed no JSON (exit {code}): {tail(out or err)}') from error
        if code == 5 and not result_of(envelope).get('isError'):
            raise StepFailure(f'the MCP client refused the tool (exit 5): {tail(err)}')
        return envelope


class World:
    """What the steps share: paths, the addresses, one browser and the guesses."""

    def __init__(self, work):
        self.work = Path(work).resolve()
        self.home = Path.home()
        self.cli = self.origin = self.mcp_url = self.password = self.host = self.child_target = None
        self.port = 9001
        self.release = 'unknown'
        self.expected_release = None
        self.route = 'site'   # which installer command the README showed the way to
        self.guesses = {}
        self._playwright = self._page = None

    def guess(self, step, text):
        self.guesses[step] = text

    def call(self, tool, arguments):
        return Inspector(self.mcp_url, tool, arguments, login=False).envelope()

    def attempt(self, tool, arguments):
        """Raw exit code, stdout and stderr: for proving a call is refused."""
        return Inspector(self.mcp_url, tool, arguments, login=False).finish(300)

    def page(self):
        """The person's browser: one headless page for every screen. Effect."""
        if self._page is None:
            from playwright.sync_api import sync_playwright   # imported here: the pure parts need no browser
            self._playwright = sync_playwright().start()
            self._page = self._playwright.chromium.launch().new_context().new_page()
        return self._page

    def close(self):
        if self._playwright is not None:
            self._playwright.stop()


def open_page(page, url, attempts=3):
    """Open a page as a person who waits and reloads when the public address is slow. Effect."""
    for attempt in range(attempts):
        try:
            return page.goto(url, wait_until='domcontentloaded', timeout=90000)
        except Exception:   # the relay route answers slowly from some runners; the last attempt re-raises
            if attempt == attempts - 1:
                raise
            time.sleep(10)


def sign_in(page, password):
    """Enter the administrator password if the hub asks for it. Effect."""
    field = page.locator('input[name="password"]')
    try:
        field.first.wait_for(timeout=15000)
    except Exception:
        return   # already signed in
    field.first.fill(password)
    page.locator('button[type="submit"]').first.click()
    try:
        field.first.wait_for(state='hidden', timeout=60000)
    except Exception as error:
        raise StepFailure('the password was not accepted: ' + tail(page.inner_text('body'))) from error


def approve_in_browser(world, url):
    """Sign in and confirm the new connection, as the person does. Effect."""
    page = world.page()
    open_page(page, url)
    sign_in(page, world.password)
    confirm = page.locator('button[type="submit"]:has-text("Подтвердить и подключить")')
    try:
        confirm.wait_for(timeout=60000)
        # Explicit application consent for this disposable installation only.
        # Leave delegation untouched; it is not needed to exercise the client.
        page.locator('input[name="first_choice"][value="profile"]').check()
        page.locator('select[name="existing_profile"]').select_option(label='Полный доступ владельца')
        fleet_ack = page.locator('input[name="existing_fleet_ack"]')
        if fleet_ack.is_visible():
            fleet_ack.check()
        alias = page.locator('input[name="connection_alias"]')
        if alias.count():
            alias.fill(CONNECTION)
        confirm.click()
        page.wait_for_url(lambda address: '/oauth/callback' in address, timeout=60000)
    except Exception as error:
        raise StepFailure('the consent screen did not finish: ' + tail(page.inner_text('body'))) from error


def leftover_services():
    """BezHands services the service manager still knows. Effect."""
    if sys.platform == 'linux':
        code, output = run_text(['systemctl', '--user', 'list-units', '--all', '--no-legend', '--plain'], timeout=60)
        if code != 0:
            raise StepFailure('systemctl --user did not answer: ' + tail(output))
        return [row.strip() for row in output.splitlines() if re.search(r'gptadmin|bezhands|shellmcp|frpc|cloudflared', row, re.I)]
    if sys.platform == 'darwin':
        return [row.strip() for row in run_text(['launchctl', 'list'], timeout=60)[1].splitlines() if re.search(r'gptadmin|bezhands', row, re.I)]
    return []


def port_open(port):
    try:
        socket.create_connection(('127.0.0.1', port), timeout=3).close()
        return True
    except OSError:
        return False


# ===== Steps =====

def site_answer():
    """What the address inside the site command answers from this machine. Effect."""
    url = re.search(r'https://\S+', README_COMMAND).group(0)
    code, output = run_text(['curl', '-sS', '-m', '20', '-w', '\n%{http_code} in %{time_total}s', url], timeout=40)
    if code != 0:
        return f'{url} does not answer from this machine: curl exit {code} {output.strip()}'
    body, _, stats = output.rpartition('\n')
    first = next((line for line in body.splitlines() if line.strip()), '')
    return f'{url} answers {stats}, {len(body)} bytes, first line «{first[:60]}»'


def installer_failure(code, output):
    """Pure: why an installer command gave a person nothing, or None when it printed the public address.

    The second half of what the command prints is the shell script's constant usage text; the installer's own last
    words come before it."""
    if code != 0:
        return f'the installer exited {code}'
    try:
        parse_public_url(output)
    except StepFailure as error:
        return f'{error}: {tail(output.split("BezHands CLI установлен")[0], 900)}'
    return None


def learn_installation(world, output):
    """What the installer left: the address, the password, the port, the command, the version. Reads only."""
    world.origin = parse_public_url(output)
    settings = (world.home / '.config/gptadmin/gptadmin.env').read_text()
    world.password = env_value(settings, 'ADMIN_PASSWORD')
    world.port = int(env_value(settings, 'HUB_PORT', '9001'))
    world.cli = shutil.which('bezhands') or str(world.home / '.local/bin/bezhands')
    if not Path(world.cli).is_file():
        raise StepFailure('the bezhands command is not where the installer puts it')
    version, output_version = run_text([world.cli, 'version', '--json'], timeout=120)
    try:
        world.release = 'v' + str(json.loads(output_version)['version']).lstrip('v')
    except (ValueError, KeyError, TypeError):
        world.release = next((f'v{found.lstrip("v")}' for found in re.findall(r'BezHands (\S+)', output_version)), f'exit {version}')


def install(world):
    """The landing-page command as written; when the landing host is away, the way round the README gives."""
    started = time.monotonic()
    code, output = under_terminal(README_COMMAND, cwd=world.work, timeout=15 * 60)
    seconds = time.monotonic() - started
    (world.work / 'install.log').write_text(public_log(output))
    away = installer_failure(code, output)
    if away:
        # A failed download leaves bash an empty script: exit 0 and not a word.
        away = (f'the site command installed nothing ({away}; it ran {seconds:.0f} s and exited {code}, '
                f'printed {len(output.strip())} characters; {site_answer()})')
        code, output = under_terminal(GITHUB_COMMAND, cwd=world.work, timeout=15 * 60)
        (world.work / 'install-github.log').write_text(public_log(output))
        if again := installer_failure(code, output):
            raise StepFailure(f'{away}; the GitHub script the README names for this case installed nothing too ({again}): {tail(output)}')
        world.route = 'github'
        world.guess('install, сайт не ответил', 'Запасную команду нужно искать в Install Paths по ссылке из README. '
                    'Код выхода всего конвейера не говорит, установился ли BezHands: проверяйте последние строки и наличие команды.')
    try:
        learn_installation(world, output)
    except StepFailure as error:
        raise StepFailure(f'{away}; then {error}' if away else str(error)) from error
    problems = []
    if away:
        problems.append(f'{away}. Install Paths gives a GitHub fallback; the rest of this run took it')
    if world.expected_release and world.release != world.expected_release:
        problems.append(f'expected published {world.expected_release}, but the installer reported {world.release}')
    if problems:
        raise StepFailure('; '.join(problems), go_on=True)
    if re.search(r'Hub URL: https://', output):
        world.guess('install, адрес', 'Установщик называет адрес «Hub URL», документация — «Server URL», а страницу, '
                    'куда идти (<адрес>/connect), не называет: только «Завершите OAuth-подключение через страницу Hub».')
    world.guess('install', 'Пароль администратора установщик не показывает: он пишет, в каком файле лежит строка '
                'ADMIN_PASSWORD; без sudo установка идёт «для одного пользователя», и об этом говорит одна строка в начале.')
    return f'{world.release}, адрес {world.origin}'


def public_address(world):
    """The address the installer promised answers from the internet, as the /connect page says."""

    def answers():
        try:
            status, body = https_get(world.origin + '/connect')
        except OSError as error:   # the tunnel is still coming up
            raise NotYet(f'the public address does not answer yet: {error}') from error
        if status != 200 or not is_connect_page(body):
            raise NotYet(f'the /connect page answered {status}')
        return True

    wait_for(answers, 180)
    return f'{world.origin}/connect answers over the internet'


def connect_page(world):
    """Read the /connect page as a person does and take the MCP address it shows."""
    page = world.page()
    open_page(page, world.origin + '/connect')
    warning = page.locator('[data-reach="missing"]')
    if warning.count():
        raise StepFailure('the connect page says there is no public address: ' + tail(warning.inner_text()))
    world.mcp_url, published = mcp_address_of(page.content())
    if published:
        world.guess('connect_page', 'Страница /connect на английском («Connect your MCP client») показывает только адрес Hub. Адрес MCP, '
                    'который спрашивает OAuth-клиент вроде Inspector, на ней не виден: он есть в последней строке установщика '
                    '«ChatGPT MCP / Claude: …/mcp» и в данных страницы (/connect.json).')
    else:
        world.guess('connect_page', 'Страница /connect ведёт программу на компьютере в панель за токеном («+ Добавить подключение»); '
                    'голый адрес MCP, который нужен OAuth-клиенту вроде Inspector, спрятан в «Другая программа → Если программа спросит адрес отдельно».')
    return world.mcp_url


ADDRESS_DID_NOT_ANSWER = re.compile(r'unreachable|fetch failed|Connect Timeout|ECONNREFUSED|ETIMEDOUT|ECONNRESET')


def start_client(world, attempts=3):
    """The Inspector with its first login, started as a person starts a client that only said the address did not
    answer: again, twice. Effect."""
    said = ''   # what the newcomer read first
    for attempt in range(1, attempts + 1):
        run = Inspector(world.mcp_url, 'discover', {}, login=True)
        try:
            return run, run.wait_for('[oauth] authorization: open ', 300), attempt, said
        except StepFailure as error:
            if run.process.poll() is None:
                run.process.kill()
            run.finish(30)
            if attempt == attempts or not ADDRESS_DID_NOT_ANSWER.search(str(error)):
                raise
            time.sleep(15)
            said = said or tail(str(error), 160)
    raise AssertionError('unreachable')


def login_and_connect_mcp(world):
    """The MCP Inspector meets the hub's sign-in and consent screens in the person's browser."""
    run, address, attempt, said = start_client(world)
    approve_in_browser(world, address)
    first = []

    def call(tool, arguments):
        if first:
            return world.call(tool, arguments)
        first.append(True)
        return run.envelope()

    world.host = find_host(facade(call, 'discover', {}))
    world.guess('login_and_connect_mcp', 'Один пароль назван тремя способами: «пароль администратора» на /connect, «Пароль владельца» '
                'в окне входа и ADMIN_PASSWORD в файле настроек. Название подключения вводится на экране прав, а не в клиенте. Экран прав '
                'спрашивает «Что сделать»: для этой одноразовой установки явно выбрали «Взять готовый профиль → Полный доступ владельца» '
                'только для приложения, не для делегирования.')
    again = '' if attempt == 1 else f'; the public address answered the client on attempt {attempt}, before: {said}'
    return f'signed in, connection «{CONNECTION}», machine {world.host}{again}'


def run_command(world):
    """A harmless command on this machine through the hub."""
    command = command_result(facade(world.call, 'exec', {'code': call_code(world.host, 'shell_exec', {'cmd': 'pwd'})}))
    if not str(command.get('stdout', '')).strip().startswith('/'):
        raise StepFailure('pwd printed no directory: ' + redact(json.dumps(command)[:300]))
    return 'pwd → ' + command['stdout'].strip()


def add_child_mcp(world):
    """Add a small stdio MCP server with the CLI as a person writes it, then as its help shows; when the CLI refuses, the panel's dialog."""
    script = world.work / 'child.py'
    script.write_text(CHILD_SERVER)
    script.chmod(0o755)   # the panel runs the file it is given by its path
    python3 = shutil.which('python3')
    # The published CLI strips «--» only as the first token after NAME: «NAME --status -- cmd» makes «--» the command (run 52890234508).
    code, output = run_text([world.cli, 'mcp', 'add', CHILD, '--status', '--', python3, '-u', str(script)], timeout=180)
    typed = f'«{CHILD} --status -- …» answered {code}: {tail(output, 200)}' if code != 0 else ''
    if code != 0:
        code, output = run_text([world.cli, 'mcp', 'add', CHILD, '--', python3, '-u', str(script)], timeout=180)
    refused = f'bezhands mcp add exited {code}: {tail(output, 300)}' if code != 0 else ''
    if refused:
        try:
            added = add_child_in_panel(world, script)
        except StepFailure as error:
            raise StepFailure(f'{refused}; {error}') from error
    world.child_target = wait_for(lambda: find_child(facade(world.call, 'discover', {'detail': 'full'}), world.host, CHILD), 120)
    if refused:
        world.guess('add_child_mcp', 'В документации MCP на машину добавляют командой «bezhands mcp add», но на свежей установке она '
                    f'отказывает ({tail(output, 160)}) и не говорит, что делать. Рабочий путь есть только в панели: '
                    '«Машины и MCP» → «Добавить MCP» → «Программа на машине»; в документации он не назван.')
        raise StepFailure(f'{refused}. The panel did it instead («Машины и MCP» → «Добавить MCP» → «Программа на машине»: {added}); '
                          'the rest of this run took that', go_on=True)
    if typed:
        world.guess('add_child_mcp', 'В документации для человека нет примера «bezhands mcp add»: формат «имя -- команда» есть только в --help, '
                    f'а естественное «имя --status -- команда» CLI не принимает ({typed}).')
    return f'{world.child_target}; {tail(output, 200)}'


def add_child_in_panel(world, script):
    """The panel's own dialog for the same thing: what a person tries after the CLI refused. Effect."""
    page = world.page()
    open_page(page, world.origin + '/admin/')
    sign_in(page, world.password)
    open_page(page, world.origin + '/admin/#agents')
    try:
        page.locator('.v2-machine-add').first.click(timeout=60000)
        page.locator('dialog.v2-dialog button', has_text='Программа на машине').click()
        form = page.locator('#attach-mcp')
        form.get_by_placeholder('Например, Погода').fill(CHILD)
        form.get_by_placeholder('Команда или путь к файлу').fill(str(script))
        form.get_by_role('button', name='Проверить и подключить').click(timeout=60000)
        form.get_by_role('button', name='Подтвердить', exact=True).click()
        page.locator('#attach-mcp-title', has_text='Готово').wait_for(timeout=60000)
        return cell(page.locator('ul[aria-label="Результаты подключения"] li').first.inner_text(), 200)
    except Exception as error:
        raise StepFailure('the panel did not add it either: ' + tail(page.inner_text('body'))) from error


def call_child_mcp(world):
    """Call the child's tool through the hub."""
    details = facade(world.call, 'exec', {'code': call_code(world.child_target, 'hello', {'text': 'stranger'})})
    text = json.dumps(details, ensure_ascii=False)
    if 'hello stranger' not in text:
        raise StepFailure('the child MCP did not answer through the hub: ' + redact(text[:400]))
    return 'hello → hello stranger'


def revoke_and_verify(world):
    """Disconnect the MCP connection in the panel, then prove the client is shut out."""
    page = world.page()
    open_page(page, world.origin + '/admin/')
    sign_in(page, world.password)
    open_page(page, world.origin + '/admin/#clients')
    row = page.locator('.v2-connection-row', has_text=CONNECTION).first
    off = page.locator('.v2-connection-row.is-off', has_text=CONNECTION).first   # the screen shows no «Применено» after a disconnect
    disconnect = page.get_by_role('button', name='Отключить подключение', exact=True)
    confirm = page.get_by_role('button', name='Подтвердить отключение', exact=True)
    row.wait_for(timeout=60000)
    for attempt in range(1, 4):   # a greyed-out button gets a person's treatment: reload, look again; twice
        try:
            row.click()
            disconnect.click(timeout=20000)
            confirm.click()
            off.wait_for(timeout=60000)
            break
        except Exception as error:
            if attempt == 3:
                raise StepFailure(f'the panel did not disconnect «{CONNECTION}»: {notices(page)} {tail(page.inner_text("body"))}') from error
            time.sleep(10)
            page.reload(wait_until='domcontentloaded', timeout=90000)
    code, out, err = world.attempt('exec', {'code': call_code(world.host, 'shell_exec', {'cmd': 'pwd'})})
    if code == 0 or 'returncode' in out:
        raise StepFailure(f'the disconnected connection still works (exit {code}): {tail(out, 200)}')
    if not re.search(r'(?i)\b(?:unauthorized|invalid_token|invalid_grant|revoked|(?:HTTP|status)\s*[:=]?\s*(?:401|403))\b',
                     out + '\n' + err):
        raise StepFailure(f'revocation not proven: the client failed without an authorization denial (exit {code}): '
                          f'{tail(err or out, 200)}')
    world.guess('revoke_and_verify', 'Отзыв — в панели «Подключения»: строка → «Отключить подключение» → «Подтвердить отключение»; '
                'на странице /connect об этом не сказано. Клиент об отказе узнаёт только при следующем обращении.')
    return f'client refused with exit {code}; the row is marked off'


def uninstall(world):
    """Remove BezHands with the command the installer named, then prove nothing is left."""
    cli = world.cli or shutil.which('bezhands') or str(world.home / '.local/bin/bezhands')
    if Path(cli).is_file():
        code, output = run_text([cli, 'uninstall'], timeout=300)
        (world.work / 'uninstall.log').write_text(public_log(output))
        if code != 0:
            raise StepFailure(f'bezhands uninstall exited {code}: {tail(output)}')
    leftovers = [str(path) for path in (Path(cli), world.home / '.local/share/gptadmin', world.home / '.config/gptadmin') if path.exists()]
    units = leftover_services()
    port = port_open(world.port)
    public = False
    if world.origin:   # the address must die with the installation, not stay serving
        for _ in range(7):
            try:
                public = https_get(world.origin + '/healthz', timeout=10)[0] == 200
            except OSError:
                public = False
            if not public:
                break
            time.sleep(5)
    if leftovers or units or port or public:
        raise StepFailure(f'left after uninstall: files {leftovers}, services {units}, port open {port}, public answers {public}')
    if world.cli is None:
        return 'an earlier step installed nothing; nothing is left'
    world.guess('uninstall', 'Удаление — «bezhands uninstall» без подтверждения (команда названа в начале установки). '
                'Linger (службы живут без открытой сессии) установщик включает, а удаление не выключает.')
    return 'command, files, services, local port and public address are gone'


STEPS = [
    ('install', install),
    ('public_address', public_address),
    ('connect_page', connect_page),
    ('login_and_connect_mcp', login_and_connect_mcp),
    ('run_command', run_command),
    ('add_child_mcp', add_child_mcp),
    ('call_child_mcp', call_child_mcp),
    ('revoke_and_verify', revoke_and_verify),
    ('uninstall', uninstall),
]


def report_independent_route(steps, relay_diagnostic):
    """A documented trial route is not proof of a published Full journey."""
    rows = [dict(step='independent_https_route', status='failed', seconds=0, evidence='', error=HTTPS_BLOCKER)]
    if not relay_diagnostic:
        rows.extend(dict(step=name, status='skipped', seconds=0, evidence='',
                         error='independent published Full journey is not verified') for name, _ in steps)
    return rows, {'Публичный HTTPS без домена': HTTPS_BLOCKER}


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    parser.add_argument('--work', default=os.getcwd(), help='where the installer log and the report are written')
    parser.add_argument('--diagnose-project-relay', metavar='VBUILD',
                        help='also exercise the documented FRP route on this published release; never counts as independent')
    args = parser.parse_args(argv)
    if args.diagnose_project_relay and not re.fullmatch(r'v[1-9][0-9]*', args.diagnose_project_relay):
        parser.error('--diagnose-project-relay requires a published vBUILD tag')
    work = Path(args.work)
    work.mkdir(parents=True, exist_ok=True)
    rows, guesses = report_independent_route(STEPS, bool(args.diagnose_project_relay))
    meta = {'date': datetime.datetime.now(datetime.timezone.utc).date().isoformat(), 'platform': platform.platform(),
            'release': 'не установлен', 'route': 'blocked', 'inspector': INSPECTOR_VERSION,
            'relay_diagnostic': bool(args.diagnose_project_relay)}
    if args.diagnose_project_relay:
        use_stub_opener(work)
        world = World(work)
        world.expected_release = args.diagnose_project_relay
        try:
            rows.extend(run_scenario(STEPS, world))
        finally:
            world.close()
        guesses.update(world.guesses)
        meta.update(release=world.release, expected_release=world.expected_release, route=world.route)
        (work / 'inspector.log').write_text(exchanges_log(EXCHANGES))
        (work / 'hub.log').write_text(public_log(journal('gptadmin-hub.service')))
    report = render_report(rows, guesses, meta)
    (work / 'stranger-report.md').write_text(report)
    (work / 'stranger-report.json').write_text(json.dumps({'meta': meta, 'steps': rows, 'guesses': guesses},
                                                          ensure_ascii=False, indent=2))
    sys.stdout.write(report)
    return exit_code(rows)


if __name__ == '__main__':
    sys.exit(main())
