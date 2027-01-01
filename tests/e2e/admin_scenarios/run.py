#!/usr/bin/env python3
"""Walk the owner's everyday tasks from SCENARIOS.md in a real browser.

    python3 run.py NODE_BINARY CLIENT_BINARY ADMIN_DIST [--shots DIR] [--shots-only]

Every scenario starts at the first page and finds its way by the words on the
screen, as a person does. --shots-only takes the pictures and checks nothing,
so an older panel can be pictured the same way.
"""
import argparse
import os
from pathlib import Path
import re
import tempfile
import time
import traceback

from playwright.sync_api import expect, sync_playwright

from stand import PASSWORD, stand, weather

DESKTOP, PHONE = {"width": 1360, "height": 900}, {"width": 390, "height": 844}
PAGES = {"overview": "Обзор", "clients": "Подключения", "secrets": "Секреты", "agents": "Машины и MCP", "calls": "Журнал",
         "activity": "Таймлайн", "capabilities": "Системные настройки", "bootstrap": "Внешние агенты", "security": "Безопасность"}
SETTLED = "!/загружаю…|считаю…|Загрузка|Читаю|Проверяю|Обновляе|Спрашиваю/i.test(document.querySelector('main').innerText)"
SCENARIOS = []
JOURNAL = 15000  # ms: a machine that has just gone silent holds the journal for 3 s, a busy one for up to 9 s


def scenario(number, title):
    def add(walk):
        SCENARIOS.append((number, title, walk))
        return walk
    return add


def menu(page, name):
    page.get_by_role("navigation", name="Основная навигация").get_by_role("link", name=name, exact=True).click()


def machine(page, name):
    menu(page, "Машины и MCP")
    page.get_by_role("tab", name=re.compile(name)).click()
    return page.get_by_role("tabpanel")


def connection(page, name):
    menu(page, "Подключения")
    page.get_by_role("region", name="Список подключений").get_by_role("button", name=re.compile(name)).first.click()
    detail = page.get_by_role("region", name="Выбранное подключение")
    expect(detail.get_by_role("heading", name=re.compile(name)).first).to_be_visible()
    return detail


@scenario(1, "Назвать машину понятно")
def rename_machine(page, _site, _mcp):
    panel = machine(page, "macbook")
    panel.get_by_role("button", name="Переименовать").click()
    panel.get_by_label("Название машины").fill("Мак для работы")
    panel.get_by_role("button", name="Сохранить").click()
    expect(page.get_by_role("tab", name=re.compile("Мак для работы"))).to_be_visible()
    page.reload()
    expect(page.get_by_role("tab", name=re.compile("Мак для работы"))).to_be_visible()


@scenario(2, "Добавить MCP на машину")
def add_mcp(page, _site, mcp):
    panel = machine(page, "build-server")
    panel.get_by_role("button", name=re.compile("Добавить MCP")).click()
    page.get_by_role("button", name=re.compile("Программа на")).click()
    form = page.get_by_role("region", name="Подключить MCP")
    form.get_by_label("Название", exact=True).fill("Погода")
    form.get_by_label("Программа", exact=True).fill(mcp)
    form.get_by_role("button", name=re.compile("Проверить и подключить")).click()
    form.get_by_role("button", name="Подтвердить").click()
    expect(page.get_by_label("Результаты подключения")).to_contain_text("forecast", timeout=20000)
    page.keyboard.press("Escape")
    card = page.get_by_role("article", name=re.compile("Погода"))
    expect(card).to_be_visible(timeout=45000)
    card.locator("summary").click()
    expect(card).to_contain_text("forecast")


@scenario(3, "Что последним делала машина")
def last_command(page, _site, _mcp):
    panel = machine(page, "Мак для работы|macbook")
    recent = panel.locator(".v2-recent-calls")
    expect(recent).to_contain_text("date")
    expect(recent).to_contain_text("ChatGPT")


