"""What core guarantees, whatever the rules say."""

import random

import pytest

from rulespike.core import PLACES
from rulespike.notation import parse
from rulespike.setup import load
from rulespike.walks import CI, COURIER, NAS, POWER, SHOP, SISTER, WINNER, Walk

ANYONE_JOINS = """
rule careless "Careless"
  run message
  run order
  joinThread order.thread
  tagThread order.number
  tagThread order.tracking
"""


def test_a_forged_sender_joins_and_tags_nothing_even_with_a_careless_rule():
    """`check` refuses this rule. Core doesn't rely on that."""
    walk = Walk("", yours=parse(ANYONE_JOINS))
    forged = walk.mail("", SHOP, "Hello", "TRK-A1", verified=False)
    real = walk.mail("", SHOP, "Order 1001", "TRK-A1")
    again = walk.mail("", SHOP, "Hello", "TRK-A1", verified=False)
    assert len({forged["thread"], real["thread"], again["thread"]}) == 3
    assert walk.mail("", SHOP, "Hello", "TRK-A1")["thread"] == real["thread"]


def test_a_thread_in_spam_isnt_joined():
    walk = Walk("")
    order = walk.mail("", SHOP, "Order 1001", "Thank you.")
    walk.core.you_move(order["thread"], "spam")
    by_tag = walk.mail("", SHOP, "Order 1001", "Thank you.")
    by_reply = walk.mail("", "x@y.example", "Re", references=[order["message"]])
    assert len({order["thread"], by_tag["thread"], by_reply["thread"]}) == 3
    # The tag has moved on, so the order carries on in its new thread.
    assert walk.mail("", SHOP, "Order 1001")["thread"] == by_tag["thread"]


def test_a_delivery_that_is_repeated_changes_nothing():
    walk = Walk("")
    draft = walk.draft(SHOP, "Order 1001", "Thank you.")
    walk.commit("", draft)
    assert walk.core.commit(walk.draft(SHOP, "Order 1001", id="m1")) is None
    assert len(walk.core.messages) == 1


BLOCK = """
rule all "Everything"
  run message
  addLabel label:lb_x
  addMessage type:next-step text="Read it"
  tagThread message.subject
  summary text="Something came"
  notify true

rule block "Block"
  run message
  if message.claimedFrom is "pest@pest.example"
  moveTo place:spam
"""


@pytest.mark.parametrize("verified", [True, False])
def test_blocking_goes_by_the_claimed_address_and_never_takes_a_conversation(verified):
    walk = Walk("", yours=parse(BLOCK))
    row = walk.mail("", "pest@pest.example", "Hi", verified=verified)
    assert (row["place"], row["summary"], row["notify"]) == ("spam", "none", False)
    assert (row["labels"], row["steps"]) == ([], [])
    assert walk.core.threads[row["thread"]]["tags"] == set()
    old = walk.mail("", SHOP, "Hello")
    reply = {"references": [old["message"]], "verified": verified}
    row = walk.mail("", "pest@pest.example", "Re: Hello", **reply)
    assert (row["thread"], row["place"]) == (old["thread"], "inbox")


@pytest.mark.parametrize(
    ("before", "to", "after"),
    [
        ("archive", "archive", "archive"),
        ("archive", "now", "now"),
        ("trash", "archive", "archive"),
        ("inbox", "archive", "inbox"),
        ("now", "archive", "now"),
        ("inbox", "now", "inbox"),
        ("desk", "archive", "desk"),
        ("desk", "inbox", "now"),  # not a choice, so "Answers" decides
        ("archive", "trash", "archive"),
        ("archive", "nowhere", "inbox"),  # no such place, so "Back again" decides
    ],
)
def test_when_your_rule_moves_a_thread_that_is_already_here(before, to, after):
    text = f'rule m "M"\n run message\n if message.subject is "move"\n moveTo place:{to}'
    walk = Walk("", yours=parse(text))
    first = walk.mail("", SHOP, "Hello")
    walk.core.you_move(first["thread"], before)
    row = walk.mail("", SHOP, "move", references=[first["message"]])
    assert (row["thread"], row["place"]) == (first["thread"], after)


def test_an_out_of_office_reply_leaves_the_thread_waiting():
    walk = Walk("")
    first = walk.mail("", SHOP, "Hello")
    walk.core.you_move(first["thread"], "desk")
    reply = {"references": [first["message"]]}
    assert walk.mail("", "x@y.example", "Away", automatic=True, **reply)["place"] == "desk"
    assert walk.mail("", "x@y.example", "Yes", **reply)["place"] == "now"


