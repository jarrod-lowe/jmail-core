"""Where the design broke, or was expected to. Each shows the break, and then the fix."""

import pytest

from rulespike.core import summary_of
from rulespike.notation import parse, show
from rulespike.setup import account, load
from rulespike.walks import CI, COURIER, NAS, POWER, SHOP, SISTER, Walk, crashes, swap

WATCH = "Watch for order"
BILL = "Amount due $120."


NOT_PEOPLE_YOU_KNOW = "  run contacts email=message.from\n  if contacts.count is 0\n"


def yours(old="", new="", guarded=True):
    """Your rules, with some text replaced, or with "Newsletters" not leaving contacts alone."""
    text = show(load("yours"))
    if not guarded:
        assert text.count(NOT_PEOPLE_YOU_KNOW) == 1
        text = text.replace(NOT_PEOPLE_YOU_KNOW, "")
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
    messages = [walk.core.messages[m] for m in thread["messages"]]
    senders = {m["message"]["from"] for m in messages if m["by"] == "them"}
    assert senders == {SHOP, COURIER}
    assert row["place"] == "archive"


def test_an_alert_from_the_same_sender_keeps_the_thread_if_only_a_reply_header_put_it_there():
    walk = Walk("")
    first = walk.mail("", CI, "Build failed on main")
    walk.mail("", CI, "New sign-in to your account", references=[first["message"]])
    row = walk.mail("", CI, "Build passed on main")
    assert (row["thread"], row["todo"], row["place"]) == (first["thread"], [], "now")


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
        walk.write(thread, "note", private=True)
    # From desk, the shop's next email brings it to now, as any answer does.
    assert delivered(walk)["place"] == ("now" if kept_by == "a move" else "inbox")


def test_a_next_step_of_another_rule_keeps_the_thread():
    walk = Walk("", yours=yours("  finishMessages rule=order-placed\n"))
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
  run message message=trigger.message
  if message.subject is "old news"
  moveThread place=archive

rule keep "Keep together"
  run message message=trigger.message
  if message.domain is "nas.example"
  joinThread thread=th_backups"""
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
    assert a_bill_when_the_plugin_has_crashed(yours(guarded=False)) == "archive"
    assert a_bill_when_the_plugin_has_crashed(yours()) == "inbox"
    # Even when the address book is what failed.
    assert a_bill_when_the_plugin_has_crashed(yours(), swap("contacts", crashes)) == "inbox"


def test_the_other_way_is_a_rule_above_that_only_stops():
    """This works too, and guards every rule below it."""
    text = """
rule known-senders "Known senders"
  run message message=trigger.message
  run contacts email=message.from
  if contacts.count isNot 0
  stop
"""
    rules = yours(guarded=False)
    rules = [*rules[:-1], *parse(text), rules[-1]]
    assert a_bill_when_the_plugin_has_crashed(rules) == "inbox"
    assert a_bill_when_the_plugin_has_crashed(rules, swap("contacts", crashes)) == "inbox"


@pytest.mark.parametrize(
    ("sender", "verified", "contacts_work", "place"),
    [
        ("news@garden.example", True, True, "archive"),
        ("news@garden.example", False, True, "inbox"),  # nobody knows who it is really from
        (SHOP, True, True, "inbox"),
        (SHOP, False, True, "inbox"),
        (SHOP, True, False, "inbox"),
        ("news@garden.example", True, False, "inbox"),
    ],
)
def test_what_newsletters_archives(sender, verified, contacts_work, place):
    broken = [] if contacts_work else [swap("contacts", crashes)]
    row = Walk("", replace=broken).mail("", sender, "Spring", list="a-list", verified=verified)
    assert row["place"] == place


# --- "except…" ---


@pytest.mark.parametrize(
    "exception", ["contacts.labels containsNot lb_family", 'contacts.id containsNot "sister"']
)
def test_an_exception_still_protects_when_the_module_has_failed(exception):
    """`isNot` and `missing` would hold, and so archive your family's mail."""
    text = f"""
rule tidy "Tidy"
  run message message=trigger.message
  run contacts email=message.from
  if {exception}
  moveThread place=archive"""
    walk = Walk("", yours=parse(text))
    assert walk.mail("", SHOP, "Hello")["place"] == "archive"
    assert walk.mail("", SISTER, "Hello")["place"] == "inbox"
    failed = Walk("", yours=parse(text), replace=[swap("contacts", crashes)])
    assert failed.mail("", SISTER, "Hello")["place"] == "inbox"
    # Nor does it do anything to an email that only claims to be from your sister.
    assert walk.mail("", SISTER, "Hello", verified=False)["place"] == "inbox"


