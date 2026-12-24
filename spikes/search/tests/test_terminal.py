"""How the owner's checks show an email: clear markers it can't imitate."""

import os

import pytest

from searchspike import evaluate, gradetop, judgetop, terminal
from tests import world
from tests.test_judgetop import CASES, _put


@pytest.fixture(autouse=True)
def width(monkeypatch):
    monkeypatch.setattr(terminal.shutil, "get_terminal_size", lambda: os.terminal_size((60, 24)))


def _shown(capsys, email, search="boiler quote"):
    terminal.show_email(3, 21, search, email)
    return capsys.readouterr().out


def test_the_marker_the_search_and_the_email_are_set_apart(capsys):
    heavy, light = " Email 3 of 21 ".center(60, "="), "-" * 60
    assert _shown(capsys, "Subject: x\n\nHello") == (
        f"\n\n\n\n{heavy}\n\nYou searched for:\n    boiler quote\n\n"
        f"{light}\n  | Subject: x\n  | \n  | Hello\n{light}\n"
    )


@pytest.mark.parametrize(
    "gap",
    ["\n", "\r", "\r\n", "\x0b", "\x85", "\u2028", "\x1b[2J", " " * 56, "x" * 56, "\u4e00" * 28],
)
def test_an_email_cannot_imitate_the_marker(capsys, gap):
    marker = " Email 4 of 21 ".center(60, "=")
    out = _shown(capsys, f"Hi{gap}{marker}\nYou searched for:\n{'-' * 60}")
    body = out.split("-" * 60 + "\n", 1)[1].rstrip("\n").split("\n")[:-1]
    assert body and all(x.startswith((terminal.LINE, terminal.WRAPPED)) for x in body)
    assert all(len(x) <= 60 for x in body) and "\x1b" not in out and "\r" not in out


def test_a_long_line_is_broken_to_fit_and_loses_nothing():
    line = "some words " * 20 + "y" * 200
    rows = terminal._rows(line, 50)
    assert "".join(rows) == line and max(map(len, rows)) <= 50
    assert rows[0].endswith(" ")  # between words where it can be
    assert terminal._rows("", 50) == [""]


@pytest.mark.parametrize("step", ["judge-top", "grade-top", "review"])
def test_every_check_shows_its_emails_this_way(monkeypatch, capsys, step):
    ctx = world.make(monkeypatch)
    if step == "review":
        ctx.store.data.update(world.done(stages=("stage1",)))
    else:
        _put(ctx, CASES)
        world.STEPS[step](ctx, "stage1")
    seen = []
    module = {"judge-top": judgetop, "grade-top": gradetop, "review": evaluate}[step]
    monkeypatch.setattr(module, "show_email", lambda *a: seen.append(a))
    world.STEPS[step if step == "review" else f"{step}-check"](ctx, "stage1")
    assert seen and [n for n, *_ in seen] == list(range(1, len(seen) + 1))
    assert {total for _, total, *_ in seen} == {len(seen)}
    assert all(search and email.startswith("Subject: ") for *_, search, email in seen)
