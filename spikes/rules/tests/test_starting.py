"""The rules that an account starts with. They are rules like any other, so what core makes sure of
mustn't depend on any of them, or on where they are in the list."""

from itertools import chain, combinations
from random import Random

import pytest
from test_core import busy_week, check

from rulespike.build import READ, STOP, do, later, pick, ref, rule, run, when
from rulespike.core import PLACES, STANDARD
from rulespike.setup import CONTACTS, RULES, account, load
from rulespike.types import ARRIVES
from rulespike.walks import COURIER, NAS, POWER, SHOP, SISTER, WINNER, Walk, crashes, put, swap

STARTING = [rule["id"] for rule in load("starting") if rule["when"] == ARRIVES]
EVERY_CHOICE = list(chain(*(combinations(STARTING, n) for n in range(len(STARTING) + 1))))
CLINIC = "desk@clinic.example"
STRANGER = "new@stranger.example"


def sent_to_the_model(walk):
    return {
        m
        for m, kept in walk.core.messages.items()
        if kept["by"] == "them" and kept["summary"] == STANDARD
    }


def suspect(walk, *mail, **extra):
    row = walk.mail("", *mail, suspect=True, **extra)
    thread = walk.core.threads[row["thread"]]
    assert (thread["messages"][0], thread["tags"]) == (row["message"], set())
    assert all(m == row["message"] or m[0] == row["message"] for m in thread["messages"])
    reply = walk.mail("", STRANGER, "Re", references=[row["message"]])
    assert reply["thread"] != row["thread"]


def test_core_names_none_of_the_rules():
    """So it can't tell one that you started with from one you made."""
    assert len(STARTING) == 9 and len(EVERY_CHOICE) == 512
    for path in ("core.py", "handler.py", "check.py"):
        code = (RULES.parent / "rulespike" / path).read_text()
        # "notify" is also a verb.
        assert not [name for name in STARTING if f'"{name}"' in code and name != "notify"]


def test_a_deleted_rule_is_the_same_as_one_that_is_off():
    mail = [(SHOP, "Hello"), (STRANGER, "Re", WINNER), (SHOP, "Order 1001")]
    for name in STARTING:
        off, gone = Walk("", off=[name]), Walk("")
        gone.core.rules = [rule for rule in account() if rule["id"] != name]
        for walk in (off, gone):
            for number, one in enumerate(mail):
                walk.mail("", *one, references=["m1"] * bool(number))
        assert off.rows == gone.rows


@pytest.mark.parametrize("off", EVERY_CHOICE, ids=lambda off: "+".join(off) or "none")
def test_what_core_makes_sure_of_holds_whichever_are_off(off):
    walk = Walk("", off=off)
    core = walk.core
    order = walk.mail("", SHOP, "Order 1001", "Thank you.")
    walk.write(order["thread"], "you1")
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
    assert walk.core.log == []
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
    assert walk.core.log == []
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
            ("inbox", True, "none", False),  # it is in no thread when "Summarise" looks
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
            ("inbox", False, "standard", True),  # "Not left in Trash", which "Notify" is above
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
        walk.write(first["thread"], "you1")
        answer = walk.mail("", SHOP, "Order 1001", "Thank you.", references=["you1"])
        return answer["thread"] == first["thread"]

    assert together([])
    assert not together(["replies-to-you"])


@pytest.mark.parametrize("place", PLACES)
def test_notify_knows_where_a_thread_will_be(place):
    """A new thread that nobody placed has no place yet when "Notify" looks."""
    expected = place in ("inbox", "now")
    rules = [rule("r", do("moveThread", place=pick(place)))] if place != "day" else []
    assert Walk("", yours=rules).mail("", SHOP, "Hello")["notify"] == (expected or place == "day")
    walk = Walk("", yours=[], off=["answers", "back-again"])
    first = walk.mail("", SHOP, "Hello")
    put(walk.core, first["thread"], place)
    row = walk.mail("", SHOP, "Re", references=[first["message"]])
    assert row["notify"] == (expected or place == "spam")  # nothing joins a thread in spam


