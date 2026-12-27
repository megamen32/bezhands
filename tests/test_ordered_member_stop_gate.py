"""The member-stop scenario must fail when its probes break, not pass on the earlier answers."""
from contextlib import nullcontext
from pathlib import Path
import sys

import pytest

sys.path.insert(0, str(Path(__file__).resolve().parent / "e2e/node"))
import ordered_writer_restart as scenario

STEADY = [(at / 4, poller, .01, "writer") for poller in range(2) for at in range(41)]


@pytest.mark.parametrize("rows, faults", [
    (STEADY, []),
    ([row for row in STEADY if row[1] == 0], ["silent"]),
    ([row for row in STEADY if row[1] == 0 or row[0] < 3], ["silent"]),
    (STEADY + [(5, 0, .01, "reader")], ["unfit"]),
    (STEADY + [(5, 0, .01, "error IncompleteRead")], ["unfit"]),
    (STEADY + [(5, 0, .8, "writer")], ["slow"]),
    ([], ["silent"]),
])
def test_only_a_steady_writer_until_the_end_passes(rows, faults):
    assert list(scenario.member_faults(rows, 2, 10)) == faults


@pytest.mark.parametrize("broken", [b'{"role": "wri', b"[]"])
def test_an_answer_broken_after_the_stop_fails_the_scenario(monkeypatch, broken):
    answers = [b'{"role": "writer"}']
    monkeypatch.setattr(scenario, "request", lambda *_: (200, answers[-1], {}))
    monkeypatch.setattr(scenario, "stop", lambda _: answers.append(broken))
    monkeypatch.setattr(scenario.time, "sleep", lambda _: scenario.threading.Event().wait(.2))
    with pytest.raises(AssertionError, match="unfit"):
        scenario.member_stop([[], [], [object()]], lambda _: nullcontext(), pollers=2)
