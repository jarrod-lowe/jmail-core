"""A rule that is turned off: `"enabled": false`, on any rule in the list."""

import pytest
from test_check import MANIFESTS

from rulespike import core
from rulespike.build import READ, do, pick, ref, rule, run, when
from rulespike.check import problems
from rulespike.handler import run_rules
from rulespike.printer import show
from rulespike.setup import IDS, account, load
from rulespike.walks import POWER, SHOP, Walk, crashes, swap

LABEL = [
    rule(
        "a",
        READ,
        when("message.type", "is", pick("email")),
        do("labelThread", label=pick("lb_x")),
        enabled=False,
        description="Not now.",
    )
]


def test_the_text_says_off_and_nothing_when_on():
    (off,) = LABEL
    on = {key: value for key, value in off.items() if key != "enabled"}
    assert show([off]).startswith('rule a "A" off\n')
    assert show([on]) == show([on | {"enabled": True}]) == show([off]).replace(" off", "")


def problems_of(rule):
    return " ".join(problems(rule, MANIFESTS, IDS))


@pytest.mark.parametrize("enabled", ["false", "off", 0, 1, None, []])
def test_enabled_is_true_or_false(enabled):
    (rule,) = LABEL
    for good in (True, False):
        assert problems_of(rule | {"enabled": good}) == ""
    assert "enabled is true or false" in problems_of(rule | {"enabled": enabled})


def test_those_after_everything_cant_be_off():
    """They aren't in the list, and no one in it can have their IDs. If they were changed anyway,
    they would still run."""
    for one in load("after"):
        assert problems_of(one | {"enabled": False}).startswith("it can't have that ID")
    walk = Walk("")
    walk.core.rules = []
    for one in walk.core.after:
        one["enabled"] = False
    assert walk.mail("", SHOP, "Hello")["rules"] == ["No thread yet", "No place yet"]


def test_a_rule_that_is_off_gets_the_usual_checks():
    text = [
        rule(
            "r",
            READ,
            do("joinThread", thread=pick("th_backups")),
            do("labelThread", label=pick("lb_none")),
            enabled=False,
        )
    ]
    found = problems_of(*text)
    for why in ("no label called lb_none", "before its first if"):
        assert why in found


def test_the_handler_never_sees_it_and_it_keeps_its_place(monkeypatch):
    seen = []

    def spy(rules, *more):
        rules = list(rules)
        seen.extend(rule["id"] for rule in rules)
        return run_rules(rules, *more)

    monkeypatch.setattr(core, "run_rules", spy)
    first, third = (
        rule(name, *LABEL[0]["steps"][:-1], do("labelThread", label=pick("lb_y")))
        for name in ("first", "third")
    )
    walk = Walk("", yours=[first, *LABEL, third])
    assert walk.mail("", SHOP, "Hello")["labels"] == ["y"]
    assert "a" not in seen and {"first", "third"} < set(seen)
    ids = [rule["id"] for rule in walk.core.rules]
    at = ids.index("a")
    assert ids[at - 1 : at + 2] == ["first", "a", "third"]
    # On again, from the next message.
    seen.clear()
    walk.core.rules[at]["enabled"] = True
    assert walk.mail("", SHOP, "Hello")["labels"] == ["x", "y"]
    assert seen.index("first") < seen.index("a") < seen.index("third")
    assert walk.core.threads["th_2"]["labels"].keys() == {"lb_y"}


def test_what_it_added_can_still_be_finished():
    adds = [rule("adds", do("addMessage", type=pick("next-step"), text="Look"))]
    walk = Walk("", yours=adds)
    walk.mail("", SHOP, "Hello")
    walk.core.rules = account([adds[0] | {"enabled": False}])
    finish = [
        rule(
            "f",
            READ,
            when("message.type", "is", pick("email")),
            do("finishMessages", rule=pick("adds")),
        )
    ]
    assert problems_of(finish[0] | {}) == "there is no rule called adds"  # no such rule, on or off
    assert problems(finish[0], MANIFESTS, IDS | {"rule": {"adds"}}) == []
    walk.core.rules += finish
    row = walk.mail("", SHOP, "Hello", references=["m1"])
    assert (row["todo"], row["done"]) == ([], 1)


PRIVATE = [
    rule(
        "private",
        run("bill", message=ref("trigger.message")),
        when("bill.isBill", "is", True),
        do("summariseThread", summariser=pick("none")),
    ),
    rule(
        "other",
        run("bill", message=ref("trigger.message")),
        when("bill.isBill", "is", True),
        do("labelThread", label=pick("lb_x")),
    ),
]


def test_a_rule_that_is_off_keeps_no_text_back():
    for text, summary in (
        (PRIVATE, "none"),
        ([PRIVATE[0] | {"enabled": False}, PRIVATE[1]], "standard"),
    ):
        walk = Walk("", yours=text, replace=[swap("bill", crashes)])
        assert walk.mail("", POWER, "Your bill")["summary"] == summary


def test_a_starting_rule_is_turned_off_the_same_way():
    walk = Walk("", yours=[], off=["spam-check", "answers"])
    first = walk.mail("", SHOP, "Hello")
    walk.core.you_move(first["thread"], "desk")
    assert walk.mail("", SHOP, "Re", references=["m1"])["place"] == "desk"
    (answers,) = [r for r in walk.core.rules if r["id"] == "answers"]
    assert answers["enabled"] is False
    answers["enabled"] = True
    assert walk.mail("", SHOP, "Re", references=["m1"])["place"] == "now"