def test_notify_still_notifies_when_it_cant_tell():
    walk = Walk("", yours=[], replace=[swap("thread", crashes)])
    row = walk.mail("", SHOP, "Hello")
    assert (row["place"], row["notify"]) == ("inbox", True)


def test_a_delayed_archive_works_for_a_thread_that_nobody_placed():
    walk = Walk("", yours=[rule("l", *later("archive", 1))])
    row = walk.mail("", SHOP, "Hello")
    walk.core.hours_pass(1)
    assert (row["place"], walk.core.threads[row["thread"]]["place"]) == ("inbox", "archive")


def test_your_rules_act_on_suspect_mail_when_suspect_mail_is_off():
    """But they still can't join it to anything. Its text goes to plugins and the model."""
    text = [
        rule(
            "bills",
            READ,
            run("bill", message=ref("trigger.message")),
            do("joinThread", thread=pick("th_backups")),
        ),
        rule("label", do("labelThread", label=pick("lb_x"))),
    ]
    walk = Walk("", yours=text, off=["suspect-mail"])
    row = walk.mail("", POWER, "Your bill", suspect=True)
    assert (row["labels"], row["thread"] == "th_backups") == (["x"], False)
    assert (row["summary"], ("m1", "bill") in walk.core.runs) == ("standard", True)
    walk = Walk("", yours=text)
    walk.mail("", POWER, "Your bill", suspect=True)
    assert ("m1", "bill") not in walk.core.runs
    assert not sent_to_the_model(walk)


def test_a_message_that_no_rule_chose_a_summariser_for_is_none_for_good():
    """Even when a later message in the thread is summarised."""
    text = [
        rule(
            "sum",
            READ,
            when("message.subject", "is", "sum"),
            do("summariseThread", summariser=pick("standard")),
        )
    ]
    walk = Walk("", yours=text, off=["summarise"])
    walk.mail("", SHOP, "Hello")
    walk.mail("", SHOP, "sum", references=["m1"])
    assert walk.core.messages["m1"]["thread"] == walk.core.messages["m2"]["thread"]
    assert sent_to_the_model(walk) == {"m2"}


@pytest.mark.parametrize("place", ["listen", "desk", "think", "day"])
@pytest.mark.parametrize("to", ["inbox", "now"])
def test_any_rule_can_bring_a_waiting_thread_back(place, to):
    def after(off, **extra):
        rules = [
            rule("r", READ, when("message.subject", "is", "Re"), do("moveThread", place=pick(to)))
        ]
        walk = Walk("", yours=rules, off=off)
        first = walk.mail("", SHOP, "Hello")
        put(walk.core, first["thread"], place)
        row = walk.mail("", SHOP, "Re", references=[first["message"]], **extra)
        return row["place"], row["day"], "R" in row["rules"]

    # It is above "Answers", so it wins, for an out-of-office reply too.
    for off in ([], ["answers"]):
        assert after(off) == after(off, automatic=True) == (to, None, True)


def test_a_rule_can_hide_a_waiting_thread_unless_it_looks_first():
    waits = when("thread.place", "isNot", pick("think"))
    for look, after in (([], "archive"), ([waits], "think")):
        rules = [
            rule(
                "r",
                run("findThread", message=ref("trigger.message")),
                run("thread", thread=ref("findThread.thread")),
                *look,
                do("moveThread", place=pick("archive")),
            )
        ]
        walk = Walk("", yours=rules, off=["answers"])
        first = walk.mail("", SHOP, "Hello")
        walk.core.you_move(first["thread"], "think")
        assert walk.mail("", SHOP, "Re", references=[first["message"]])["place"] == after


