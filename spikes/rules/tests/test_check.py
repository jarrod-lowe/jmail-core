"""What can't be saved."""

import pytest

from rulespike import core
from rulespike.check import problems
from rulespike.modules import BUILT_IN, PLUGINS
from rulespike.notation import parse
from rulespike.setup import FILES, load

MANIFESTS = {m["manifest"]["name"]: m["manifest"] for m in BUILT_IN + PLUGINS}
SHOP = '  run message\n  if message.domain is "shop.example"\n  run order\n'

IF = '  run message\n  if message.type is "email"\n'


def wrong_with(steps, **more):
    (rule,) = parse(f'rule r "R"\n{steps}')
    return " ".join(problems(rule | more, MANIFESTS))


@pytest.mark.parametrize("name", FILES)
def test_the_shipped_rules_can_be_saved_and_each_says_why_it_is_there(name):
    for rule in load(name):
        assert problems(rule, MANIFESTS, yours=name not in ("first", "last", "after")) == []
        assert rule["description"]


@pytest.mark.parametrize(
    ("steps", "why"),
    [
        ("  joinThread to=order.thread", "no run above it"),
        ("  run message\n  labelThread with=message.subject", "must be a label"),
        ("  run message\n  moveThread to=message.subject", "must be a place"),
        (SHOP + "  joinThread to=order.number", "must be a thread"),
        (SHOP + "  tagThread with=order.colour", "doesn't exist"),
        (SHOP + "  tagThread with=order.tracking key=tag:order.number", "starts with my."),
        (SHOP + '  tagThread with=order.tracking key="my.x"', "must be a tag"),
        ('  tagThread with="1001"', "must be a module's value"),
        ("  run message as my", "can't be used"),
        ("  run order\n  joinThread to=order.thread", "check of who sent it"),
        ("  joinThread to=thread:th_1", "check of who sent it"),
        ("  run order colour=1", "no argument colour"),
        ("  explode", "no action explode"),
        # The order of the steps, and two of an action.
        (IF + "  stop\n  notify phone=true", "after a stop"),
        ("  run message\n  notify phone=true\n" + IF, "before its first if"),
        (IF + "  notify phone=true\n  notify phone=false", "two notify"),
        (IF + "  moveThread to=place:now\n  moveThread to=place:desk", "two moveThread"),
        # What an action needs.
        (IF + "  joinThread", "joinThread needs to"),
        (IF + "  addMessage with=type:next-step", "addMessage needs text"),
        (IF + "  setMessage", "setMessage needs a field"),
        (IF + "  moveThread to=place:day", "place:day needs a day"),
        (IF + "  run bill\n  moveThread to=place:now day=bill.due", "no other place takes one"),
        (IF + "  moveThread to=place:now wholeThread=true", "only for place:archive"),
        (IF + "  moveThread to=place:garden", "no place garden"),
        (IF + "  moveThreadLater to=place:now hours=1", "only to archive or trash"),
        *(
            (IF + f"  moveThreadLater to=place:trash hours={n}", "whole hours")
            for n in (0, 1.5, 721)
        ),
        (IF + '  tagThread with="x" key=tag:my.x', "must be a module's value"),
        # Text of your own.
        (IF + "  addMessage with=type:next-step text=message.subject", "text must be written"),
        (IF + '  addMessage with=type:next-step text="Fix {x}"', "text must be written"),
        (IF + f'  summariseThread with=summariser:text text="{"x" * 201}"', "at most 200"),
        (IF + f'  addMessage with=type:next-step text="{"x" * 501}"', "at most 500"),
        # Comparing.
        ("  run contacts\n  if contacts.groups is group:gr_x", "a list needs contains"),
        ('  run message\n  if message.subject atLeast "1"', "atLeast needs a number"),
        ('  run contacts\n  if contacts.count atLeast "1"', "atLeast needs a number"),
        ("  run message\n  if message.subject is order.number", "no run above it"),
        ("  run contacts email=label:lb_x", "must be a text"),
        # A check of who sent it has to be about who sent it.
        (
            '  run contacts email="friend@family.example"\n'
            "  if contacts.groups contains group:gr_x\n  joinThread to=thread:th_1",
            "check of who sent it",
        ),
        ("  setMessage colour=1", "no argument colour"),
        ("  setMessage read=false", "read can't be"),
        ('  setMessage senderKind="friend"', "senderKind can't be friend"),
        ("  summariseThread with=summariser:clever", "summariser:text needs text"),
        ('  summariseThread with="none"', "must be a summariser"),
        ('  summariseThread with=summariser:none text="x"', "summariser:text needs text"),
        ("  summariseThread", "summariser:text needs text"),
        ("  summariseThread with=summariser:text", "summariser:text needs text"),
        ('  addMessage with=type:email text="Hi"', "or it sends"),
        ('  addMessage with=type:poem text="Hi"', "is unknown"),
    ],
)
def test_refused(steps, why):
    assert why in wrong_with(steps)


