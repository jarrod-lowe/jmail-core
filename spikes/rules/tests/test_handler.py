"""The handler alone, with made-up modules: nothing here is about mail."""

import pytest

from rulespike.build import STOP, do, pick, ref, rule, run, when
from rulespike.handler import run_rules


def outcome(text, values=None):
    calls = []

    def call(name, args, actions):
        calls.append((name, args, len(actions)))
        return (values or {}).get(name, {})

    last = [rule("z", do("act", it="last"))]
    actions = run_rules([*text, *last], call, lambda rule, error: None)
    return [a["args"]["it"]["value"] for a in actions], calls, actions


@pytest.mark.parametrize(
    ("condition", "holds"),
    [
        (when("a.text", "is", "HELLO there"), True),
        (when("a.text", "is", "x", "hello there"), True),
        (when("a.text", "is", "hello"), False),
        (when("a.text", "contains", "x", "LLO"), True),
        (when("a.text", "contains", "x"), False),
        (when("a.text", "isNot", "x", "y"), True),
        (when("a.text", "isNot", "x", "hello there"), False),
        (when("a.number", "atLeast", 5), True),
        (when("a.number", "atLeast", 6), False),
        (when("a.text", "atLeast", 1), False),
        (when("a.number", "is", ref("a.number")), True),
        (when("a.number", "is", ref("a.nothing")), False),
        (when("a.zero", "exists"), True),
        (when("a.nothing", "exists"), False),
        (when("a.nothing", "missing"), True),
        (when("a.zero", "missing"), False),
        (when("a.text", "containsNot", "x", "y"), True),
        (when("a.text", "containsNot", "x", "LLO"), False),
        (when("a.empty", "containsNot", "x"), True),
        (when("a.list", "containsNot", pick("two"), pick("three")), True),
        (when("a.list", "containsNot", pick("two"), pick("one")), False),
        (when("a.none", "containsNot", pick("one")), True),
        (when("a.nothing", "containsNot", "x"), False),
        (when("nobody.ran", "containsNot", pick("one")), False),
        (
            when("a.text", "containsNot", "x", ref("a.nothing")),
            False,
        ),  # so one of the exceptions isn't known
        (when("a.number", "containsNot", "x"), False),
        (when("a.nothing", "is", "x"), False),
        (when("a.nothing", "atLeast", 0), False),
        (when("a.nothing", "contains", ""), False),
        (when("a.nothing", "isNot", "x"), True),
        (when("nobody.ran", "isNot", "x"), True),
        (when("a.place", "is", pick("now"), pick("day")), True),
        (when("a.place", "is", "now"), False),
        (when("a.list", "contains", pick("one")), True),
        (when("a.list", "contains", pick("two")), False),
        (when("a.list", "contains", "one"), False),
        (when("a.texts", "contains", "x", "TWO"), True),  # one of them, whole, in any case
        (when("a.texts", "contains", "tw"), False),
        (when("a.texts", "containsNot", "two"), False),
        (when("a.text", "startsWith", "x", "HELLO"), True),
        (when("a.text", "startsWith", "there"), False),
        (when("a.text", "endsWith", "x", "THERE"), True),
        (when("a.text", "endsWith", "hello"), False),
        (when("a.spaced", "startsWith", "re:"), True),
        (when("a.spaced", "endsWith", "  you "), True),
        (when("a.text", "startsWith", "hello there you"), False),
        (when("a.texts", "startsWith", "x", "tw"), True),  # one of them does
        (when("a.texts", "endsWith", " NE"), True),
        (when("a.texts", "endsWith", "on"), False),
        (when("a.nothing", "startsWith", "x"), False),
        (when("nobody.ran", "endsWith", "x"), False),
        (when("a.text", "startsWith", ref("a.nothing")), False),
        (when("a.text", "startsWith", ref("a.nothing"), "hello"), True),
        (when("a.text", "startsWith", ref("a.empty")), False),  # or it would hold for everything
        (when("a.number", "startsWith", 5), False),
        (when("a.text", "endsWith", 5), False),
        (when("a.none", "startsWith", "x"), False),
        (when("a.list", "startsWith", "o"), False),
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
    done, _, _ = outcome([rule("r", run("a"), condition, do("act", it="yes"))], {"a": values})
    assert done == (["yes"] if holds else []) + ["last"]


def test_a_failed_if_ends_the_rule_but_not_what_came_before_it():
    text = [
        rule("r", run("a"), do("act", it=1), when("a.x", "exists"), do("act", it=2), STOP),
        rule("s", do("act", it=3)),
    ]
    assert outcome(text)[0] == [1, 3, "last"]


def test_nothing_below_a_stop_runs():
    text = [rule("r", do("act", it=1), STOP), rule("s", do("act", it=2))]
    assert outcome(text)[0] == [1]
    # What is left of an iterator is what it skipped. Core uses that.
    rules = iter(text)
    run_rules(rules, None, None)
    assert [rule["id"] for rule in rules] == ["s"]


def test_a_missing_value_is_passed_on_as_none_and_drops_the_argument_of_a_run():
    text = [
        rule(
            "r",
            run("a"),
            run("b", x=ref("a.nothing"), y=ref("a.n")),
            do("act", it=ref("a.no")),
            do("act", it=1, more=ref("a.nothing")),
            do("act", it=2),
        )
    ]
    done, calls, _ = outcome(text, {"a": {"n": 7}})
    assert done == [None, 1, 2, "last"]  # core skips the first two
    assert calls[1] == ("b", {"y": {"value": 7, "source": "a.n"}}, 0)


def test_a_run_that_says_nothing_does_not_end_the_rule():
    assert outcome([rule("r", run("a"), do("act", it=1), STOP), rule("s", do("act", it=2))])[0] == [
        1
    ]


def test_a_rule_that_breaks_ends_there_and_the_next_one_runs():
    rules = [rule("r", do("act", it=1), do("act", it=2), STOP), rule("s", do("act", it=3))]
    rules[0]["steps"].insert(1, {"if": []})
    broke = []
    actions = run_rules(rules, None, lambda rule, error: broke.append(rule["id"]))
    assert [a["args"]["it"]["value"] for a in actions] == [1, 3]
    assert broke == ["r"]


def test_names_belong_to_one_rule():
    text = [
        rule("r", run("a", "b"), do("act", it=ref("b.x")), do("act", it=ref("a.x"))),
        rule("s", do("act", it=ref("a.x")), do("act", it=ref("b.x"))),
    ]
    assert outcome(text, {"a": {"x": 1}})[0] == [1, None, None, None, "last"]


def test_an_action_says_which_module_its_value_came_from_whatever_the_rule_called_it():
    _, _, actions = outcome(
        [rule("r", run("a", "b"), do("act", it=ref("b.x"), other=5))], {"a": {"x": 1}}
    )
    assert actions[0]["args"]["it"] == {"value": 1, "source": "a.x"}
    assert actions[0]["args"]["other"] == {"value": 5, "source": None}


def test_a_module_is_shown_what_was_collected_so_far():
    _, calls, _ = outcome([rule("r", run("a"), do("act", it=1), run("a"))])
    assert [so_far for _, _, so_far in calls] == [0, 1]