@pytest.mark.parametrize("off", [[], ["suspect-mail"]])
def test_no_reply_is_joined_to_suspect_mail_by_its_header(off):
    walk = Walk("", yours=[], off=off)
    bad = walk.mail("", SHOP, "Hello", suspect=True)
    walk.core.you_move(bad["thread"], "inbox")
    reply = walk.mail("", SHOP, "Re", references=[bad["message"]])
    assert reply["thread"] != bad["thread"]
    # An answer to what you wrote there finds your message, not the suspect one.
    walk.write(bad["thread"], "you1")
    answer = walk.mail("", SHOP, "Re", references=[bad["message"], "you1"])
    assert answer["thread"] == bad["thread"]


# --- blocking, which is only a label and a rule ---

PEST = "pest@pest.example"


def blocked(who, *mail, labels=("lb_blocked", "lb_family"), off=(), **extra):
    contact = {"id": "ct_pest", "addresses": [who], "labels": list(labels)}
    walk = Walk("", contacts=[*CONTACTS, contact], off=off)
    row = walk.mail("", *mail, **extra)
    return row["place"], row["notify"], row["summary"]


@pytest.mark.parametrize("verified", [True, False])
@pytest.mark.parametrize("who", [PEST, "@pest.example"])
def test_mail_from_somebody_blocked_goes_to_spam(who, verified):
    """ "Spam check" doesn't look at people in your contacts, and "Family" trusts this one."""
    spam = ("spam", False, "none")
    assert blocked(who, PEST, "Hello", verified=verified) == spam
    trusted = blocked(who, PEST, "Hello", verified=verified, labels=["lb_family"])
    assert trusted == ("now" if verified else "inbox", True, "standard")


def test_blocking_one_person_blocks_nobody_else():
    seen = ("inbox", True, "standard")
    assert blocked(PEST, "other@pest.example", "Hello") == seen
    assert blocked(PEST, SISTER, "Hello", verified=False) == seen  # forged, and not blocked
    # The most exact contact counts, so you can block a domain except for somebody you know.
    assert blocked("@family.example", SISTER, "Hello")[0] == "now"


@pytest.mark.parametrize("gone", [True, False])
def test_with_the_rule_gone_the_label_does_nothing(gone):
    contact = {"id": "ct_pest", "addresses": [PEST], "labels": ["lb_blocked"]}
    walk = Walk("", contacts=[contact], off=["blocked-senders"])
    if gone:
        walk.core.rules = [r for r in walk.core.rules if r["id"] != "blocked-senders"]
    row = walk.mail("", PEST, "Hello")
    assert (row["place"], row["notify"]) == ("inbox", True)


def test_somebody_blocked_cant_answer_into_a_conversation():
    contact = {"id": "ct_pest", "addresses": [PEST], "labels": ["lb_blocked"]}
    walk = Walk("", contacts=[contact])
    first = walk.mail("", SHOP, "Hello")
    walk.write(first["thread"], "you1")
    row = walk.mail("", PEST, "Re", references=["you1"])
    assert (row["thread"] != first["thread"], row["place"]) == (True, "spam")


# --- what a careless user can do, now that every rule is theirs ---


def moved(rule_id, above):
    """The list, with one rule moved to just above another."""
    rules = account()
    (rule,) = [r for r in rules if r["id"] == rule_id]
    rules.remove(rule)
    rules.insert([r["id"] for r in rules].index(above), rule)
    walk = Walk("")
    walk.core.rules = rules
    return walk


def with_rule(text, above):
    walk = Walk("")
    at = [r["id"] for r in walk.core.rules].index(above)
    walk.core.rules[at:at] = text
    return walk


def test_join_above_spam_check_takes_a_real_thread_to_spam():
    walk = moved("join", "spam-check")
    first = walk.mail("", SHOP, "Hello")
    row = walk.mail("", STRANGER, "Re", WINNER, references=["m1"])
    assert (row["thread"], row["place"]) == (first["thread"], "spam")


def test_join_above_your_rules_keeps_an_order_in_pieces():
    walk = moved("join", "backup-failed")
    first = walk.mail("", SHOP, "Order 1001", "Thank you.")
    assert walk.mail("", SHOP, "Order 1001 is on its way", "TRK-A1")["thread"] != first["thread"]


