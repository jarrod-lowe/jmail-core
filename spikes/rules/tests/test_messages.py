"""What `addMessage` adds is a message like any other, but a private one. Core goes by the flags of
its type, so a next step gets nothing special."""

from pathlib import Path

import pytest

from rulespike import core
from rulespike.notation import parse
from rulespike.setup import account
from rulespike.types import TYPES
from rulespike.walks import SHOP, Walk

MADE_UP = {"sends": False, "private": True, "untilDone": True}
RULES = """
rule adds "Adds"
  run message message=trigger.message
  if message.from is "orders@shop.example"
  joinThread thread=th_backups
  if message.subject contains "add"
  addMessage type={type} text="Look at it"

rule finishes "Finishes"
  run message message=trigger.message
  if message.subject contains "finish"
  finishMessages rule=adds

rule clears "Clears"
  run message message=trigger.message
  if message.subject contains "clear"
  moveThread place=archive wholeThread=true
"""


def walk_with(message_type):
    walk = Walk("", yours=parse(RULES.replace("{type}", message_type)))
    walk.core.threads["th_backups"]["place"] = "inbox"
    return walk


def added(walk):
    return [m for m in walk.core.messages.values() if m["by"] not in ("them", "you")]


def test_it_is_a_message_in_the_thread_just_after_the_one_that_caused_it():
    walk = walk_with("next-step")
    walk.mail("", SHOP, "add")
    walk.mail("", SHOP, "Hello")
    first, step, second = walk.core.threads["th_backups"]["messages"]
    assert (first, second) == ("m1", "m2")
    assert walk.core.messages[step] == {
        "type": "next-step",
        "text": "Look at it",
        "private": True,
        "by": "adds",
        "thread": "th_backups",
        "done": None,
    }
    assert "steps" not in walk.core.threads["th_backups"]


@pytest.mark.parametrize("message_type", ["next-step", "chore"])
def test_any_type_with_until_done_works_the_same(monkeypatch, message_type):
    """`chore` is made up here, and core has never heard of it."""
    monkeypatch.setitem(TYPES, "chore", MADE_UP)
    walk = walk_with(message_type)
    for _ in range(2):  # the second has the last one still open, so it adds nothing
        assert walk.mail("", SHOP, "add")["todo"] == ["Look at it"]
    assert walk.mail("", SHOP, "clear")["place"] == "inbox"
    row = walk.mail("", SHOP, "finish and clear")
    assert (row["todo"], row["done"], row["place"]) == ([], 1, "archive")
    assert walk.mail("", SHOP, "add")["todo"] == ["Look at it"]
    assert [(m["type"], bool(m["done"])) for m in added(walk)] == [
        (message_type, True),
        (message_type, False),
    ]


def test_done_says_who_and_when_and_undoing_it_clears_both():
    walk = walk_with("next-step")
    walk.mail("", SHOP, "add")
    walk.core.hours_pass(5)
    walk.mail("", SHOP, "finish")
    step = walk.core.messages["m1", "adds"]
    assert step["done"] == {"by": "finishes", "at": 5}
    walk.core.you_finish(("m1", "adds"))  # it is done already, so this changes nothing
    assert step["done"] == {"by": "finishes", "at": 5}
    walk.core.you_reopen(("m1", "adds"))
    assert step["done"] is None
    # It is open again, and you have done something here by hand.
    assert walk.mail("", SHOP, "clear")["todo"] == ["Look at it"]
    walk.core.hours_pass(2)
    walk.core.you_finish(("m1", "adds"))
    assert step["done"] == {"by": "you", "at": 7}
    assert walk.mail("", SHOP, "clear")["place"] == "inbox"


def test_no_rule_finishes_what_you_reopened_or_adds_another_beside_it():
    walk = walk_with("next-step")
    walk.mail("", SHOP, "add")
    walk.mail("", SHOP, "finish")
    walk.core.you_reopen(("m1", "adds"))
    for subject in ("finish", "finish and add", "add", "finish"):
        row = walk.mail("", SHOP, subject)
        assert (row["todo"], row["done"]) == (["Look at it"], 0)
        assert "Finishes" not in row["rules"]
    # Once you finish it, the rule starts afresh.
    walk.core.you_finish(("m1", "adds"))
    row = walk.mail("", SHOP, "add")
    assert (row["todo"], row["done"]) == (["Look at it"], 1)
    row = walk.mail("", SHOP, "finish")
    assert (row["todo"], row["done"]) == ([], 2)


def test_what_you_reopened_takes_no_room_from_what_a_rule_may_finish():
    adds = "".join(f'\nrule a{n} "A"\n addMessage type=next-step text="{n}"' for n in range(4))
    walk = Walk("", yours=parse(adds))
    walk.mail("", SHOP, "Hello")
    walk.mail("", SHOP, "Hello", references=["m1"])
    for message in (("m1", "a0"), ("m1", "a1")):
        walk.core.you_finish(message)
        walk.core.you_reopen(message)
    walk.core.rules = account(
        parse('rule f "F"\n' + "\n".join(f" finishMessages rule=a{n}" for n in range(4)))
    )
    assert walk.mail("", SHOP, "Hello", references=["m1"])["todo"] == ["0", "1"]


