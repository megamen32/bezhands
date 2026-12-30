"""Check the panel's language through the browser on a disposable hub."""
import argparse
from pathlib import Path
import re
import tempfile

from playwright.sync_api import expect, sync_playwright

from stand import PASSWORD, stand

COPY = {
    "en": dict(password="Administrator password", sign_in="Sign in", bad_password="Incorrect password.",
               language="Language", nav="Main navigation", overview="Overview", machines="Machines and MCP",
               connections="Connections", new="+ Add connection", attach="Add MCP", by_url="By URL",
               name="Connection name", issue="Issue token", issued="Connection created",
               bootstrap="External agents", consent="OAuth consent"),
    "ru": dict(password="Пароль администратора", sign_in="Войти", bad_password="неверный пароль",
               language="Язык", nav="Основная навигация", overview="Обзор", machines="Машины и MCP",
               connections="Подключения", new="+ Добавить подключение", attach="Добавить MCP", by_url="По адресу",
               name="Название подключения", issue="Выдать токен", issued="Подключение создано",
               bootstrap="Внешние агенты", consent="Согласие OAuth"),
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
        assert not re.search(r"[А-Яа-яЁё]", visible), visible
    else:
        english = re.compile(r"(?<![\w./-])[A-Za-z][a-z]+(?:[ \t]+[A-Za-z][a-z]+){2,}(?![\w./-])")
        unexpected = next((match for match in english.finditer(visible)), None)
        assert not unexpected, (unexpected.group(0) if unexpected else "", visible)
        for key in ("sign_in", "password", "overview", "new", "attach", "issue", "bootstrap"):
            assert COPY["en"][key] not in visible, visible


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
        page.get_by_label(copy["language"], exact=True).select_option(other)
        expect(page.get_by_label(COPY[other]["password"], exact=True)).to_be_visible()
        assert_copy(page, other)
        page.get_by_label(COPY[other]["language"], exact=True).select_option(language)
        password = page.get_by_label(copy["password"], exact=True)
        expect(password).to_be_visible()
        password.fill("not-the-fixture-password")
        page.get_by_role("button", name=copy["sign_in"], exact=True).click()
        expect(page.get_by_text(copy["bad_password"], exact=True)).to_be_visible()
        assert_copy(page, language)
        password.fill(PASSWORD)
        page.get_by_role("button", name=copy["sign_in"], exact=True).click()

        nav = page.get_by_role("navigation", name=copy["nav"])
        expect(nav.get_by_role("link", name=copy["overview"], exact=True)).to_be_visible()
        expect(page.get_by_role("main").get_by_role("heading", name=copy["overview"], exact=True)).to_be_visible()
        assert_copy(page, language)
        nav.get_by_role("link", name=copy["machines"], exact=True).click()
        page.get_by_role("tab", name=re.compile("build-server")).click()
        expect(page.get_by_role("tabpanel")).to_be_visible()
        assert_copy(page, language)
        page.get_by_role("button", name=copy["attach"], exact=True).click()
        dialog = page.get_by_role("dialog")
        dialog.get_by_role("button", name=re.compile("^" + copy["by_url"])).click()
        expect(dialog.get_by_label("URL", exact=True)).to_be_visible()
        assert_copy(page, language)
        page.keyboard.press("Escape")

        nav.get_by_role("link", name=copy["connections"], exact=True).click()
        page.get_by_role("button", name=copy["new"], exact=True).click()
        dialog.get_by_label(copy["name"], exact=True).fill(f"panel-language-{language}")
        ttl = dialog.locator('input[name="ttl-days"]')
        ttl.fill("3651")
        hint = dialog.locator("#new-connection-ttl-hint")
        expect(hint).to_contain_text(re.compile(r"3,650" if language == "en" else r"3[\u00a0\u202f ]650"))
        ttl.fill("30")
        date = page.evaluate('(locale) => new Intl.DateTimeFormat(locale, { day: "numeric", month: "long", year: "numeric" }).format(Date.now() + 30 * 86400000)', "en-US" if language == "en" else "ru-RU")
        expect(hint).to_contain_text(date)
        assert_copy(page, language)
        dialog.get_by_role("button", name=copy["issue"], exact=True).click()
        expect(dialog.get_by_role("heading", name=copy["issued"], exact=True)).to_be_visible()
        assert_copy(page, language)
        page.keyboard.press("Escape")

        page.goto(origin + "/admin/index.html#consent")
        expect(page.get_by_role("heading", name=copy["consent"], exact=True)).to_be_visible()
        assert_copy(page, language)
        page.goto(origin + "/admin/index.html#bootstrap")
        expect(page.get_by_role("heading", name=copy["bootstrap"], exact=True)).to_be_visible()
        assert_copy(page, language)
        page.get_by_label(copy["language"], exact=True).select_option(other)
        expect(page.locator("html")).to_have_attribute("lang", other)
        expect(page.get_by_role("heading", name=COPY[other]["bootstrap"], exact=True)).to_be_visible()
        assert_copy(page, other)
        page.reload()
        expect(page.locator("html")).to_have_attribute("lang", other)
        expect(page.get_by_role("navigation", name=COPY[other]["nav"])).to_be_visible()
        page.goto(origin + "/admin/logout")
        expect(page.get_by_label(COPY[other]["password"], exact=True)).to_be_visible()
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
