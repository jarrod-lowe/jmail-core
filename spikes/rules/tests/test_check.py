"""What can't be saved."""

import pytest

from rulespike import core
from rulespike.check import problems
from rulespike.modules import BUILT_IN, PLUGINS
from rulespike.notation import parse
from rulespike.setup import FILES, load

MANIFESTS = {m["manifest"]["name"]: m["manifest"] for m in BUILT_IN + PLUGINS}
SHOP = '  run message\n  if message.domain is "shop.example"\n  run order\n'


def wrong_with(steps, **more):
    (rule,) = parse(f'rule r "R"\n{steps}')
    return " ".join(problems(rule | more, MANIFESTS))


@pytest.mark.parametrize("name", FILES)
def test_the_shipped_rules_can_be_saved_and_each_says_why_it_is_there(name):
    for rule in load(name):
        assert problems(rule, MANIFESTS, yours=name not in ("first", "last")) == []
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


def test_what_cant_be_sent_goes_by_a_flag_and_not_a_name(monkeypatch):
    monkeypatch.setitem(core.TYPES, "email", {"sends": False})
    monkeypatch.setitem(core.TYPES, "next-step", {"sends": True})
    assert wrong_with('  addMessage with=type:email text="Hi"') == ""
    assert "sends" in wrong_with('  addMessage with=type:next-step text="Hi"')


def test_a_description_has_a_limit():
    assert wrong_with("  stop", description="x" * 500) == ""
    assert "500" in wrong_with("  stop", description="x" * 501)
    assert "is text" in wrong_with("  stop", description=["x"])
