import json
import random

import pytest

from rulespike.notation import parse, show, to_json
from rulespike.setup import FILES, RULES, load


@pytest.mark.parametrize("name", FILES)
def test_the_shipped_rules_go_both_ways_and_match_their_json(name):
    rules = load(name)
    assert parse(show(rules)) == rules
    assert json.loads((RULES / f"{name}.json").read_text()) == rules
    assert to_json(rules) == (RULES / f"{name}.json").read_text()
    assert show(rules) == (RULES / f"{name}.txt").read_text().split("\n\n", 1)[1].rstrip()


TEXTS = [
    "",
    "a, b=c",
    'say "hi"',
    "back\\slash",
    "# not a comment",
    "now",
    "true",
    "a.b",
    "| x",
    "Māori",
]
VALUES = [
    *TEXTS,
    0,
    -3,
    2.5,
    True,
    False,
    {"ref": "a.b"},
    {"id": "now"},
    {"id": "lb_x-1"},
    {"id": "B"},
]


def random_rule(rng):
    def args():
        names = rng.sample(["place", "it", "text", "day"], rng.randint(0, 3))
        return {"args": {n: rng.choice(VALUES) for n in names}} if names else {}

    steps = []
    for _ in range(rng.randint(0, 6)):
        op = rng.choice(
            ["is", "isNot", "contains", "containsNot", "startsWith", "endsWith", "atLeast"]
        )
        name = {"as": "it"} if rng.random() < 0.5 else {}
        steps.append(
            rng.choice(
                [
                    {"run": "order"} | name | args(),
                    {"if": ["a.b", op, rng.choices(VALUES, k=rng.randint(1, 3))]},
                    {"if": ["a.b", "exists"]},
                    {"do": "moveThread"} | args(),
                    {"stop": True},
                ]
            )
        )
    about = "\n".join(rng.choices([*TEXTS, "stop", "  indented ", "run x"], k=rng.randint(1, 4)))
    more = {"description": about} if rng.random() < 0.7 else {}
    when = rng.choice(["message.arrives", "message.preSend", "message.saved"])
    return {"id": "r-1", "when": when, "name": rng.choice(TEXTS), **more, "steps": steps}


def test_any_rule_goes_both_ways():
    rng = random.Random(1)
    for _ in range(500):
        rules = [random_rule(rng) for _ in range(rng.randint(1, 3))]
        assert parse(show(rules)) == rules
        assert json.loads(to_json(rules)) == rules


def test_except_is_one_more_if():
    line = "  if contacts.labels containsNot lb_family, lb_x"
    rules = parse(f'rule r "R"\n{line}')
    assert rules[0]["steps"] == [
        {"if": ["contacts.labels", "containsNot", [{"id": "lb_family"}, {"id": "lb_x"}]]}
    ]
    assert show(rules) == f'rule r "R"\n{line}'


def test_a_description_that_looks_like_a_step_is_not_one():
    (rule,) = parse('rule r "R"\n  | Two lines.\n  | stop\n  run message message=trigger.message')
    assert rule["description"] == "Two lines.\nstop"
    assert rule["steps"] == [{"run": "message", "args": {"message": {"ref": "trigger.message"}}}]


@pytest.mark.parametrize(
    "line",
    [
        "stop now",
        "if message.from is",
        "if message.from equals 1",
        "if message.from exists 1",
        "if message.from containsNot",
        "if message.from startsWith",
        'if message.from is "a" "b"',
        "if from is 1",
        "moveThread archive",
        "moveThread now",
        "moveThread place=now place=day",
        "moveThread place:now",
        "moveThread place=place:now",
        "moveThread place=1st",
        "moveThread place=-now",
        "moveThread place=a.b.c",
        "moveThread to now",
        "tagThread my.parcel=order.tracking",
        'moveThread "unclosed',
        "moveThread now day",
        "moveThread date=",
        "run",
        "run order as",
        "stop\n | a description below a step",
    ],
)
def test_what_is_not_a_step_is_refused_with_its_line(line):
    with pytest.raises(ValueError, match=r"line [23]"):
        parse(f'rule r "R"\n  {line}')
