"""The default rules, each of which the user can turn off. What core makes sure of mustn't depend on
any of them."""

from collections import Counter
from itertools import chain, combinations
from random import Random

import pytest
from test_core import busy_week

from rulespike.core import PLACES, STANDARD
from rulespike.notation import parse
from rulespike.setup import load, new_core
from rulespike.walks import COURIER, NAS, POWER, SHOP, SISTER, WINNER, Walk, crashes, swap

DEFAULTS = [rule["id"] for name in ("first", "last") for rule in load(name)]
EVERY_CHOICE = list(chain(*(combinations(DEFAULTS, n) for n in range(len(DEFAULTS) + 1))))
CLINIC = "desk@clinic.example"
STRANGER = "new@stranger.example"


def sent_to_the_model(walk):
    return {m for m, kept in walk.core.messages.items() if kept.get("summary") == STANDARD}


def check(walk):
    """Every message is in one thread, and every thread in one place."""
    held = [m for thread in walk.core.threads.values() for m in thread["messages"]]
    assert Counter(held) == Counter(list(walk.core.messages))
    assert all(
        m in walk.core.threads[k["thread"]]["messages"] for m, k in walk.core.messages.items()
    )
    assert all(thread["place"] in PLACES for thread in walk.core.threads.values())
    assert walk.core.log == []


def suspect(walk, *mail, **extra):
    row = walk.mail("", *mail, suspect=True, **extra)
    thread = walk.core.threads[row["thread"]]
    assert (thread["messages"][0], thread["tags"]) == (row["message"], set())
    assert all(m == row["message"] or m[0] == row["message"] for m in thread["messages"])
    reply = walk.mail("", STRANGER, "Re", references=[row["message"]])
    assert reply["thread"] != row["thread"]


def test_there_are_eight_defaults_and_the_two_after_everything_cant_be_off():
    assert len(DEFAULTS) == 8 and len(EVERY_CHOICE) == 256
    for name in ("no-thread", "no-place", "orders", "no-such-rule"):
        with pytest.raises(ValueError, match=f"{name} isn't a default rule"):
            new_core(off=[name])


def test_a_default_that_is_off_is_left_out_and_the_rest_keep_their_order():
    on = [
        r["id"]
        for group in new_core(off=["spam-check", "answers"]).rules_on()
        for r in group["rules"]
    ]
    before = [r["id"] for group in new_core().groups for r in group["rules"]]
    assert on == [r for r in before if r not in ("spam-check", "answers")]
    mine = parse('rule join "Mine"\n moveThread place=now')
    assert Walk("", yours=mine, off=["join"]).mail("", SHOP, "Hello")["place"] == "now"


@pytest.mark.parametrize("off", EVERY_CHOICE, ids=lambda off: "+".join(off) or "none")
def test_what_core_makes_sure_of_holds_whichever_are_off(off):
    walk = Walk("", off=off)
    core = walk.core
    order = walk.mail("", SHOP, "Order 1001", "Thank you.")
    core.you_write(order["thread"], "you1")
    suspect(walk, SHOP, "Order 1001", "TRK-A1", references=["you1"])
    suspect(walk, STRANGER, "Re", WINNER, references=[order["message"]], verified=False)
    clinic = [walk.mail("", CLINIC, "Results", verified=v)["message"] for v in (True, False)]
    clinic.append(walk.mail("", CLINIC, "Re", references=[order["message"]])["message"])
    suspect(walk, CLINIC, "Results", verified=False)
    clinic.append(walk.rows[-2]["message"])
    walk.mail("", STRANGER, "Re", WINNER, references=["you1"], verified=False)
    walk.mail("", NAS, "Backup failed")
    walk.mail("", POWER, "Your bill", "Amount due $120. Due 2027-03-21.")
    first = walk.mail("", SISTER, "Hello")
    for place in ("archive", "desk", "trash", "spam"):
        core.you_move(first["thread"], place)
        row = walk.mail("", STRANGER, "Re", references=[first["message"]])
        assert (row["thread"] == first["thread"]) == (place != "spam" and "join" not in off)
    walk.mail("", COURIER, "TRK-A1", "It has been delivered.", list="a-list")
    check(walk)
    sent = sent_to_the_model(walk)
    assert not sent & set(clinic)
    assert bool(sent) == ("summarise" not in off)


