#!/usr/bin/env python3
"""Blindly test whether a low-cost model can find its way through the admin UI.

This checks navigation and task completion, not the visual design. The model
receives only a plain-language goal and the current page's numbered controls.
"""
import argparse
import json
import os
from pathlib import Path
import re
import sys
import time
from urllib.request import Request, urlopen


def parse_action(text):
    text = text.strip()
    patterns = (
        (r"нажать\s+e(\d+)", "click", None),
        (r"ввести\s+e(\d+)\s+(.+)", "fill", 2),
        (r"выбрать\s+e(\d+)\s+(.+)", "select", 2),
    )
    for pattern, kind, value_group in patterns:
        match = re.fullmatch(pattern, text, re.IGNORECASE | re.DOTALL)
        if match:
            return kind, int(match.group(1)), match.group(value_group).strip() if value_group else None
    match = re.fullmatch(r"назад", text, re.IGNORECASE)
    if match:
        return "back", None, None
    for prefix, kind in (("готово:", "done"), ("сдаюсь:", "give_up")):
        if text.lower().startswith(prefix) and text[len(prefix):].strip():
            return kind, None, text[len(prefix):].strip()
    return None


def run_walk(goal, ask, page_text, element_ids, limit, perform, journal=None, verify=None):
    steps = tokens = 0
    stuck = ""
    for _ in range(limit):
        snapshot = page_text()
        prompt = ("Ты проверяешь, можно ли пройти задачу в админке. У тебя нет инструментов. "
                  "Ответь одной строкой: ДЕЙСТВИЕ: нажать eN; ДЕЙСТВИЕ: ввести eN текст; "
                  "ДЕЙСТВИЕ: выбрать eN значение; ДЕЙСТВИЕ: назад; ДЕЙСТВИЕ: готово: ответ; "
                  "или ДЕЙСТВИЕ: сдаюсь: причина. Не выдумывай номера.\nЗадача: " + goal +
                  "\nСтраница:\n" + snapshot + "\nЭлементы: " +
                  ", ".join(f"e{n}" for n in element_ids()))
        reply, usage = ask(prompt)
        tokens += usage.get("prompt_tokens", 0) + usage.get("completion_tokens", 0)
        if journal:
            journal({"page": snapshot, "response": reply})
        action_text = reply.partition("ДЕЙСТВИЕ:")[2].strip() if "ДЕЙСТВИЕ:" in reply else ""
        action = parse_action(action_text)
        if action is None:
            reply, usage = ask(prompt + "\nОШИБКА: строка не распознана. Один раз повтори только в указанном формате.")
            tokens += usage.get("prompt_tokens", 0) + usage.get("completion_tokens", 0)
            if journal:
                journal({"retry_response": reply})
            action_text = reply.partition("ДЕЙСТВИЕ:")[2].strip() if "ДЕЙСТВИЕ:" in reply else ""
            action = parse_action(action_text)
            if action is None:
                steps += 1
                stuck = "непонятный ответ после повтора: " + reply.strip()[:180]
                if journal:
                    journal({"step": steps, "error": stuck})
                continue
        stuck = ""
        steps += 1
        if journal:
            journal({"step": steps, "action": action[0], "element": action[1], "text": action[2]})
        if action[0] == "done":
            try:
                verified = verify() if verify else False
            except Exception as error:
                verified = False
                stuck = f"проверка состояния хаба не прошла: {type(error).__name__}: {str(error)[:140]}"
            status = "verified_success" if verified else "unverified_success_claim"
            return {"status": status, "steps": steps, "tokens": tokens,
                    "stuck": "" if verified else stuck or "модель сказала готово, состояние хаба не подтвердило результат",
                    "answer": action[2]}
        if action[0] == "give_up":
            return {"status": "gave_up", "steps": steps, "tokens": tokens, "stuck": action[2], "answer": ""}
        if action[0] in ("click", "fill", "select") and action[1] not in element_ids():
            stuck = f"модель выбрала отсутствующий элемент e{action[1]}"
            if journal:
                journal({"step": steps, "error": stuck})
            continue
        try:
            perform(action)
        except Exception as error:
            stuck = f"действие не выполнено: {type(error).__name__}: {str(error)[:140]}"
            if journal:
                journal({"step": steps, "error": stuck})
    return {"status": "step_limit", "steps": steps, "tokens": tokens, "stuck": stuck or "достигнут предел шагов", "answer": ""}


class OpenAIModel:
    def __init__(self, url, model, key):
        self.url, self.model, self.key = url.rstrip("/"), model, key

    def __call__(self, prompt):
        body = json.dumps({"model": self.model, "messages": [{"role": "user", "content": prompt}],
                           "temperature": 0}).encode()
        request = Request(self.url + "/chat/completions", body,
                          {"Authorization": "Bearer " + self.key, "Content-Type": "application/json"})
        with urlopen(request, timeout=90) as response:
            data = json.load(response)
        return data["choices"][0]["message"]["content"], data.get("usage", {})