@scenario(4, "Почему не прочитался файл и кто пытался")
def failed_command(page, _site, _mcp):
    menu(page, "Журнал")
    page.get_by_role("checkbox", name="Только ошибки").check()
    page.get_by_role("button", name=re.compile("report.txt")).click()
    detail = page.get_by_role("complementary", name="Подробности команды")
    expect(detail.get_by_role("region", name="Ответ машины")).to_contain_text("No such file or directory")
    link = detail.get_by_role("link", name=re.compile("Claude"))
    name = link.inner_text()
    link.click()
    expect(page.get_by_role("region", name="Выбранное подключение").get_by_role("heading", name=name)).to_be_visible()


@scenario(5, "Назвать подключение Claude")
def rename_connection(page, _site, _mcp):
    detail = connection(page, r"Claude ·")
    detail.get_by_role("button", name="Переименовать").click()
    detail.get_by_label("Название подключения").fill("Claude на ноутбуке")
    detail.get_by_role("button", name="Сохранить имя").click()
    expect(detail.get_by_role("heading", name="Claude на ноутбуке")).to_be_visible()
    menu(page, "Журнал")
    page.get_by_role("textbox", name="Поиск по командам").fill("df")
    page.get_by_role("button", name="Найти").click()
    expect(page.locator(".calls-row").first).to_be_visible(timeout=JOURNAL)
    page.get_by_role("button", name="Сбросить").click()
    expect(page.locator(".calls-row", has_text="Claude на ноутбуке").first).to_be_visible(timeout=JOURNAL)


@scenario(6, "Подключить программу на компьютере")
def new_connection(page, site, _mcp):
    menu(page, "Подключения")
    page.get_by_role("button", name="Добавить подключение").click()
    dialog = page.get_by_role("dialog")
    dialog.get_by_label("Название подключения").fill("codex-noutbuk")
    expect(dialog).to_contain_text("Будет работать до")
    dialog.get_by_role("button", name="Выдать токен").click()
    config = dialog.get_by_label("Команда")
    expect(config).to_have_value(re.compile(re.escape(site) + "/mcp"))
    dialog.get_by_role("button", name="Готово").click()
    expect(page.get_by_role("region", name="Список подключений")).to_contain_text("codex-noutbuk")


@scenario(7, "Сохранить пароль и найти его")
def save_secret(page, _site, _mcp):
    menu(page, "Секреты")
    page.get_by_role("button", name=re.compile("Добавить секрет")).click()
    dialog = page.get_by_role("dialog")
    dialog.get_by_label("Имя", exact=True).fill("Почта бухгалтерии")
    dialog.get_by_label(re.compile("Значение")).first.fill("fixture-accounting")
    dialog.get_by_role("button", name=re.compile("Сохранить|Добавить")).click()
    expect(dialog).to_have_count(0)
    page.get_by_role("searchbox").fill("бухгалтерии")
    listed = page.get_by_role("region", name="Список секретов")
    expect(listed.get_by_role("article")).to_have_count(1)
    expect(listed).to_contain_text("Почта бухгалтерии")
    assert "fixture-accounting" not in page.content(), "the value is on the page"


@scenario(8, "Посмотреть значение секрета")
def reveal_secret(page, _site, _mcp):
    menu(page, "Секреты")
    row = page.get_by_role("article").filter(has=page.get_by_role("heading", name="github-token"))
    row.get_by_role("button", name="Показать значение").click()
    dialog = page.get_by_role("dialog")
    expect(dialog.get_by_label(re.compile("Код"))).to_have_count(0)
    dialog.get_by_label(re.compile("Пароль")).fill(PASSWORD)
    dialog.get_by_role("button", name="Показать").click()
    expect(dialog.get_by_label("Значение секрета")).to_have_value("fixture-github-value")


