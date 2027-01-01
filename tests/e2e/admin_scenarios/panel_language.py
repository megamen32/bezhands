"""Check the panel's language at its real browser boundary."""
import argparse
from pathlib import Path
import re
import tempfile

from playwright.sync_api import expect, sync_playwright

from stand import PASSWORD, stand

COPY = {
    "en": dict(password_label="Administrator password", sign_in="Sign in", language="Language",
               nav="Main navigation", overview="Overview", machines="Machines and MCP",
               connections="Connections", new="Add connection", attach="Add MCP",
               bootstrap="External agents", consent="OAuth consent", bad_login_message="Incorrect password.",
               by_url="By URL", connect_mcp="Connect MCP", hub_error="The hub request failed.",
               offline="Could not reach the hub.", retry="Retry",
               name="Connection name", issue="Issue token", issued="Connection created"),
    "ru": dict(password_label="Пароль администратора", sign_in="Войти", language="Язык",
               nav="Основная навигация", overview="Обзор", machines="Машины и MCP",
               connections="Подключения", new="Добавить подключение", attach="Добавить MCP",
               bootstrap="Внешние агенты", consent="Согласие OAuth", bad_login_message="неверный пароль",
               by_url="По адресу", connect_mcp="Подключить MCP", hub_error="Не удалось выполнить запрос к хабу.",
               offline="Не удалось связаться с хабом.", retry="Повторить",
               name="Название подключения", issue="Выдать токен", issued="Подключение создано"),
}


def assert_copy(page, language):
    # Names, acronyms, commands, URLs and IDs are not translated.
    visible = page.locator("body").inner_text()
    for payload in page.locator("textarea:visible, code:visible").evaluate_all(
        "(fields) => fields.map((field) => field.value ?? field.innerText)"
    ):
        if payload and len(payload) > 3:
            visible = visible.replace(payload, "")
    if language == "en":
        assert not re.search(r"[\u0400-\u052f]", visible), visible
    else:
        english = re.compile(r"(?<![\w./-])[A-Za-z][a-z]+(?:[ \t]+[A-Za-z][a-z]+){2,}(?![\w./-])")
        assert not english.search(visible), visible
        for key in ("sign_in", "password_label", "overview", "new", "attach", "issue", "bootstrap"):
            assert COPY["en"][key] not in visible, visible


# Pages already exercised by walk(): overview, agents, clients, bootstrap, consent.
# Use the public fragment routes and require their actual headings: the default
# Overview page must not accidentally pass if a route stops working.
SCREENS = (
    ("profiles", "Profiles", "Профили"),
    ("secrets", "Secrets", "Секреты"),
    ("operations", "Access changes", "Изменения доступа"),
    ("calls", "Commands", "Команды"),
    ("activity", "Timeline", "Таймлайн"),
    ("requests", "Requests", "Запросы"),
    ("audit", "Audit log", "Журнал"),
    ("console", "Application logs", "Логи приложения"),
    ("jobs", "Tasks", "Задачи"),
    ("tools", "Run a tool manually", "Выполнить вручную"),
    ("raw", "Technical data", "Технические данные"),
    ("instructions", "Instructions", "Инструкции"),
    ("webhooks", "Automation", "Автоматизация"),
    ("auth", "Connection", "Подключение"),
    ("capabilities", "System settings", "Системные настройки"),
    ("client-tools", "Tokens and access", "Токены и доступ"),
    ("agents-legacy", "Servers", "Серверы"),
    ("mcpmanage", "MCP services", "Сервисы MCP"),
    ("resources", "Resources", "Ресурсы"),
    ("proxyroute", "Proxy route", "Маршрут через прокси"),
    ("system", "Overview", "Обзор"),
)


def walk_remaining_screens(page, origin, language):
    main = page.get_by_role("main")
    for fragment, en, ru in SCREENS:
        page.goto(f"{origin}/admin/#{fragment}")
        heading = en if language == "en" else ru
        expect(main.get_by_role("heading", level=1, name=heading, exact=True)).to_be_visible()
        expect(page.locator("html")).to_have_attribute("lang", language)
        assert_copy(page, language)


