"""Check the panel's language at its real browser boundary."""
import argparse
from pathlib import Path
import re
import tempfile

from playwright.sync_api import expect, sync_playwright

from stand import PASSWORD, stand

COPY = {
    "en": dict(password="Administrator password", sign_in="Sign in", language="Language",
               nav="Main navigation", overview="Overview", machines="Machines and MCP",
               connections="Connections", new="Add connection", attach="Add MCP",
               bootstrap="External agents", consent="OAuth consent", wrong_password="Incorrect password.",
               by_url="By URL", connect_mcp="Connect MCP", hub_error="The hub request failed."),
    "ru": dict(password="Пароль администратора", sign_in="Войти", language="Язык",
               nav="Основная навигация", overview="Обзор", machines="Машины и MCP",
               connections="Подключения", new="Добавить подключение", attach="Добавить MCP",
               bootstrap="Внешние агенты", consent="Согласие OAuth", wrong_password="неверный пароль",
               by_url="По адресу", connect_mcp="Подключить MCP", hub_error="Не удалось выполнить запрос к хабу."),
}


def assert_copy(page, language):
    # Names, acronyms, commands, URLs and IDs are not translated.
    visible = page.locator("body").inner_text()
    if language == "en":
        assert not re.search(r"[\u0400-\u052f]", visible), visible
    else:
        assert not re.search(r"(?m)^[^\n]*\b[A-Z][a-z]+(?: [a-z]+){2,}[.!?](?:\s|$)", visible), visible
        for english in ("Sign in", "Administrator password", "Overview", "Add connection", "Add MCP"):
            assert english not in visible, visible


def walk(browser, origin, language):
    copy = COPY[language]
    other = "ru" if language == "en" else "en"
    context = browser.new_context(locale=f"{language}-{'US' if language == 'en' else 'RU'}", ignore_https_errors=True)
    try:
        page = context.new_page()
        page.goto(origin + "/admin/")
        expect(page.get_by_label(copy["password"], exact=True)).to_be_visible(timeout=5000)
        expect(page.locator("html")).to_have_attribute("lang", language)
        assert_copy(page, language)
        # The server-rendered picker must also remember an explicit choice.
        page.get_by_label(copy["language"], exact=True).select_option(other)
        expect(page.get_by_label(COPY[other]["password"], exact=True)).to_be_visible()
        assert_copy(page, other)
        page.get_by_label(COPY[other]["language"], exact=True).select_option(language)
        expect(page.get_by_label(copy["password"], exact=True)).to_be_visible()
        # Exercise login errors and then authenticate as the fixture administrator.
        page.get_by_label(copy["password"], exact=True).fill("not-the-fixture-password")
        page.get_by_role("button", name=copy["sign_in"], exact=True).click()
        expect(page.get_by_text(copy["wrong_password"], exact=True)).to_be_visible()
        assert_copy(page, language)
        page.get_by_label(copy["password"], exact=True).fill(PASSWORD)
        page.get_by_role("button", name=copy["sign_in"], exact=True).click()
        nav = page.get_by_role("navigation", name=copy["nav"])
        expect(nav.get_by_role("link", name=copy["overview"], exact=True)).to_be_visible()
        expect(page.get_by_role("main").get_by_role("heading", name=copy["overview"], exact=True)).to_be_visible()
        expected_date = page.evaluate("""locale => new Intl.DateTimeFormat(locale, {
            weekday: "long", day: "numeric", month: "long",
        }).format(new Date())""", "en-US" if language == "en" else "ru-RU")
        expect(page.locator(".ov3-date")).to_have_text(expected_date)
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
        expect(page.get_by_role("dialog")).to_be_visible()
        assert_copy(page, language)
        page.keyboard.press("Escape")
        page.goto(origin + "/admin/#bootstrap")
        expect(page.get_by_role("heading", name=copy["bootstrap"], exact=True).first).to_be_visible()
        assert_copy(page, language)
        # Exercise the client-owned error for an HTTP failure without a server detail.
        def fail_connections(route):
            route.fulfill(status=503, content_type="text/plain", body="")
        page.route(re.compile(r"/admin/api/clients\?view=connections&"), fail_connections)
        nav.get_by_role("link", name=copy["connections"], exact=True).click()
        expect(page.get_by_role("alert").filter(has_text=copy["hub_error"])).to_be_visible()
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
