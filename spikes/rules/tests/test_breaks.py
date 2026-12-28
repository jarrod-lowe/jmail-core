"""Where the design broke, or was expected to. Each shows the break, and then the fix."""

import pytest

from rulespike.notation import parse, show
from rulespike.setup import load
from rulespike.walks import CI, COURIER, NAS, POWER, SHOP, Walk, crashes, swap

BILL = "Amount due $120."


def yours(old="", new="", without=()):
    """Your rules, with some text replaced or some rules taken out."""
    text = show([r for r in load("yours") if r["id"] not in without])
    assert old in text
    return parse(text.replace(old, new, 1))


def delivered(walk, **extra):
    walk.mail("", SHOP, "Order 1001 is on its way", "TRK-A1")
    return walk.mail("", COURIER, "TRK-A1", "It has been delivered.", **extra)


# --- 1. Archiving a whole thread ---


def test_mail_from_two_senders_can_be_archived_and_the_old_check_said_no():
    walk = Walk("")
    walk.mail("", SHOP, "Order 1001", "Thank you.")
    row = delivered(walk)
    thread = walk.core.threads[row["thread"]]
    senders = {walk.core.messages[m]["message"]["from"] for m in thread["messages"]}
    assert senders == {SHOP, COURIER}
    assert row["place"] == "archive"


def test_an_alert_from_the_same_sender_keeps_the_thread_if_only_a_reply_header_put_it_there():
    walk = Walk("")
    first = walk.mail("", CI, "Build failed on main")
    walk.mail("", CI, "New sign-in to your account", references=[first["message"]])
    row = walk.mail("", CI, "Build passed on main")
    assert (row["thread"], row["steps"], row["place"]) == (first["thread"], [], "now")


def test_still_a_danger_an_alert_that_your_rule_joined_is_archived_with_the_rest():
    walk = Walk("")
    walk.mail("", SHOP, "Order 1001", "Thank you.")
    alert = walk.mail("", SHOP, "Was this you? Order 1001", "A new card was used.")
    assert delivered(walk)["place"] == "archive"
    assert not walk.core.messages[alert["message"]]["read"]


@pytest.mark.parametrize("kept_by", ["a move", "a note"])
def test_what_you_did_by_hand_keeps_the_thread(kept_by):
    walk = Walk("")
    thread = walk.mail("", SHOP, "Order 1001", "Thank you.")["thread"]
    if kept_by == "a move":
        walk.core.you_move(thread, "desk")
    else:
        walk.core.you_write(thread, "note")
    # From desk, the shop's next email brings it to now, as any answer does.
    assert delivered(walk)["place"] == ("now" if kept_by == "a move" else "inbox")


def test_a_next_step_of_another_rule_keeps_the_thread():
    walk = Walk("", yours=yours("  finish rule:order-placed\n"))
    walk.mail("", SHOP, "Order 1001", "Thank you.")
    assert delivered(walk)["place"] == "inbox"


def test_archiving_by_hand_once_doesnt_stop_the_rule_for_ever():
    """A thread for backups lives for years. What was done before it was last archived is over."""
    walk = Walk("")
    walk.mail("", NAS, "Backup failed")
    walk.core.you_move("th_backups", "now")
    assert walk.mail("", NAS, "Backup succeeded")["place"] == "now"
    walk.core.you_move("th_backups", "archive")
    walk.mail("", NAS, "Backup failed")
    assert walk.mail("", NAS, "Backup succeeded")["place"] == "archive"


def test_nor_does_mail_that_a_rule_archived_long_ago():
    text = """
rule file "File"
  run message
  if message.subject is "old news"
  moveTo place:archive

rule keep "Keep together"
  run message
  if message.domain is "nas.example"
  joinThread thread:th_backups"""
    walk = Walk("", yours=[*parse(text), *load("yours")])
    first = walk.mail("", NAS, "Backup failed")
    walk.core.you_move("th_backups", "archive")
    # A reply header put this one there, not a rule of yours, and then it was archived.
    reply = {"references": [first["message"]]}
    assert walk.mail("", SHOP, "old news", **reply)["thread"] == "th_backups"
    walk.mail("", NAS, "Backup failed")
    assert walk.mail("", NAS, "Backup succeeded")["place"] == "archive"