def controls(page):
    return page.evaluate("""() => {
      const nodes = [...document.querySelectorAll('button,a,input,textarea,select,[role=button]')]
        .filter(x => !x.disabled && x.getClientRects().length && getComputedStyle(x).visibility !== 'hidden');
      nodes.forEach((x, i) => x.dataset.blindWalk = String(i + 1));
      return nodes.map((x, i) => ({id:i+1, tag:x.tagName.toLowerCase(), type:x.type||'',
        name:(x.getAttribute('aria-label')||x.innerText||x.value||x.placeholder||x.title||'').trim().slice(0,100)}));
    }""")


def browser_walk(page, goal, ask, limit, journal, verify):
    def elements():
        return [item["id"] for item in controls(page)]

    def describe():
        items = controls(page)
        return page.locator("main").inner_text()[:12000] + "\n" + "\n".join(
            f"e{x['id']} [{x['tag']}{' '+x['type'] if x['type'] else ''}] {x['name']}" for x in items)

    def perform(action):
        kind, number, value = action
        if kind == "back":
            page.go_back()
            return
        item = page.locator(f'[data-blind-walk="{number}"]')
        if kind == "click":
            item.click()
        elif kind == "fill":
            item.fill(value)
        else:
            try:
                item.select_option(label=value)
            except Exception:
                item.select_option(value=value)
        page.wait_for_timeout(250)

    return run_walk(goal, ask, describe, elements, limit, perform, journal, verify)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("node", type=Path)
    parser.add_argument("client", type=Path)
    parser.add_argument("dist", type=Path)
    parser.add_argument("scenario", type=int, choices=range(1, 14))
    parser.add_argument("--model", default="MiniMax-M3.1-Flash")
    parser.add_argument("--api-url", default="https://api.minimax.io/v1")
    parser.add_argument("--steps", type=int, default=25)
    parser.add_argument("--journal", type=Path, default=Path("blind-walk.jsonl"))
    args = parser.parse_args()
    key = os.environ.get("OPENAI_API_KEY")
    if not key:
        parser.error("set OPENAI_API_KEY in the environment")
    if args.steps < 1:
        parser.error("--steps must be positive")
    source = Path(__file__).with_name("SCENARIOS.md").read_text()
    rows = re.findall(r"\|\s*(\d+)\s*\|\s*(.*?)\s*\|", source)
    goals = {int(number): title for number, title in rows if number.isdigit()}
    goal = goals.get(args.scenario)
    if not goal:
        parser.error(f"scenario {args.scenario} missing from SCENARIOS.md")
    from playwright.sync_api import sync_playwright
    from run import sign_in
    from stand import stand

    journal_path = args.journal.resolve()
    journal_path.parent.mkdir(parents=True, exist_ok=True)
    model = OpenAIModel(args.api_url, args.model, key)
    started = time.monotonic()
    with journal_path.open("w", encoding="utf-8") as log:
        log.write(json.dumps({"goal": goal, "model": args.model}, ensure_ascii=False) + "\n")
        with __import__("tempfile").TemporaryDirectory(prefix="blind-walk-") as root, \
                stand(args.node, args.client, args.dist, Path(root)) as site, sync_playwright() as playwright:
            browser = playwright.chromium.launch(executable_path=os.environ.get("GPTADMIN_CI_BROWSER_EXECUTABLE") or None)
            page = sign_in(browser, site)
            def verify():
                if args.scenario not in (1, 9, 10):
                    return False
                route, phrase = {1: ("agents", "Мак для работы"),
                                 9: ("clients", "Только чтение"),
                                 10: ("clients", "Рабочий чат")}[args.scenario]
                page.goto(f"{site}/admin/#{route}")
                page.wait_for_timeout(1200)
                content = page.locator("main").inner_text()
                if args.scenario == 1:
                    return phrase in content
                if args.scenario == 9:
                    page.get_by_role("region", name="Список подключений").get_by_role(
                        "button", name=re.compile("ChatGPT")).first.click()
                    return phrase in page.get_by_role("region", name="Выбранное подключение").inner_text()
                return "ChatGPT" in content and phrase not in content
            result = browser_walk(page, goal, model, args.steps,
                                  lambda entry: log.write(json.dumps(entry, ensure_ascii=False) + "\n"), verify)
            browser.close()
    result.update({"goal": goal, "model": args.model, "journal": str(journal_path),
                   "seconds": round(time.monotonic() - started, 1)})
    print(json.dumps(result, ensure_ascii=False))
    return 0 if result["status"] == "verified_success" else 1


if __name__ == "__main__":
    sys.exit(main())