@scenario(9, "Оставить ChatGPT только чтение")
def read_only(page, _site, _mcp):
    detail = connection(page, "ChatGPT")
    detail.get_by_role("radio", name=re.compile("Только чтение|Читатель")).click()
    expect(detail).to_contain_text("Применено", timeout=15000)


@scenario(10, "Отключить подключение")
def disconnect(page, _site, _mcp):
    detail = connection(page, "Рабочий чат")
    detail.get_by_role("button", name="Отключить подключение").click()
    page.get_by_role("dialog").get_by_role("button", name="Подтвердить отключение").click()
    expect(page.get_by_role("dialog")).to_have_count(0)
    # The address of a disconnected connection still opens it, so come back by the menu.
    menu(page, "Обзор")
    menu(page, "Подключения")
    listed = page.get_by_role("region", name="Список подключений")
    expect(listed).to_contain_text("ChatGPT")
    expect(listed).not_to_contain_text("Рабочий чат")


@scenario(11, "Почему машина не отвечает")
def silent_machine(page, _site, _mcp):
    # The hub counts a machine as silent after a minute and a half without a signal.
    deadline = time.monotonic() + 150
    while page.evaluate("fetch('/admin/api/machines').then((r) => r.json()).then((b) => b.machines.find((m) => /old-laptop/.test(m.name)).status)") == "online":
        assert time.monotonic() < deadline, "the hub still counts old-laptop as online"
        time.sleep(3)
    page.reload()
    expect(machine(page, "old-laptop")).to_contain_text(re.compile("последний раз отвечала.*перестала выходить на связь", re.S))


@scenario(12, "Сколько программ на одной машине")
def two_clients(page, _site, _mcp):
    panel = machine(page, "^home-server ·")
    panel.get_by_role("button", name="Показывать как одну машину").click()
    expect(page.get_by_role("tabpanel")).to_contain_text("На этом компьютере 2 программы BezHands", timeout=15000)


@scenario(13, "С телефона: ошибка и секрет")
def from_phone(page, _site, _mcp):
    page.set_viewport_size(PHONE)
    for name in ("Журнал", "Секреты"):
        page.get_by_role("button", name="Открыть меню").click()
        page.get_by_role("dialog", name="Навигация").get_by_role("link", name=name, exact=True).click()
        if name == "Журнал":
            page.get_by_role("checkbox", name="Только ошибки").check()
            expect(page.get_by_role("button", name=re.compile("report.txt"))).to_be_visible(timeout=JOURNAL)
        else:
            page.get_by_role("searchbox").fill("postgres")
            expect(page.get_by_role("heading", name="postgres-main")).to_be_visible()
        no_sideways_scroll(page)


SEND = """async ([target, count]) => {
  const send = (context) => fetch('/mcp-relay/call', {method: 'POST', headers: {'Content-Type': 'application/json', ...context && {'X-GPTAdmin-Context': context}},
    body: JSON.stringify({target, tool: 'shell_exec', background: true, arguments: {cmd: 'true', timeout: 600}})});
  const first = await send(), {context} = first.status === 428 ? await first.json() : {};
  for (let i = first.ok ? 1 : 0; i < count; i++) if (!(await send(context)).ok) throw new Error('not queued');
}"""


@scenario(14, "Отменить команды, которые ждут выключенную машину")
def cancel_waiting(page, _site, _mcp):
    page.evaluate(SEND, ["shell:old-laptop", 3])
    waiting = machine(page, "old-laptop").get_by_role("region", name="Команды в очереди")
    expect(waiting).to_contain_text("Ждут машину: 3 команды")
    page.evaluate(SEND, ["shell:old-laptop", 1])  # sent after the owner saw the number
    waiting.get_by_role("button", name="Отменить все не начатые").click()
    page.get_by_role("dialog", name="Отменить: 3 команды?").get_by_role("button", name="Отменить команды").click()
    expect(waiting).to_contain_text("Отменено: 3 команды. Они не выполнялись.")
    expect(waiting).to_contain_text("Ждут машину: 1 команда.")