def walk(browser, origin, language):
    copy = COPY[language]
    context = browser.new_context(locale=f"{language}-{'US' if language == 'en' else 'RU'}", ignore_https_errors=True)
    other = "ru" if language == "en" else "en"
    try:
        page = context.new_page()
        page.goto(origin + "/admin/")
        expect(page.get_by_label(copy["password_label"], exact=True)).to_be_visible(timeout=5000)
        expect(page.locator("html")).to_have_attribute("lang", language)
        assert_copy(page, language)
        page.get_by_label(copy["language"], exact=True).select_option(other)
        expect(page.get_by_label(COPY[other]["password_label"], exact=True)).to_be_visible()
        assert_copy(page, other)
        page.get_by_label(COPY[other]["language"], exact=True).select_option(language)
        # Exercise login errors and then authenticate as the fixture administrator.
        page.get_by_label(copy["password_label"], exact=True).fill("not-the-fixture-password")
        page.get_by_role("button", name=copy["sign_in"], exact=True).click()
        expect(page.get_by_text(copy["bad_login_message"], exact=True)).to_be_visible()
        assert_copy(page, language)
        page.get_by_label(copy["password_label"], exact=True).fill(PASSWORD)
        page.get_by_role("button", name=copy["sign_in"], exact=True).click()
        nav = page.get_by_role("navigation", name=copy["nav"])
        expect(nav.get_by_role("link", name=copy["overview"], exact=True)).to_be_visible()
        expect(page.get_by_role("main").get_by_role("heading", name=copy["overview"], exact=True)).to_be_visible()
        assert_copy(page, language)
        nav.get_by_role("link", name=copy["machines"], exact=True).click()
        page.get_by_role("tab", name=re.compile("build-server")).click()
        expect(page.get_by_role("tabpanel")).to_be_visible()
        assert_copy(page, language)
        page.get_by_role("button", name=re.compile(copy["attach"])).click()
        dialog = page.get_by_role("dialog")
        expect(dialog).to_be_visible()
        dialog.get_by_role("button", name=re.compile(re.escape(copy["by_url"]))).click()
        expect(dialog.get_by_role("region", name=copy["connect_mcp"])).to_be_visible()
        assert_copy(page, language)
        page.keyboard.press("Escape")
        nav.get_by_role("link", name=copy["connections"], exact=True).click()
        page.get_by_role("button", name=re.compile(r"^(?:\+ )?" + re.escape(copy["new"]) + "$")).click()
        dialog = page.get_by_role("dialog")
        dialog.get_by_label(copy["name"], exact=True).fill(f"panel-language-{language}")
        ttl = dialog.locator('input[name="ttl-days"]')
        hint = dialog.locator("#new-connection-ttl-hint")
        ttl.fill("3651")
        expect(hint).to_contain_text(re.compile(r"3,650" if language == "en" else r"3[\u00a0\u202f ]650"))
        ttl.fill("30")
        expected_date = page.evaluate(
            '() => new Intl.DateTimeFormat(document.documentElement.lang, '
            '{ day: "numeric", month: "long", year: "numeric" }).format(Date.now() + 30 * 86400000)'
        )
        expect(hint).to_contain_text(expected_date)
        assert_copy(page, language)
        dialog.get_by_role("button", name=copy["issue"], exact=True).click()
        expect(dialog.get_by_role("heading", name=copy["issued"], exact=True)).to_be_visible()
        assert_copy(page, language)
        page.keyboard.press("Escape")
        page.goto(origin + "/admin/#bootstrap")
        expect(page.get_by_role("heading", name=copy["bootstrap"], exact=True).first).to_be_visible()
        assert_copy(page, language)
        walk_remaining_screens(page, origin, language)
        # Exercise the client-owned error for an HTTP failure without a server detail.
        def fail_connections(route):
            route.fulfill(status=503, content_type="text/plain", body="")
        connections_api = re.compile(r"/admin/api/clients\?view=connections&")
        page.route(connections_api, fail_connections)
        nav.get_by_role("link", name=copy["connections"], exact=True).click()
        expect(page.get_by_role("alert").filter(has_text=copy["hub_error"])).to_be_visible()
        assert_copy(page, language)
        page.unroute(connections_api, fail_connections)
        page.route(connections_api, lambda route: route.abort())
        page.get_by_role("button", name=copy["retry"], exact=True).click()
        expect(page.get_by_role("alert").filter(has_text=copy["offline"])).to_be_visible()
        assert_copy(page, language)
        # This route has no OAuth transaction; it must explain that in the selected
        # language, rather than inventing consent or changing server grants.
        page.goto(origin + "/admin/#consent")
        expect(page.get_by_role("heading", name=copy["consent"], exact=True)).to_be_visible()
        assert_copy(page, language)
        page.goto(origin + "/admin/#bootstrap")
        page.get_by_label(copy["language"], exact=True).select_option(other)
        expect(page.locator("html")).to_have_attribute("lang", other)
        page.reload()
        expect(page.locator("html")).to_have_attribute("lang", other)
        expect(page.get_by_role("navigation", name=COPY[other]["nav"])).to_be_visible()
        page.goto(origin + "/admin/logout")
        expect(page.get_by_label(COPY[other]["password_label"], exact=True)).to_be_visible()
    finally:
        context.close()


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    for name in ("node", "client", "dist"):
        parser.add_argument(name, type=Path)
    args = parser.parse_args()
    with tempfile.TemporaryDirectory(prefix="panel-language-") as root, \
            stand(args.node, args.client, args.dist, Path(root), neutral_names=True) as origin, sync_playwright() as pw:
        browser = pw.chromium.launch()
        for language in ("en", "ru"):
            walk(browser, origin, language)
            print(f"PASS panel language: {language}", flush=True)


if __name__ == "__main__":
    main()
