"""Where the design broke, or was expected to. Each shows the break, and then the fix."""

import pytest

from rulespike.build import (
    READ,
    STOP,
    changed,
    do,
    pick,
    put_off,
    ref,
    rule,
    run,
    when,
    without,
)
from rulespike.core import summary_of
from rulespike.setup import account, load
from rulespike.walks import CI, COURIER, POWER, SHOP, SISTER, Walk, crashes, swap

WATCH = "Watch for order"
BILL = "Amount due $120."


NOT_PEOPLE_YOU_KNOW = [run("contacts", email=ref("message.from")), when("contacts.count", "is", 0)]


FINISH = do("finishMessages", thread=ref("joinThread.thread"), rule=pick("order-placed"))


def yours(*dropped, guarded=True):
    """Your rules, with some steps left out, or with "Newsletters" not leaving contacts alone."""
    rules = load("yours")
    if not guarded:
        rules[-1] = without(rules[-1:], *NOT_PEOPLE_YOU_KNOW)[0]
    assert all(any(step in rule["steps"] for rule in rules) for step in dropped)
    return without(rules, *dropped)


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


def test_a_danger_an_alert_that_a_reply_header_put_there_is_archived_with_the_rest():
    walk = Walk("")
    first = walk.mail("", CI, "Build failed on main")
    walk.mail("", CI, "New sign-in to your account", references=[first["message"]])
    row = walk.mail("", CI, "Build passed on main")
    assert (row["thread"], row["todo"], row["place"]) == (first["thread"], [], "archive")


def test_still_a_danger_an_alert_that_your_rule_joined_is_archived_with_the_rest():
    walk = Walk("")
    walk.mail("", SHOP, "Order 1001", "Thank you.")
    alert = walk.mail("", SHOP, "Was this you? Order 1001", "A new card was used.")
    assert delivered(walk)["place"] == "archive"
    assert not walk.core.messages[alert["message"]]["read"]


def test_a_next_step_of_another_rule_keeps_the_thread():
    walk = Walk("", yours=yours(FINISH))
    walk.mail("", SHOP, "Order 1001", "Thank you.")
    assert delivered(walk)["place"] == "inbox"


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
    text = [
        rule(
            "known-senders",
            READ,
            run("contacts", email=ref("message.from")),
            when("contacts.count", "isNot", 0),
            STOP,
            name="Known senders",
        )
    ]
    rules = yours(guarded=False)
    rules = [*rules[:-1], *text, rules[-1]]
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
    "exception",
    [
        when("contacts.labels", "containsNot", pick("lb_family")),
        when("contacts.id", "containsNot", "sister"),
    ],
)
def test_an_exception_still_protects_when_the_module_has_failed(exception):
    """`isNot` and `missing` would hold, and so archive your family's mail."""
    text = [
        rule(
            "tidy",
            READ,
            run("contacts", email=ref("message.from")),
            exception,
            do("moveThread", place=pick("archive")),
        )
    ]
    walk = Walk("", yours=text)
    assert walk.mail("", SHOP, "Hello")["place"] == "archive"
    assert walk.mail("", SISTER, "Hello")["place"] == "inbox"
    failed = Walk("", yours=text, replace=[swap("contacts", crashes)])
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
    """Under the older design a `run` that gave nothing ended the rule. Now an `if` does, and is
    needed above the move, or it would be in `day` with no timer. So what is to be done whatever the
    date goes above the `if`."""
    new = [
        rule(
            "bill",
            run("bill", message=ref("trigger.message")),
            run(
                "dates",
                "pay",
                now=ref("trigger.now"),
                from_=ref("bill.due"),
                daysBefore=3,
                within=60,
            ),
            do("addMessage", type=pick("next-step"), text="Pay it"),
            when("pay.day", "exists"),
            *put_off(ref("pay.day")),
        )
    ]
    *above, add, exists, move, timer = new[0]["steps"]
    old = [rule("bill", *above, exists, add, move, timer)]
    for text, todo in ((old, []), (new, ["Pay it"])):
        row = Walk("", yours=text).mail("", POWER, "Your bill", f"{BILL} Due 2099-01-01.")
        assert (row["place"], row["todo"]) == ("inbox", todo)