def test_what_these_refuse_is_close_to_what_is_allowed():
    good = (
        SHOP
        + "  joinThread to=order.thread\n  tagThread with=order.number\n"
        + "  tagThread with=order.number key=tag:my.x"
    )
    assert wrong_with(good) == ""


@pytest.mark.parametrize(
    "steps",
    [
        '  run message as m\n  if m.from is "a@b.example"\n  joinThread to=thread:th_1',
        "  run message\n  run contacts as who email=message.from\n"
        "  if who.groups contains group:gr_x\n  joinThread to=thread:th_1",
        IF + "  run bill\n  moveThread to=place:day day=bill.due",
        IF + "  moveThread to=place:archive wholeThread=true\n  labelThread with=label:lb_x\n"
        "  labelThread with=label:lb_y\n  moveThreadLater to=place:trash hours=720\n  stop",
    ],
)
def test_allowed(steps):
    assert wrong_with(steps) == ""


@pytest.mark.parametrize(
    "bad",
    [
        {"steps": [{"when": "x"}]},
        {"steps": ["run message"]},
        {"steps": [{"if": []}]},
        {"steps": [{"if": ["message.from", "near", ["x"]]}]},
        {"steps": [{"stop": False}]},
        {"steps": [{"stop": True, "why": "x"}]},
        {"steps": [{"do": "notify", "args": {"phone": {"a": 1, "b": 2}}}]},
        {"steps": [{"do": "notify", "args": {"phone": None}}]},
        {"steps": []},
        {"steps": [{"run": "message"}] * 21},
        {"steps": [{"run": "message"}, {"if": ["message.from", "is", ["x"] * 21]}]},
        {"extra": 1},
        {"name": ""},
        {"name": "x" * 81},
        {"id": "Has Spaces"},
        {"id": "you"},
        {"id": "core"},
    ],
)
def test_what_doesnt_fit_the_stored_form_is_refused_and_not_an_error(bad):
    good = {"id": "r", "name": "R", "steps": [{"run": "message"}]}
    assert problems(good, MANIFESTS) == []
    assert problems(good | bad, MANIFESTS) != []


def test_what_cant_be_sent_goes_by_a_flag_and_not_a_name(monkeypatch):
    monkeypatch.setitem(core.TYPES, "email", {"sends": False})
    monkeypatch.setitem(core.TYPES, "next-step", {"sends": True})
    assert wrong_with(IF + '  addMessage with=type:email text="Hi"') == ""
    assert "sends" in wrong_with(IF + '  addMessage with=type:next-step text="Hi"')


def test_a_description_has_a_limit():
    assert wrong_with("  stop", description="x" * 500) == ""
    assert "500" in wrong_with("  stop", description="x" * 501)
    assert "is text" in wrong_with("  stop", description=["x"])