def test_the_wrong_order_hides_a_confirmation():
    rules = yours(guarded=False)
    walk = Walk("", yours=[rules[-1], *rules[:-1]])
    assert walk.mail("", SHOP, "Order 1001", "Thank you.", list="shop")["place"] == "archive"
    # A wide rule that leaves people you know alone is safe anywhere.
    rules = yours()
    walk = Walk("", yours=[rules[-1], *rules[:-1]])
    assert walk.mail("", SHOP, "Order 1001", "Thank you.", list="shop")["place"] == "inbox"


# --- 3. A bad date ---


def test_a_bad_date_must_not_end_the_rule():
    """Under the older design a `run` that gave nothing ended the rule, as this `if` does."""
    new = """
rule bill "Bill"
  run bill message=trigger.message
  run dates as pay today=trigger.today from=bill.due daysBefore=3 within=60
  moveThread place=day date=pay.day
  addMessage type=next-step text="Pay it"
"""
    old = new.replace("  moveThread", "  if pay.day exists\n  moveThread")
    for text, todo in ((old, []), (new, ["Pay it"])):
        row = Walk("", yours=parse(text)).mail("", POWER, "Your bill", f"{BILL} Due 2099-01-01.")
        assert (row["place"], row["todo"]) == ("inbox", todo)


# --- found on the way ---


def test_isnot_also_holds_when_the_module_failed():
    """So the power bill sketch's `isNot 0` would trust a stranger. `atLeast 1` doesn't."""

    def stranger(rules):
        walk = Walk("", yours=rules, replace=[swap("contacts", crashes)])
        return walk.mail("", "new@stranger.example", "Your bill", BILL)["todo"]

    def bills(check):
        """Without its exception for family and shops, which doesn't hold then either."""
        rules = yours("  if contacts.labels containsNot lb_family, lb_orders\n")
        return parse(show(rules).replace("contacts.count atLeast 1", check))

    assert stranger(bills("contacts.count atLeast 1")) == []
    assert stranger(bills("contacts.count isNot 0")) != []


def test_a_step_for_every_order_email_would_come_back_after_delivery():
    """Why "Order placed" is a rule of its own."""
    every = yours('  if order.status is "placed"\n')
    for rules, left in ((yours(), []), (every, ["Watch for order"])):
        walk = Walk("", yours=rules)
        walk.mail("", SHOP, "Order 1001", "Thank you.")
        delivered(walk)
        assert walk.mail("", SHOP, "Order 1001: how did we do?")["todo"] == left


def test_two_parcels_delivered_at_the_same_moment():
    """Each is prepared knowing of one delivery. The second to commit finds the other's tag."""
    walk = Walk("")
    walk.mail("", SHOP, "Order 1001", "Thank you.")
    for parcel in ("TRK-A1", "TRK-A2"):
        walk.mail("", SHOP, "Order 1001 is on its way", parcel)
    drafts = [
        walk.draft(COURIER, f"TRK-A{n}", "It has been delivered.", id=f"d{n}") for n in (1, 2)
    ]
    first, second = (walk.commit("", draft) for draft in drafts)
    assert (first["place"], first["todo"]) == ("inbox", [WATCH])
    assert (second["place"], second["todo"], second["reruns"]) == ("archive", [], 1)


def test_a_second_parcel_heard_of_too_late_brings_the_thread_back():
    walk = Walk("")
    walk.mail("", SHOP, "Order 1001", "Thank you.")
    assert delivered(walk)["place"] == "archive"
    late = walk.mail("", SHOP, "Order 1001 is on its way", "TRK-A2")
    assert (late["place"], late["todo"]) == ("inbox", [])  # shown, with no next step
    assert walk.mail("", COURIER, "TRK-A2", "It has been delivered.")["place"] == "archive"


def test_not_solved_a_delivery_before_the_shop_mentions_the_parcel():
    """The delivery is remembered on a thread of its own, so the order never hears of it."""
    walk = Walk("")
    order = walk.mail("", SHOP, "Order 1001", "Thank you.")
    early = walk.mail("", COURIER, "TRK-A1", "It has been delivered.")
    assert (early["thread"] != order["thread"], early["place"]) == (True, "archive")
    row = walk.mail("", SHOP, "Order 1001 is on its way", "TRK-A1")
    assert (row["thread"], row["place"], row["todo"]) == (order["thread"], "inbox", [WATCH])


def test_a_shop_that_says_delivered_with_no_tracking_number_means_all_of_it():
    walk = Walk("")
    walk.mail("", SHOP, "Order 1001", "Thank you.")
    walk.mail("", SHOP, "Order 1001 is on its way", "TRK-A1")
    assert walk.mail("", SHOP, "Order 1001", "It has been delivered.")["place"] == "archive"


PRIVATE = """
rule private "Private"
  run bill message=trigger.message
  if bill.isBill is true
  summariseThread summariser=none
"""