# --- 2. A rule that ends before its `stop` ---


def a_bill_when_the_plugin_has_crashed(rules, *more):
    walk = Walk("", yours=rules, replace=[swap("bill", crashes), *more])
    return walk.mail("", POWER, "Your bill", BILL, list="power")["place"]


def test_a_rule_that_ends_early_lets_a_wide_one_below_hide_the_mail():
    assert a_bill_when_the_plugin_has_crashed(yours(without=["known-senders"])) == "archive"
    assert a_bill_when_the_plugin_has_crashed(yours()) == "inbox"
    # Even when the address book is what failed.
    assert a_bill_when_the_plugin_has_crashed(yours(), swap("contacts", crashes)) == "inbox"


def test_the_other_way_is_a_check_in_each_wide_rule():
    """This works too, but every wide rule would need it."""
    check = "  run contacts email=message.from\n  if contacts.count is 0\n"
    rules = yours("  if email.list exists\n", check + "  if email.list exists\n", ["known-senders"])
    assert a_bill_when_the_plugin_has_crashed(rules) == "inbox"


def test_the_wrong_order_hides_a_confirmation():
    rules = load("yours")
    walk = Walk("", yours=[rules[-1], *rules[:-1]])
    assert walk.mail("", SHOP, "Order 1001", "Thank you.", list="shop")["place"] == "archive"


# --- 3. A bad date ---


def test_a_bad_date_must_not_end_the_rule():
    """Under the older design a `run` that gave nothing ended the rule, as this `if` does."""
    text = f"{BILL} Due 2099-01-01."
    rules = yours(
        "  moveTo place:day", "  if pay.day exists\n  moveTo place:day", ["known-senders"]
    )
    old = Walk("", yours=rules).mail("", POWER, "Your bill", text, list="power")
    new = Walk("", yours=yours(without=["known-senders"]))
    assert old["place"] == "archive"
    assert new.mail("", POWER, "Your bill", text, list="power")["place"] == "inbox"


# --- found on the way ---


def test_isnot_also_holds_when_the_module_failed():
    """So the power bill sketch's `isNot 0` would trust a stranger. `atLeast 1` doesn't."""

    def stranger(rules):
        walk = Walk("", yours=rules, replace=[swap("contacts", crashes)])
        return walk.mail("", "new@stranger.example", "Your bill", BILL)["steps"]

    assert stranger(yours()) == []
    assert stranger(yours("contacts.count atLeast 1", "contacts.count isNot 0")) != []


def test_a_step_for_every_order_email_would_come_back_after_delivery():
    """Why "Order placed" is a rule of its own."""
    every = yours('  if order.status is "placed"\n')
    for rules, left in ((yours(), []), (every, ["Watch for order"])):
        walk = Walk("", yours=rules)
        walk.mail("", SHOP, "Order 1001", "Thank you.")
        delivered(walk)
        assert walk.mail("", SHOP, "Order 1001: how did we do?")["steps"] == left


PRIVATE = """
rule private "Private"
  run bill
  if bill.isBill is true
  summary "none"
"""


def test_text_stays_private_when_the_module_that_would_say_so_has_failed():
    walk = Walk("", yours=parse(PRIVATE), replace=[swap("bill", crashes)])
    assert walk.mail("", POWER, "Your bill", BILL)["summary"] == "none"
    walk = Walk("", yours=parse(PRIVATE))
    assert walk.mail("", POWER, "Your bill", BILL)["summary"] == "none"
    assert walk.mail("", POWER, "Hello")["summary"] == "ai"
