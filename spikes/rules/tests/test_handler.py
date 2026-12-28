"""The handler alone, with made-up modules: nothing here is about mail."""

import pytest

from rulespike.handler import run_groups
from rulespike.notation import parse


def run(text, values=None, ends_everything=False):
    calls = []

    def call(name, args, actions):
        calls.append((name, args, len(actions)))
        return (values or {}).get(name, {})

    rules = parse(text)
    group = {"name": "g", "rules": rules, "stopEndsEverything": ends_everything}
    after = {
        "name": "h",
        "rules": parse('rule z "Z"\n act with="after"'),
        "stopEndsEverything": True,
    }
    actions = run_groups([group, after], call, lambda rule, error: None)
    return [a["args"]["with"]["value"] for a in actions], calls, actions


@pytest.mark.parametrize(
    ("condition", "holds"),
    [
        ('a.text is "HELLO there"', True),
        ('a.text is "x", "hello there"', True),
        ('a.text is "hello"', False),
        ('a.text contains "x", "LLO"', True),
        ('a.text contains "x"', False),
        ('a.text isNot "x", "y"', True),
        ('a.text isNot "x", "hello there"', False),
        ("a.number atLeast 5", True),
        ("a.number atLeast 6", False),
        ("a.text atLeast 1", False),
        ("a.number is a.number", True),
        ("a.number is a.nothing", False),
        ("a.zero exists", True),
        ("a.nothing exists", False),
        ("a.nothing missing", True),
        ("a.zero missing", False),
        ('a.nothing is "x"', False),
        ("a.nothing atLeast 0", False),
        ('a.nothing contains ""', False),
        ('a.nothing isNot "x"', True),
        ('nobody.ran isNot "x"', True),
        ("a.place is place:now, place:day", True),
        ('a.place is "now"', False),
        ("a.list contains group:one", True),
        ("a.list contains group:two", False),
        ('a.list contains "one"', False),
    ],
)
def test_conditions(condition, holds):
    values = {
        "text": "Hello there",
        "number": 5,
        "zero": 0,
        "place": {"place": "now"},
        "list": [{"group": "one"}],
    }
    done, _, _ = run(f'rule r "R"\n run a\n if {condition}\n act with="yes"', {"a": values})
    assert done == (["yes"] if holds else []) + ["after"]


def test_a_failed_if_ends_the_rule_but_not_what_came_before_it():
    text = 'rule r "R"\n run a\n act with=1\n if a.x exists\n act with=2\n stop\n'
    text += 'rule s "S"\n act with=3'
    assert run(text)[0] == [1, 3, "after"]


def test_a_stop_ends_its_group_or_everything():
    text = 'rule r "R"\n act with=1\n stop\nrule s "S"\n act with=2'
    assert run(text)[0] == [1, "after"]
    assert run(text, ends_everything=True)[0] == [1]


def test_a_missing_value_skips_the_action_and_drops_the_argument():
    text = 'rule r "R"\n run a\n run b x=a.nothing y=a.n\n'
    text += " act with=a.no\n act with=1 more=a.nothing\n act with=2"
    done, calls, _ = run(text, {"a": {"n": 7}})
    assert done == [2, "after"]
    assert calls[1] == ("b", {"y": 7}, 0)


def test_a_run_that_says_nothing_does_not_end_the_rule():
    assert run('rule r "R"\n run a\n act with=1\n stop\nrule s "S"\n act with=2')[0] == [1, "after"]


@pytest.mark.parametrize("ends_everything", [True, False])
def test_a_rule_that_breaks_ends_there_and_the_next_one_runs(ends_everything):
    rules = parse('rule r "R"\n act with=1\n act with=2\n stop\nrule s "S"\n act with=3')
    rules[0]["steps"].insert(1, {"if": []})
    group = {"name": "g", "rules": rules, "stopEndsEverything": ends_everything}
    broke = []
    actions = run_groups([group], None, lambda rule, error: broke.append(rule["id"]))
    assert [a["args"]["with"]["value"] for a in actions] == [1, 3]
    assert broke == ["r"]


def test_names_belong_to_one_rule():
    text = 'rule r "R"\n run a as b\n act with=b.x\n act with=a.x\n'
    text += 'rule s "S"\n act with=a.x\n act with=b.x'
    assert run(text, {"a": {"x": 1}})[0] == [1, "after"]


def test_an_action_says_which_module_its_value_came_from_whatever_the_rule_called_it():
    _, _, actions = run('rule r "R"\n run a as b\n act with=b.x other=5', {"a": {"x": 1}})
    assert actions[0]["args"]["with"] == {"value": 1, "source": "a.x"}
    assert actions[0]["args"]["other"] == {"value": 5, "source": None}


def test_a_module_is_shown_what_was_collected_so_far():
    _, calls, _ = run('rule r "R"\n run a\n act with=1\n run a')
    assert [so_far for _, _, so_far in calls] == [0, 1]