def test_a_rule_above_suspect_mail_can_show_it_but_not_join_or_tag_it():
    text = [
        rule(
            "mine",
            READ,
            run("order", message=ref("trigger.message"), issuer="ct_shop"),
            do("joinThread", thread=ref("order.thread")),
            do("tagThread", value=ref("order.tracking")),
        ),
        rule("show", do("joinThread", thread=pick("new")), do("moveThread", place=pick("now"))),
    ]
    walk = with_rule(text, "suspect-mail")
    first = walk.mail("", SHOP, "Hello", "TRK-A1")
    row = walk.mail("", SHOP, "Hello", "TRK-A1", suspect=True)
    assert (row["thread"] != first["thread"], row["place"], row["summary"]) == (True, "now", "none")
    assert walk.core.threads[row["thread"]]["tags"] == set()


def test_notify_above_a_rule_that_archives_notifies_for_nothing():
    row = moved("notify", "clinic").mail("", STRANGER, "Spring", list="garden")
    assert (row["place"], row["notify"]) == ("archive", True)


def test_a_stop_on_top_leaves_everything_in_the_inbox_and_silent():
    walk = with_rule([rule("s", STOP)], "suspect-mail")
    first = walk.mail("", SISTER, "Hello")
    for extra in ({}, {"suspect": True}, {"references": ["m1"]}):
        row = walk.mail("", SISTER, "Hello", WINNER, **extra)
        assert (row["place"], row["notify"], row["summary"]) == ("inbox", False, "none")
        assert row["thread"] != first["thread"]


@pytest.mark.parametrize("place", ["archive", "desk"])
def test_a_stop_below_a_join_hides_an_answer_in_a_thread_out_of_sight(place):
    walk = with_rule([rule("s", STOP)], "clinic")
    first = walk.mail("", SHOP, "Hello")
    walk.write(first["thread"], "you1")
    walk.core.you_move(first["thread"], place)
    row = walk.mail("", SHOP, "Re", references=["you1"])
    assert (row["thread"], row["place"], row["notify"]) == (first["thread"], place, False)


JOINS = [
    rule(
        "joins",
        READ,
        when("message.from", "is", "orders@shop.example"),
        do("joinThread", thread=pick("th_backups")),
    )
]


@pytest.mark.parametrize("how", ["deleted", "off", "stop"])
@pytest.mark.parametrize("by", ["a reply", "a rule"])
def test_new_mail_is_never_left_in_trash_unless_a_rule_chose_that(how, by):
    def place(*more):
        stop = [STOP] if how == "stop" else []
        joins = rule(
            "h",
            run("findThread", message=ref("trigger.message")),
            do("joinThread", thread=ref("findThread.thread")),
            *stop,
        )
        first = JOINS if by == "a rule" else []
        rules = [*first, *(rule("t", *joins["steps"][:2], *steps) for steps in more), joins]
        walk = Walk("", yours=rules, off=["back-again"] if how == "off" else [])
        if how == "deleted":
            walk.core.rules = [r for r in walk.core.rules if r["id"] != "back-again"]
        old = walk.mail("", SHOP if by == "a rule" else SISTER, "Hello")["thread"]
        walk.core.you_move(old, "trash")
        row = walk.mail("", SHOP, "Re", references=["m1"])
        assert row["thread"] == old
        return row["place"], row["rules"][-1]

    assert place() == ("inbox", "Not left in Trash")

    def chose(to):
        return [do("moveThread", place=pick(to))]

    for to in ("trash", "archive", "now"):
        assert place(chose(to))[0] == to
        assert place(chose(to))[1] != "Not left in Trash"
    # A choice that can't be done isn't one.
    assert place([do("moveThread", place=ref("bill.due"))])[0] == "inbox"
    assert place(chose("spam"))[0] == "spam"