# --- found on the way ---


def test_isnot_also_holds_when_the_module_failed():
    """So the power bill sketch's `isNot 0` would trust a stranger. `atLeast 1` doesn't."""

    def stranger(rules):
        walk = Walk("", yours=rules, replace=[swap("contacts", crashes)])
        return walk.mail("", "new@stranger.example", "Your bill", BILL)["todo"]

    def bills(check):
        """Without its exception for family and shops, which doesn't hold then either."""
        rules = yours(when("contacts.labels", "containsNot", pick("lb_family"), pick("lb_orders")))
        return changed(rules, when("contacts.count", "atLeast", 1), check)

    assert stranger(bills(when("contacts.count", "atLeast", 1))) == []
    assert stranger(bills(when("contacts.count", "isNot", 0))) != []


def test_a_step_for_every_order_email_would_come_back_after_delivery():
    """Why "Order placed" is a rule of its own."""
    every = yours(when("order.status", "is", "placed"))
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


PRIVATE = [
    rule(
        "private",
        run("bill", message=ref("trigger.message")),
        when("bill.isBill", "is", True),
        do("summariseThread", summariser=pick("none")),
    )
]


def test_the_word_none_as_your_own_text_is_only_text():
    """Only the real `none` keeps the text back. This is the same whether `bill` ran or not."""
    rules = [
        rule(
            "private",
            *PRIVATE[0]["steps"][:-1],
            do("summariseThread", summariser=pick("text"), text="none"),
        )
    ]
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
    later = [
        rule(
            "later",
            READ,
            when("message.type", "is", pick("email")),
            do("summariseThread", summariser=pick("text"), text="A bill"),
        )
    ]
    rules = PRIVATE + later
    walk = Walk("", yours=rules, replace=[swap("bill", crashes)])
    assert walk.mail("", POWER, "Your bill", BILL)["summary"] == "none"
    walk = Walk("", yours=rules)
    walk.mail("", POWER, "Hello")
    assert walk.core.messages["m1"]["summary"] == {"summariser": "text", "text": "A bill"}


def test_text_stays_private_when_the_module_that_would_say_so_has_failed():
    walk = Walk("", yours=PRIVATE, replace=[swap("bill", crashes)])
    assert walk.mail("", POWER, "Your bill", BILL)["summary"] == "none"
    walk = Walk("", yours=PRIVATE)
    assert walk.mail("", POWER, "Your bill", BILL)["summary"] == "none"
    assert walk.mail("", POWER, "Hello")["summary"] == "standard"


def test_a_rule_can_ask_for_a_new_thread_even_for_a_reply():
    walk = Walk("", yours=[])
    first = walk.mail("", POWER, "Hello")
    core = walk.core
    core.rules = account(
        [
            rule(
                "apart",
                READ,
                when("message.from", "is", POWER),
                do("joinThread", thread=pick("new")),
            )
        ]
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

    walk = Walk("", yours=ORDER_ONLY, replace=[swap("order", fails_late)])
    draft = walk.draft(SHOP, "Order 1")
    thread = walk.core.new_thread("inbox")
    walk.core.tag(("order.number", "1"), thread, may_move=True)
    plan = walk.commit("", draft)
    assert plan["reruns"] == 1
    assert [name for _, name in walk.core.runs].count("order") == 1
    assert plan["thread"] != thread


ORDER_ONLY = [
    rule(
        "order",
        READ,
        when("message.from", "is", SHOP),
        run("order", message=ref("trigger.message"), issuer="ct_shop"),
        do("joinThread", thread=ref("order.thread")),
    )
]
