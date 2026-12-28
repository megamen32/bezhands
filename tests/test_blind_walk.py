import sys
from pathlib import Path

sys.path.insert(0, str(Path(__file__).parents[1] / "tests/e2e/admin_scenarios"))

from blind_walk import parse_action, run_walk


class Model:
    def __init__(self, replies):
        self.replies = iter(replies)
        self.prompts = []

    def __call__(self, prompt):
        self.prompts.append(prompt)
        return next(self.replies), {"prompt_tokens": 2, "completion_tokens": 1}


def test_action_parser_accepts_only_documented_actions():
    assert parse_action("нажать e2") == ("click", 2, None)
    assert parse_action("ввести e1 hello world") == ("fill", 1, "hello world")
    assert parse_action("выбрать e3 option") == ("select", 3, "option")
    assert parse_action("готово: всё сохранено") == ("done", None, "всё сохранено")
    assert parse_action("сдаюсь: не нашёл") == ("give_up", None, "не нашёл")
    assert parse_action("жмакнуть e3") is None


def test_success_stops_and_reports_steps_and_tokens():
    model = Model(["ДЕЙСТВИЕ: нажать e1", "ДЕЙСТВИЕ: готово: готово"])
    events = []
    result = run_walk("цель", model, lambda: "страница", lambda: [1], 25, events.append,
                      verify=lambda: True)
    assert (result["status"], result["steps"], result["tokens"]) == ("verified_success", 2, 6)
    assert events == [("click", 1, None)]


def test_give_up_is_reported_without_trusting_it_as_success():
    result = run_walk("цель", Model(["ДЕЙСТВИЕ: сдаюсь: не получилось"]), lambda: "", lambda: [], 25,
                      lambda *_: None)
    assert (result["status"], result["steps"], result["stuck"]) == ("gave_up", 1, "не получилось")


def test_model_claim_is_not_success_without_hub_verification():
    result = run_walk("цель", Model(["ДЕЙСТВИЕ: готово: сделано"]), lambda: "", lambda: [], 25,
                      lambda *_: None, verify=lambda: False)
    assert result["status"] == "unverified_success_claim"
    assert "состояние хаба" in result["stuck"]


def test_unrecognized_response_gets_one_retry_then_consumes_step():
    model = Model(["maybe click", "ещё непонятно"])
    result = run_walk("цель", model, lambda: "", lambda: [], 1, lambda *_: None)
    assert result["status"] == "step_limit"
    assert result["steps"] == 1
    assert "ошибка" in model.prompts[1].lower()


def test_step_limit_stops_without_an_extra_model_call():
    model = Model(["ДЕЙСТВИЕ: нажать e1", "ДЕЙСТВИЕ: нажать e1"])
    result = run_walk("цель", model, lambda: "", lambda: [1], 1, lambda *_: None)
    assert (result["status"], result["steps"], len(model.prompts)) == ("step_limit", 1, 1)