def test_a_day_no_module_should_have_given_isnt_used():
    """`bill.due` with no `dates` between. Core has a limit of its own."""
    text = 'rule b "B"\n run bill\n moveTo place:day day=bill.due'
    walk = Walk("", yours=parse(text))
    for due, place in (("2027-03-05", "day"), ("2099-01-01", "inbox"), ("2027-02-01", "inbox")):
        assert walk.mail("", POWER, "Bill", f"Due {due}")["place"] == place


def test_moving_it_by_hand_cancels_a_delay():
    walk = Walk("")
    code = walk.mail("", "login@bank.example", "Your code is 123456")
    walk.core.you_move(code["thread"], "now")
    walk.core.hours_pass(1)
    assert walk.core.threads[code["thread"]]["place"] == "now"


# --- tags ---

TAGS = """
rule tags "Tags"
  run message
  if message.domain is "shop.example"
  run order as o
  run courier as order
  joinThread o.thread
  tagThread {tag}
"""


@pytest.mark.parametrize(
    ("tag", "stored"),
    [
        ("o.number", {("order.number", "shop.example/1001")}),
        ("order.tracking", {("courier.tracking", "TRK-A1")}),  # `order` is what the rule calls it
        ("my.parcel=o.tracking", {("my.parcel", "TRK-A1")}),
        ("order.number=o.tracking", set()),
        ('order.number="shop.example/7"', set()),
        ('"7"', set()),
    ],
)
def test_a_rule_cant_write_under_a_modules_name(tag, stored):
    walk = Walk("", yours=parse(TAGS.format(tag=tag)))
    row = walk.mail("", SHOP, "Order 1001", "TRK-A1")
    assert walk.core.threads[row["thread"]]["tags"] == stored


def test_a_reply_that_quotes_an_order_doesnt_take_its_tag():
    walk = Walk("")
    order = walk.mail("", SHOP, "Order 1001", "Thank you.")
    other = walk.mail("", SHOP, "Hello")
    walk.core.you_write(other["thread"], "you1")
    answer = walk.mail("", SHOP, "About order 1001", references=["you1"])
    assert answer["thread"] == other["thread"]
    assert walk.mail("", SHOP, "Order 1001 is on its way")["thread"] == order["thread"]


# --- any rules, in any order ---


def busy_week(walk, rng):
    """Mail of every sort, forged and repeated, with the user joining in."""
    senders = [SHOP, COURIER, CI, NAS, POWER, SISTER, "desk@clinic.example", "news@garden.example"]
    subjects = ["Order 1001", "Build failed on main", "Build passed on main", "Backup failed"]
    subjects += ["Backup succeeded", "Your bill"]
    texts = ["Thank you.", "TRK-A1", "TRK-A1 has been delivered.", WINNER]
    texts += ["Amount due. Due 2027-03-09.", "Amount due. Due 2099-01-01."]
    for _ in range(25):
        extra = {
            "verified": rng.random() < 0.7,
            "suspect": rng.random() < 0.1,
            "automatic": rng.random() < 0.2,
            "references": rng.sample(list(walk.core.messages), min(1, len(walk.core.messages))),
        }
        extra |= {"list": "a-list"} if rng.random() < 0.3 else {}
        mail = (rng.choice(senders), rng.choice(subjects), rng.choice(texts))
        before = {k: v["place"] for k, v in walk.core.threads.items()}
        row = walk.mail("", *mail, **extra)
        if not extra["verified"]:
            assert not walk.core.messages[row["message"]]["chosenByYou"]
        assert before.get(row["thread"]) != "spam"
        assert before.get(row["thread"]) is None or row["place"] not in ("spam", "trash")
        if rng.random() < 0.2:
            place = rng.choice(["now", "desk", "archive", "spam"])
            walk.core.you_move(rng.choice(list(walk.core.threads)), place)


@pytest.mark.parametrize("seed", range(40))
def test_the_guarantees_hold_with_the_rules_and_their_steps_shuffled(seed):
    rng = random.Random(seed)
    walk = Walk("")
    for group in walk.core.groups:
        rng.shuffle(group["rules"])
        if seed % 2:
            for rule in group["rules"]:
                rng.shuffle(rule["steps"])
    if seed % 3 == 0:
        rng.shuffle(walk.core.groups)
    busy_week(walk, rng)
    held = [m for thread in walk.core.threads.values() for m in thread["messages"]]
    assert sorted(held) == sorted(walk.core.messages) and len(held) == 25
    assert all(thread["place"] in PLACES for thread in walk.core.threads.values())
    assert all(walk.core.threads[m["thread"]] for m in walk.core.messages.values())


def test_with_no_rules_at_all_mail_is_stored_in_the_inbox():
    walk = Walk("")
    for group in walk.core.groups:
        group["rules"] = []
    rows = [walk.mail("", SHOP, "Hello") for _ in range(3)]
    assert len({row["thread"] for row in rows}) == 3
    assert {row["place"] for row in rows} == {"inbox"}
    assert load("first")  # the files are untouched