def test_nor_if_current_thread_itself_breaks():
    """`missing` holds then, so "No place yet" brings it out."""
    walk = Walk("", replace=[swap("thread", crashes)])
    first = walk.mail("", SHOP, "Hello")
    walk.core.you_move(first["thread"], "trash")
    row = walk.mail("", SHOP, "Re", references=["m1"])
    assert (row["thread"], row["place"]) == (first["thread"], "inbox")
    assert row["rules"][-1] == "No place yet"


def test_none_wins_wherever_its_rule_is():
    walk = moved("summarise", "clinic")
    assert walk.mail("", CLINIC, "Results")["summary"] == "none"
    assert walk.mail("", SHOP, "Hello")["summary"] == "standard"


def test_none_wins_even_below_a_stop():
    """The rule never ran, so core can't know. As when it broke, the text is kept back."""
    walk = moved("summarise", "clinic")
    at = [r["id"] for r in walk.core.rules].index("clinic")
    walk.core.rules[at:at] = [rule("s", STOP)]
    assert walk.mail("", CLINIC, "Results")["summary"] == "none"
    # Not for a rule that is off, or once no rule below says it.
    walk.core.rules = [r for r in walk.core.rules if r["id"] not in ("clinic", "login-codes")]
    assert walk.mail("", CLINIC, "Results")["summary"] == "standard"


# --- what goes by what an action does, now that no rule is special ---


@pytest.mark.parametrize("by", ["order.thread", "findThread.thread", "new"])
def test_a_reply_header_and_a_new_thread_show_nothing_about_where_a_tag_belongs(by):
    """So neither moves one from another thread, in any rule."""
    text = [
        rule(
            "r",
            READ,
            when("message.subject", "is", "Re"),
            run("findThread", message=ref("trigger.message")),
            run("order", message=ref("trigger.message"), issuer="ct_shop"),
            do("joinThread", thread=pick(by) if by == "new" else ref(by)),
            do("tagThread", value=ref("order.tracking"), key="my.parcel"),
        )
    ]
    walk = Walk("", yours=text)
    first = walk.mail("", SHOP, "Hello")["thread"]
    walk.core.tag(("my.parcel", "TRK-A1"), first, may_move=True)
    other = walk.mail("", SHOP, "Order 1", "Thanks.")["thread"]
    walk.core.tag(("order.number", "ct_shop/1"), other, may_move=True)
    walk.mail("", SHOP, "Re", "TRK-A1 order 1", references=["m2"])
    assert walk.core.tags["my.parcel", "TRK-A1"] == (other if by == "order.thread" else first)


def test_any_rule_can_join_by_a_reply_header_or_not_at_all_for_an_unverified_sender():
    text = [
        rule(
            "r",
            run("findThread", message=ref("trigger.message")),
            do("joinThread", thread=ref("findThread.thread")),
        )
    ]
    walk = Walk("", yours=text, off=["join"])
    first = walk.mail("", SHOP, "Hello")
    row = walk.mail("", SISTER, "Re", references=["m1"], verified=False)
    assert row["thread"] == first["thread"]
    walk.core.rules = [rule("n", do("joinThread", thread=pick("new"))), *account()]
    row = walk.mail("", SISTER, "Re", references=["m1"], verified=False)
    assert (row["thread"] != first["thread"], row["rules"][0]) == (True, "N")


# --- each `stop` that the walk-through rules lost ---


@pytest.mark.parametrize(
    ("mail", "place", "todo", "notify"),
    [
        ((CLINIC, "Results"), "inbox", [], True),
        (("login@bank.example", "Your code is 1"), "inbox", [], True),
        ((NAS, "Backup failed: 2 succeeded, 1 failed"), "now", ["Fix the backup"], True),
        ((SHOP, "Order 1001", "Thank you. Amount due $9."), "inbox", ["Watch for order"], True),
        ((SISTER, "Dinner", "Amount due $9."), "now", [], True),
    ],
)
def test_an_exception_does_what_the_stop_did(mail, place, todo, notify):
    row = Walk("").mail("", *mail, list="a-list")
    assert (row["place"], row["todo"], row["notify"]) == (place, todo, notify)
    assert "Newsletters" not in row["rules"]
