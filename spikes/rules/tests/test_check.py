"""What can't be saved."""

import pytest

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
        ("  joinThread order.thread", "no run above it"),
        ("  run message\n  addLabel message.subject", "must be a label"),
        ("  run message\n  moveTo message.subject", "must be a place"),
        (SHOP + "  joinThread order.number", "must be a thread"),
        (SHOP + "  tagThread order.colour", "doesn't exist"),
        (SHOP + "  tagThread order.number=order.tracking", "no argument order.number"),
        (SHOP + '  tagThread order.number="shop.example/1"', "no argument order.number"),
        ('  tagThread "1001"', "must be a module's value"),
        ("  run message as my", "can't be used"),
        ("  run order\n  joinThread order.thread", "check of who sent it"),
        ("  joinThread thread:th_1", "check of who sent it"),
        ("  run order colour=1", "no argument colour"),
        ("  explode", "no action explode"),
    ],
)
def test_refused(steps, why):
    assert why in wrong_with(steps)


def test_what_these_refuse_is_close_to_what_is_allowed():
    good = (
        SHOP + "  joinThread order.thread\n  tagThread order.number\n  tagThread my.x=order.number"
    )
    assert wrong_with(good) == ""


def test_a_description_has_a_limit():
    assert wrong_with("  stop", description="x" * 500) == ""
    assert "500" in wrong_with("  stop", description="x" * 501)
    assert "is text" in wrong_with("  stop", description=["x"])