@pytest.mark.parametrize("seed", range(40))
def test_the_same_with_random_mail_and_a_random_choice(seed):
    rng = Random(seed)
    off = rng.choice(EVERY_CHOICE)
    walk = Walk("", off=off)
    busy_week(walk, rng)
    check(walk)
    assert not any(
        walk.core.messages[m]["message"]["claimedFrom"] == CLINIC for m in sent_to_the_model(walk)
    )
    assert "summarise" not in off or not sent_to_the_model(walk)


# --- what the user would see, with one of them off ---


def off(name, *mail, before=None, **extra):
    """An email, or a reply to one of your sister's in a thread that you have put in `before`."""
    walk = Walk("", yours=[], off=[name] if name else [])
    if before:
        first = walk.mail("", SISTER, "Hello")
        walk.core.you_move(first["thread"], before)
        extra["references"] = [first["message"]]
    row = walk.mail("", *mail, **extra)
    return row["place"], row["notify"], row["summary"], before and row["thread"] == first["thread"]


@pytest.mark.parametrize(
    ("name", "mail", "on", "without"),
    [
        (
            "suspect-mail",
            {"suspect": True},
            ("spam", False, "none", None),
            ("inbox", True, "standard", None),
        ),
        (
            "spam-check",
            {"text": WINNER},
            ("spam", False, "none", None),
            ("inbox", True, "standard", None),
        ),
        (
            "join",
            {"before": "now"},
            ("now", True, "standard", True),
            ("inbox", True, "standard", False),
        ),
        (
            "answers",
            {"before": "desk"},
            ("now", True, "standard", True),
            ("desk", False, "standard", True),
        ),
        (
            "back-again",
            {"before": "archive"},
            ("inbox", True, "standard", True),
            ("archive", False, "standard", True),
        ),
        (
            "back-again",
            {"before": "trash"},
            ("inbox", True, "standard", True),
            ("trash", False, "standard", True),
        ),
        ("summarise", {}, ("inbox", True, "standard", None), ("inbox", True, "none", None)),
        ("notify", {}, ("inbox", True, "standard", None), ("inbox", False, "standard", None)),
    ],
)
def test_what_you_would_see_with_one_off(name, mail, on, without):
    mail = {"text": "Hello"} | mail
    text = mail.pop("text")
    assert off(None, STRANGER, "Hello", text, **mail) == on
    assert off(name, STRANGER, "Hello", text, **mail) == without


def test_with_replies_to_you_off_your_own_rules_can_take_an_answer_away():
    def together(off):
        walk = Walk("", off=off)
        first = walk.mail("", SHOP, "Hello")
        walk.core.you_write(first["thread"], "you1")
        answer = walk.mail("", SHOP, "Order 1001", "Thank you.", references=["you1"])
        return answer["thread"] == first["thread"]

    assert together([])
    assert not together(["replies-to-you"])


@pytest.mark.parametrize("place", PLACES)
def test_notify_knows_where_a_thread_will_be(place):
    """A new thread that nobody placed has no place yet when "Notify" looks."""
    expected = place in ("inbox", "now")
    rule = parse(f'rule r "R"\n moveThread place={place}') if place != "day" else []
    assert Walk("", yours=rule).mail("", SHOP, "Hello")["notify"] == (expected or place == "day")
    walk = Walk("", yours=[], off=["answers", "back-again"])
    first = walk.mail("", SHOP, "Hello")
    walk.core.you_move(first["thread"], place, "2027-03-20")
    row = walk.mail("", SHOP, "Re", references=[first["message"]])
    assert row["notify"] == (expected or place == "spam")  # nothing joins a thread in spam


def test_notify_still_notifies_when_it_cant_tell():
    walk = Walk("", yours=[], replace=[swap("currentThread", crashes)])
    row = walk.mail("", SHOP, "Hello")
    assert (row["place"], row["notify"]) == ("inbox", True)


