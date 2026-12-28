"""The handler alone, with made-up modules: nothing here is about mail."""

import pytest

from rulespike.handler import run_rules
from rulespike.notation import parse


def run(text, values=None):
    calls = []

    def call(name, args, actions):
        calls.append((name, args, len(actions)))
        return (values or {}).get(name, {})

    last = parse('rule z "Z"\n act it="last"')
    actions = run_rules([*parse(text), *last], call, lambda rule, error: None)
    return [a["args"]["it"]["value"] for a in actions], calls, actions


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
        ('a.text containsNot "x", "y"', True),
        ('a.text containsNot "x", "LLO"', False),
        ('a.empty containsNot "x"', True),
        ("a.list containsNot two, three", True),
        ("a.list containsNot two, one", False),
        ("a.none containsNot one", True),
        ('a.nothing containsNot "x"', False),
        ("nobody.ran containsNot one", False),
        ('a.text containsNot "x", a.nothing', False),  # so one of the exceptions isn't known
        ('a.number containsNot "x"', False),
        ('a.nothing is "x"', False),
        ("a.nothing atLeast 0", False),
        ('a.nothing contains ""', False),
        ('a.nothing isNot "x"', True),
        ('nobody.ran isNot "x"', True),
        ("a.place is now, day", True),
        ('a.place is "now"', False),
        ("a.list contains one", True),
        ("a.list contains two", False),
        ('a.list contains "one"', False),
        ('a.texts contains "x", "TWO"', True),  # one of them, whole, in any case
        ('a.texts contains "tw"', False),
        ('a.texts containsNot "two"', False),
        ('a.text startsWith "x", "HELLO"', True),
        ('a.text startsWith "there"', False),
        ('a.text endsWith "x", "THERE"', True),
        ('a.text endsWith "hello"', False),
        ('a.spaced startsWith "re:"', True),
        ('a.spaced endsWith "  you "', True),
        ('a.text startsWith "hello there you"', False),
        ('a.texts startsWith "x", "tw"', True),  # one of them does
        ('a.texts endsWith " NE"', True),
        ('a.texts endsWith "on"', False),
        ('a.nothing startsWith "x"', False),
        ('nobody.ran endsWith "x"', False),
        ("a.text startsWith a.nothing", False),
        ('a.text startsWith a.nothing, "hello"', True),
        ("a.text startsWith a.empty", False),  # or it would hold for everything
        ("a.number startsWith 5", False),
        ("a.text endsWith 5", False),
        ('a.none startsWith "x"', False),
        ('a.list startsWith "o"', False),
    ],
)
def test_conditions(condition, holds):
    values = {
        "text": "Hello there",
        "number": 5,
        "zero": 0,
        "empty": "",
        "spaced": " Re: you ",
        "none": [],
        "place": {"id": "now"},
        "list": [{"id": "one"}],
        "texts": ["One", "Two"],
    }
    done, _, _ = run(f'rule r "R"\n run a\n if {condition}\n act it="yes"', {"a": values})
    assert done == (["yes"] if holds else []) + ["last"]


def test_a_failed_if_ends_the_rule_but_not_what_came_before_it():
    text = 'rule r "R"\n run a\n act it=1\n if a.x exists\n act it=2\n stop\n'
    text += 'rule s "S"\n act it=3'
    assert run(text)[0] == [1, 3, "last"]


def test_nothing_below_a_stop_runs():
    text = 'rule r "R"\n act it=1\n stop\nrule s "S"\n act it=2'
    assert run(text)[0] == [1]
    # What is left of an iterator is what it skipped. Core uses that.
    rules = iter(parse(text))
    run_rules(rules, None, None)
    assert [rule["id"] for rule in rules] == ["s"]


def test_a_missing_value_skips_the_action_and_drops_the_argument():
    text = 'rule r "R"\n run a\n run b x=a.nothing y=a.n\n'
    text += " act it=a.no\n act it=1 more=a.nothing\n act it=2"
    done, calls, _ = run(text, {"a": {"n": 7}})
    assert done == [2, "last"]
    assert calls[1] == ("b", {"y": {"value": 7, "source": "a.n"}}, 0)


def test_a_run_that_says_nothing_does_not_end_the_rule():
    assert run('rule r "R"\n run a\n act it=1\n stop\nrule s "S"\n act it=2')[0] == [1]


def test_a_rule_that_breaks_ends_there_and_the_next_one_runs():
    rules = parse('rule r "R"\n act it=1\n act it=2\n stop\nrule s "S"\n act it=3')
    rules[0]["steps"].insert(1, {"if": []})
    broke = []
    actions = run_rules(rules, None, lambda rule, error: broke.append(rule["id"]))
    assert [a["args"]["it"]["value"] for a in actions] == [1, 3]
    assert broke == ["r"]


def test_names_belong_to_one_rule():
    text = 'rule r "R"\n run a as b\n act it=b.x\n act it=a.x\n'
    text += 'rule s "S"\n act it=a.x\n act it=b.x'
    assert run(text, {"a": {"x": 1}})[0] == [1, "last"]


def test_an_action_says_which_module_its_value_came_from_whatever_the_rule_called_it():
    _, _, actions = run('rule r "R"\n run a as b\n act it=b.x other=5', {"a": {"x": 1}})
    assert actions[0]["args"]["it"] == {"value": 1, "source": "a.x"}
    assert actions[0]["args"]["other"] == {"value": 5, "source": None}


def test_a_module_is_shown_what_was_collected_so_far():
    _, calls, _ = run('rule r "R"\n run a\n act it=1\n run a')
    assert [so_far for _, _, so_far in calls] == [0, 1]