def test_the_word_none_as_your_own_text_is_only_text():
    """Only the real `none` keeps the text back. This is the same whether `bill` ran or not."""
    rules = parse(PRIVATE.replace("summariser=none", 'summariser=text text="none"'))
    ran = Walk("", yours=rules)
    ran.mail("", POWER, "Your bill", BILL)
    assert ran.core.messages["m1"]["summary"] == {"summariser": "text", "text": "none"}
    crashed = Walk("", yours=rules, replace=[swap("bill", crashes)])
    crashed.mail("", POWER, "Your bill", BILL)
    assert crashed.core.messages["m1"]["summary"] == {"summariser": "standard"}


def test_one_reader_says_what_a_summary_step_means():
    """Saving, carrying out and the check on failed modules all use it."""
    assert summary_of({"summariser": {"id": "none"}}) == {"summariser": "none"}
    own = {"summariser": {"id": "text"}, "text": "none"}
    assert summary_of(own) == {"summariser": "text", "text": "none"}
    for bad in ({}, {"text": "x"}, {"summariser": "none"}, {"summariser": {"id": "text"}}):
        assert summary_of(bad) is None


def test_text_stays_private_even_if_a_later_rule_gives_text_of_your_own():
    """Your own text would leave the message open to a later AI summary of the thread."""
    later = """
rule later "Later"
  run message message=trigger.message
  if message.type is email
  summariseThread summariser=text text="A bill"
"""
    rules = parse(PRIVATE + later)
    walk = Walk("", yours=rules, replace=[swap("bill", crashes)])
    assert walk.mail("", POWER, "Your bill", BILL)["summary"] == "none"
    walk = Walk("", yours=rules)
    walk.mail("", POWER, "Hello")
    assert walk.core.messages["m1"]["summary"] == {"summariser": "text", "text": "A bill"}


def test_text_stays_private_when_the_module_that_would_say_so_has_failed():
    walk = Walk("", yours=parse(PRIVATE), replace=[swap("bill", crashes)])
    assert walk.mail("", POWER, "Your bill", BILL)["summary"] == "none"
    walk = Walk("", yours=parse(PRIVATE))
    assert walk.mail("", POWER, "Your bill", BILL)["summary"] == "none"
    assert walk.mail("", POWER, "Hello")["summary"] == "standard"


def test_a_rule_can_ask_for_a_new_thread_even_for_a_reply():
    walk = Walk("", yours=[])
    first = walk.mail("", POWER, "Hello")
    core = walk.core
    core.rules = account(
        parse(
            f"""
rule apart "Apart"
  run message message=trigger.message
  if message.from is "{POWER}"
  joinThread thread=new
"""
        )
    )
    walk.mail("", POWER, "Re: Hello", references=[first["message"]])
    threads = {m["thread"] for m in core.messages.values()}
    assert len(threads) == 2
    assert all(m["thread"] in core.threads for m in core.messages.values())


def test_a_module_that_failed_isnt_tried_again_for_that_message():
    """Not even when an answer it was given has changed: it may be a paid call."""

    def fails_late(args, answers):
        if not answers:
            return {"questions": [{"find": "thread", "by": "order.number", "is": "1"}]}
        raise RuntimeError("broken")

    walk = Walk("", yours=parse(ORDER_ONLY), replace=[swap("order", fails_late)])
    draft = walk.draft(SHOP, "Order 1")
    thread = walk.core.new_thread("inbox")
    walk.core.tag(("order.number", "1"), thread, may_move=True)
    plan = walk.commit("", draft)
    assert plan["reruns"] == 1
    assert [name for _, name in walk.core.runs].count("order") == 1
    assert plan["thread"] != thread


ORDER_ONLY = """
rule order "Order"
  run message message=trigger.message
  if message.from is "%s"
  run order message=trigger.message issuer="ct_shop"
  joinThread thread=order.thread
""".replace("%s", SHOP)


@pytest.mark.parametrize(("delay_to", "after"), [("archive", "archive"), ("trash", "now")])
def test_a_delay_that_archives_a_thread_is_the_end_of_what_kept_it(delay_to, after):
    """As when you archive it, or a rule does. A thread in trash isn't finished with that way."""
    text = f"""
rule later "Later"
  run message message=trigger.message
  if message.subject is "code"
  moveThreadLater place={delay_to} hours=1

rule again "Again"
  run message message=trigger.message
  if message.subject is "again"
  joinThread thread=th_2
  moveThread place=now

rule clear "Clear"
  run message message=trigger.message
  if message.subject is "clear"
  joinThread thread=th_2
  moveThread place=archive wholeThread=true
"""
    walk = Walk("", yours=parse(text))
    assert walk.mail("", SHOP, "code")["thread"] == "th_2"  # no rule of yours put it there
    walk.core.hours_pass(1)
    assert walk.core.threads["th_2"]["place"] == delay_to
    assert walk.mail("", SHOP, "again")["place"] == "now"
    assert walk.mail("", SHOP, "clear")["place"] == after