@scenario(15, "Найти разрешения root и вернуться")
def root_and_back(page, _site, _mcp):
    for viewport in (DESKTOP, PHONE):
        page.set_viewport_size(viewport)
        for name, heading in (("Разрешения root", "Запросов нет"), ("Обзор", "Обзор")):
            if viewport == PHONE:
                page.get_by_role("button", name="Открыть меню").click()
            page.get_by_role("link", name=name, exact=True).click()
            expect(page.get_by_role("heading", name=heading, exact=True).first).to_be_visible()
            no_sideways_scroll(page)


def no_sideways_scroll(page):
    extra = page.evaluate("Math.max(document.documentElement.scrollWidth, ...[...document.querySelectorAll('main')].map((m) => m.scrollWidth)) - innerWidth")
    assert extra <= 0, f"{page.url} is {extra} px wider than the screen"


def sign_in(browser, site, viewport=DESKTOP):
    context = browser.new_context(viewport=viewport, locale="ru-RU", timezone_id="Europe/Moscow", ignore_https_errors=True)
    page = context.new_page()
    page.set_default_timeout(10000)
    page.goto(site + "/admin/")
    page.fill("#password", PASSWORD)
    page.click("#login-form button[type=submit]")
    page.get_by_role("main").wait_for()
    return page


def pictures(browser, site, shots, strict):
    shots.mkdir(parents=True, exist_ok=True)
    wide = []
    for kind, viewport in (("desktop", DESKTOP), ("phone", PHONE)):
        context = browser.new_context(viewport=viewport, locale="ru-RU", ignore_https_errors=True)
        login = context.new_page()
        login.goto(site + "/admin/")
        login.screenshot(path=shots / f"{kind}-login.png")
        page = sign_in(browser, site, viewport)
        for name in PAGES:
            page.goto(f"{site}/admin/#{name}")
            time.sleep(1.5)
            page.wait_for_function(SETTLED, timeout=30000)
            if name == "calls" and page.locator(".calls-row").count() > 3:
                page.locator(".calls-row", has_text="report.txt").first.click()
                time.sleep(.6)
            page.screenshot(path=shots / f"{kind}-{name}.png")
            if strict:
                try:
                    no_sideways_scroll(page)
                except AssertionError as error:
                    wide.append(str(error))
    assert not wide, "\n".join(wide)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    for name in ("node", "client", "dist"):
        parser.add_argument(name, type=Path)
    parser.add_argument("--shots", type=Path)
    parser.add_argument("--shots-only", action="store_true")
    args = parser.parse_args()
    failed = []
    with tempfile.TemporaryDirectory(prefix="admin-scenarios-") as root, stand(args.node, args.client, args.dist, Path(root)) as site, \
            sync_playwright() as playwright:
        mcp = weather(Path(root))
        browser = playwright.chromium.launch(executable_path=os.environ.get("GPTADMIN_CI_BROWSER_EXECUTABLE") or None)

        def attempt(number, title, walk):
            started = time.monotonic()
            try:
                walk()
                print(f"ok    {number:>2} {title} ({time.monotonic() - started:.1f} s)", flush=True)
            except Exception:
                failed.append(number)
                print(f"FAIL  {number:>2} {title}\n{traceback.format_exc()[-1800:]}", flush=True)

        if args.shots:
            attempt(0, "Снимки, ни одна страница не шире экрана", lambda: pictures(browser, site, args.shots, not args.shots_only))
        for number, title, walk in [] if args.shots_only else SCENARIOS:
            page = sign_in(browser, site)
            attempt(number, title, lambda page=page, walk=walk: walk(page, site, mcp))
            if number in failed and args.shots:
                page.screenshot(path=args.shots / f"failed-{number}.png")
            page.context.close()
        browser.close()
    raise SystemExit(f"не прошли: {failed}" if failed else 0)


if __name__ == "__main__":
    main()