def test_a_delayed_archive_works_for_a_thread_that_nobody_placed():
    walk = Walk("", yours=parse('rule l "L"\n moveThreadLater place=archive hours=1'))
    row = walk.mail("", SHOP, "Hello")
    walk.core.hours_pass(1)
    assert (row["place"], walk.core.threads[row["thread"]]["place"]) == ("inbox", "archive")


def test_your_rules_act_on_suspect_mail_when_suspect_mail_is_off():
    """But they still can't join it to anything. Its text goes to plugins and the model."""
    text = """
rule bills "Bills"
  run message
  run bill
  labelThread label=lb_x
  joinThread thread=th_backups"""
    walk = Walk("", yours=parse(text), off=["suspect-mail"])
    row = walk.mail("", POWER, "Your bill", suspect=True)
    assert (row["labels"], row["thread"] == "th_backups") == (["x"], False)
    assert (row["summary"], ("m1", "bill") in walk.core.runs) == ("standard", True)
    walk = Walk("", yours=parse(text))
    walk.mail("", POWER, "Your bill", suspect=True)
    assert ("m1", "bill") not in walk.core.runs
    assert not sent_to_the_model(walk)


def test_a_message_that_no_rule_chose_a_summariser_for_is_none_for_good():
    """Even when a later message in the thread is summarised."""
    text = """
rule sum "Sum"
  run message
  if message.subject is "sum"
  summariseThread summariser=standard"""
    walk = Walk("", yours=parse(text), off=["summarise"])
    walk.mail("", SHOP, "Hello")
    walk.mail("", SHOP, "sum", references=["m1"])
    assert walk.core.messages["m1"]["thread"] == walk.core.messages["m2"]["thread"]
    assert sent_to_the_model(walk) == {"m2"}


@pytest.mark.parametrize("place", ["listen", "desk", "think", "day"])
@pytest.mark.parametrize("to", ["inbox", "now"])
def test_with_answers_off_your_rule_can_bring_a_waiting_thread_back(place, to):
    def after(off, **extra):
        rules = parse(
            f'rule r "R"\n run message\n if message.subject is "Re"\n moveThread place={to}'
        )
        walk = Walk("", yours=rules, off=off)
        first = walk.mail("", SHOP, "Hello")
        walk.core.you_move(first["thread"], place, "2027-03-20")
        row = walk.mail("", SHOP, "Re", references=[first["message"]], **extra)
        return row["place"], row["day"], "R" in row["rules"]

    assert after(["answers"]) == after(["answers"], automatic=True) == (to, None, True)
    # With it on, yours isn't a choice, and "Answers" leaves an out-of-office reply waiting.
    assert after([]) == ("now", None, False)
    assert after([], automatic=True)[0] == place


@pytest.mark.parametrize("place", ["archive", "desk"])
def test_with_answers_off_your_rule_still_cant_hide_a_waiting_thread(place):
    rules = parse(
        f'rule r "R"\n run message\n if message.subject is "Re"\n moveThread place={place}'
    )
    walk = Walk("", yours=rules, off=["answers"])
    first = walk.mail("", SHOP, "Hello")
    walk.core.you_move(first["thread"], "think")
    assert walk.mail("", SHOP, "Re", references=[first["message"]])["place"] == "think"


@pytest.mark.parametrize("off", [[], ["suspect-mail"]])
def test_no_reply_is_joined_to_suspect_mail_by_its_header(off):
    walk = Walk("", yours=[], off=off)
    bad = walk.mail("", SHOP, "Hello", suspect=True)
    walk.core.you_move(bad["thread"], "inbox")
    reply = walk.mail("", SHOP, "Re", references=[bad["message"]])
    assert reply["thread"] != bad["thread"]
    # An answer to what you wrote there finds your message, not the suspect one.
    walk.core.you_write(bad["thread"], "you1")
    answer = walk.mail("", SHOP, "Re", references=[bad["message"], "you1"])
    assert answer["thread"] == bad["thread"]
