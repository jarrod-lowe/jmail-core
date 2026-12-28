"""A rule that is turned off: `"enabled": false`, on any rule but the two after everything."""

import pytest
from test_check import MANIFESTS

from rulespike import core
from rulespike.check import problems
from rulespike.handler import run_groups
from rulespike.notation import parse, show, to_json
from rulespike.setup import IDS, load
from rulespike.walks import POWER, SHOP, Walk, crashes, swap

LABEL = """
rule a "A" off
  | Not now.
  run message
  if message.type is email
  labelThread label=lb_x
"""


def test_the_notation_says_off_and_nothing_when_on():
    (rule,) = parse(LABEL)
    assert rule["enabled"] is False
    assert show([rule]) == LABEL.strip()
    assert '"name": "A", "enabled": false' in to_json([rule])
    (on,) = parse(LABEL.replace(" off", ""))
    assert "enabled" not in on
    assert show([on]) == show([on | {"enabled": True}]) == LABEL.replace(" off", "").strip()


@pytest.mark.parametrize("end", ["on", "OFF", '"off"', "off off", "enabled=false"])
def test_only_off_can_follow_the_name(end):
    with pytest.raises(ValueError, match="line 1"):
        parse(f'rule a "A" {end}')


def problems_of(rule, **more):
    return " ".join(problems(rule, MANIFESTS, IDS, **more))


@pytest.mark.parametrize("enabled", ["false", "off", 0, 1, None, []])
def test_enabled_is_true_or_false(enabled):
    (rule,) = parse(LABEL)
    for good in (True, False):
        assert problems_of(rule | {"enabled": good}) == ""
    assert "enabled is true or false" in problems_of(rule | {"enabled": enabled})


def test_the_two_after_everything_cant_be_off():
    for rule in load("after"):
        assert problems_of(rule | {"enabled": True}, yours=False) == ""
        assert "can't be turned off" in problems_of(rule | {"enabled": False}, yours=False)
    for rule in load("first") + load("last"):
        assert problems_of(rule | {"enabled": False}, yours=False) == ""
    # And if that were stored anyway, they still run.
    walk = Walk("", yours=[])
    for rule in walk.core.after["rules"]:
        rule["enabled"] = False
    assert walk.mail("", SHOP, "Hello")["rules"] == ["Join", "No place yet"]


def test_a_rule_that_is_off_gets_the_usual_checks():
    text = (
        'rule r "R" off\n  run message\n  joinThread thread=th_backups\n  labelThread label=lb_none'
    )
    found = problems_of(*parse(text))
    for why in ("no label called lb_none", "check of who sent it", "before its first if"):
        assert why in found


def test_the_handler_never_sees_it_and_it_keeps_its_place(monkeypatch):
    seen = []

    def spy(groups, *more):
        seen.extend(rule["id"] for group in groups for rule in group["rules"])
        return run_groups(groups, *more)

    monkeypatch.setattr(core, "run_groups", spy)
    first = (
        LABEL.replace("rule a", "rule first")
        .replace(" off", "")
        .replace("label=lb_x", "label=lb_y")
    )
    walk = Walk("", yours=parse(first + LABEL + first.replace("rule first", "rule third")))
    assert walk.mail("", SHOP, "Hello")["labels"] == ["y"]
    assert "a" not in seen and {"first", "third"} < set(seen)
    rules = walk.core.groups[1]["rules"]
    assert [rule["id"] for rule in rules] == ["first", "a", "third"]
    # On again, from the next message.
    seen.clear()
    rules[1]["enabled"] = True
    assert walk.mail("", SHOP, "Hello")["labels"] == ["x", "y"]
    assert seen.index("first") < seen.index("a") < seen.index("third")
    assert walk.core.threads["th_2"]["labels"].keys() == {"lb_y"}


def test_what_it_added_can_still_be_finished():
    adds = 'rule adds "Adds"\n addMessage type=next-step text="Look"'
    walk = Walk("", yours=parse(adds))
    walk.mail("", SHOP, "Hello")
    walk.core.groups[1]["rules"][0]["enabled"] = False
    finish = parse('rule f "F"\n run message\n if message.type is email\n finishMessages rule=adds')
    assert problems_of(finish[0] | {}) == "there is no rule called adds"  # no such rule, on or off
    assert problems(finish[0], MANIFESTS, IDS | {"rule": {"adds"}}) == []
    walk.core.groups[1]["rules"] += finish
    row = walk.mail("", SHOP, "Hello", references=["m1"])
    assert (row["todo"], row["done"]) == ([], 1)


PRIVATE = """
rule private "Private"
  run bill
  if bill.isBill is true
  summariseThread summariser=none

rule other "Other"
  run bill
  if bill.isBill is true
  labelThread label=lb_x
"""


def test_a_rule_that_is_off_keeps_no_text_back():
    for text, summary in (
        (PRIVATE, "none"),
        (PRIVATE.replace('"Private"', '"Private" off'), "standard"),
    ):
        walk = Walk("", yours=parse(text), replace=[swap("bill", crashes)])
        assert walk.mail("", POWER, "Your bill")["summary"] == summary


def test_a_default_is_turned_off_the_same_way():
    """The account stores only its changes, so the shipped rule is left as it was."""
    walk = Walk("", yours=[], off=["spam-check", "answers"])
    stored = {r["id"]: r for g in walk.core.groups for r in g["rules"]}
    assert [r for r in stored if stored[r].get("enabled") is False] == ["spam-check", "answers"]
    first = walk.mail("", SHOP, "Hello")
    walk.core.you_move(first["thread"], "desk")
    assert walk.mail("", SHOP, "Re", references=["m1"])["place"] == "desk"
    stored["answers"]["enabled"] = True
    assert walk.mail("", SHOP, "Re", references=["m1"])["place"] == "now"


def test_your_rule_brings_a_waiting_thread_back_only_while_answers_is_off():
    walk = Walk("", yours=parse('rule m "M"\n moveThread place=inbox'), off=["answers"])
    first = walk.mail("", SHOP, "Hello")
    (answers,) = [r for r in walk.core.groups[2]["rules"] if r["id"] == "answers"]
    for enabled, place in ((False, "inbox"), (True, "now")):
        answers["enabled"] = enabled
        walk.core.you_move(first["thread"], "desk")
        assert walk.mail("", SHOP, "Re", references=["m1"])["place"] == place