def test_what_has_no_until_done_cant_be_finished_by_hand():
    walk = walk_with("note")
    walk.mail("", SHOP, "add")
    for message in ("m1", ("m1", "adds")):
        walk.core.you_finish(message)
        walk.core.you_reopen(message)
        assert "done" not in walk.core.messages[message]


def test_the_first_rule_to_finish_it_is_the_one_that_did():
    text = "".join(f'\nrule f{n} "F"\n finishMessages rule=adds' for n in (1, 2))
    walk = walk_with("next-step")
    walk.mail("", SHOP, "add")
    walk.core.rules = account(parse(text))
    walk.mail("", SHOP, "Hello", references=["m1"])
    assert walk.core.messages["m1", "adds"]["done"]["by"] == "f1"


def test_one_added_by_the_same_email_keeps_the_thread_too():
    assert walk_with("next-step").mail("", SHOP, "add, clear")["place"] == "inbox"


def test_a_rule_adds_one_for_each_email():
    """Its ID comes from the rule and the email, so a second would take the place of the first."""
    text = 'rule r "R"\n addMessage type=note text="1"\n addMessage type=next-step text="2"'
    walk = Walk("", yours=parse(text))
    walk.mail("", SHOP, "Hello")
    assert [m["text"] for m in added(walk)] == ["1"]


def test_one_with_no_until_done_is_added_once_to_a_thread_ever():
    walk = walk_with("note")
    # It is never open, so the thread can be archived, and there is nothing to finish.
    row = walk.mail("", SHOP, "add, clear")
    assert (row["todo"], row["done"], row["place"]) == ([], 0, "archive")
    assert "Finishes" not in walk.mail("", SHOP, "add, finish")["rules"]
    (note,) = added(walk)
    assert (note["type"], "done" in note) == ("note", False)


def test_each_thread_and_each_rule_has_its_own():
    """Even a rule whose ID is the word core uses for who sent a message."""
    text = """
rule them "One"
  addMessage type=note text="1"

rule two "Two"
  addMessage type=note text="2"
"""
    walk = Walk("", yours=parse(text))
    first = walk.mail("", SHOP, "Hello")
    walk.mail("", SHOP, "Re", references=[first["message"]])
    walk.core.new_thread("inbox", "th_old")
    walk.mail("", SHOP, "Another")
    notes = [(m["by"], m["thread"]) for m in walk.core.messages.values() if m["private"]]
    assert notes == [("them", "th_2"), ("two", "th_2"), ("them", "th_4"), ("two", "th_4")]


def test_a_rule_called_them_can_add_to_a_thread_with_mail_in_it():
    walk = Walk("", yours=[])
    first = walk.mail("", SHOP, "Hello")
    walk.core.rules = account(parse('rule them "T"\n addMessage type=note text="1"'))
    walk.mail("", SHOP, "Re", references=[first["message"]])
    assert [m["text"] for m in walk.core.messages.values() if m["private"]] == ["1"]


@pytest.mark.parametrize(("private", "place"), [(False, "inbox"), (True, "spam")])
def test_a_private_message_isnt_something_you_wrote_to_anybody(private, place):
    """An answer to you is above the rules that file mail. A note, yours or a rule's, isn't one."""
    file = 'rule f "File"\n joinThread thread=new\n moveThread place=spam'
    walk = walk_with("next-step")
    walk.mail("", SHOP, "add")
    walk.write("th_backups", "you1", private=private)
    walk.core.rules = account(parse(file))
    row = walk.mail("", SHOP, "Re", references=["m1"])
    assert (row["thread"] == "th_backups", row["place"]) == (not private, place)


def test_nor_is_it_mail_that_came():
    """So it isn't unread, no mail can refer to it, and it doesn't keep a thread from being
    archived, though no rule of yours joined it to one."""
    walk = walk_with("note")
    walk.mail("", SHOP, "add")
    walk.write("th_backups", "note1", private=True)
    walk.core.threads["th_backups"]["kept"] = False
    unread = [m for m, message in walk.core.messages.items() if message.get("read") is False]
    assert unread == ["m1"]
    reply = walk.mail("", "x@y.example", "Re", references=["note1"])
    assert reply["thread"] != "th_backups"
    assert walk.mail("", SHOP, "clear")["place"] == "archive"


def test_no_email_can_take_the_id_of_one():
    walk = walk_with("next-step")
    walk.mail("", SHOP, "add")
    ids = [m for m, message in walk.core.messages.items() if message["private"]]
    assert ids and not any(isinstance(m, str) for m in ids)


def test_core_names_no_type():
    code = Path(core.__file__).read_text()
    assert not [name for name in TYPES if f'"{name}"' in code]
