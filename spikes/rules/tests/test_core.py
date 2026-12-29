"""What core guarantees, whatever the rules say."""

import random
from collections import Counter

import pytest

from rulespike import core, modules
from rulespike.build import READ, STOP, do, later, pick, put_off, ref, rule, run, when
from rulespike.core import PLACES
from rulespike.handler import run_rules
from rulespike.setup import account, load
from rulespike.types import ARRIVES, TYPES
from rulespike.walks import CI, COURIER, NAS, POWER, SHOP, SISTER, WINNER, Walk

ANYONE_JOINS = [
    rule(
        "careless",
        READ,
        run("order", message=ref("trigger.message"), issuer="ct_shop"),
        do("joinThread", thread=ref("order.thread")),
        do("tagThread", value=ref("order.number")),
        do("tagThread", value=ref("order.tracking")),
    )
]


def test_a_careless_rule_joins_a_forged_sender_and_a_careful_one_doesnt():
    """Core doesn't check who sent it. But what a stranger sends tags nothing."""
    careful = [
        rule("careful", READ, when("message.from", "is", SHOP), *ANYONE_JOINS[0]["steps"][1:])
    ]
    for rules, joins in ((ANYONE_JOINS, True), (careful, False)):
        walk = Walk("", yours=rules)
        real = walk.mail("", SHOP, "Order 1001", "TRK-A1")
        forged = walk.mail("", SHOP, "Hello", "TRK-A1", verified=False)
        assert (forged["thread"] == real["thread"]) == joins
        new = walk.mail("", SHOP, "Hello", "TRK-B2", verified=False)["thread"]
        assert walk.core.threads[new]["tags"] == set()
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
    assert incoming(walk) == ["m1"]


def test_a_repeat_of_a_stored_message_runs_no_rules():
    walk = Walk("")
    mail = walk.draft(SHOP, "Order 1001", "Thank you.")["message"] | {"verified": True}
    assert walk.core.receive(mail)
    runs, log = list(walk.core.runs), list(walk.core.log)
    assert walk.core.receive(mail) is None
    assert (walk.core.runs, walk.core.log) == (runs, log)


BLOCK = [
    rule(
        "all",
        READ,
        do("labelThread", label=pick("lb_x")),
        do("addMessage", type=pick("next-step"), text="Read it"),
        do("tagThread", value=ref("message.subject")),
        do("summariseThread", summariser=pick("text"), text="Something came"),
        do("notify", phone=True),
        name="Everything",
    ),
    rule(
        "block",
        READ,
        when("message.claimedFrom", "is", "pest@pest.example"),
        do("moveThread", place=pick("spam")),
    ),
]


@pytest.mark.parametrize("verified", [True, False])
def test_blocking_goes_by_the_claimed_address(verified):
    walk = Walk("", yours=BLOCK)
    row = walk.mail("", "pest@pest.example", "Hi", verified=verified)
    assert (row["place"], row["summary"], row["notify"]) == ("spam", '"Something came"', False)
    assert (row["labels"], row["todo"]) == ([], [])
    assert walk.core.threads[row["thread"]]["tags"] == set()


@pytest.mark.parametrize(
    ("before", "to", "after"),
    [
        ("archive", "archive", "archive"),
        ("archive", "now", "now"),
        ("trash", "archive", "archive"),
        ("inbox", "archive", "archive"),
        ("inbox", "now", "now"),
        ("now", "inbox", "inbox"),
        ("desk", "archive", "archive"),
        ("desk", "think", "think"),
        ("desk", "inbox", "inbox"),
        ("archive", "trash", "trash"),
        ("now", "spam", "spam"),
        ("archive", "nowhere", "inbox"),  # no such place, so "Back again" decides
    ],
)
def test_your_rule_moves_a_thread_from_any_place_to_any_other(before, to, after):
    text = [
        rule("m", READ, when("message.subject", "is", "move"), do("moveThread", place=pick(to)))
    ]
    walk = Walk("", yours=text)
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
    """`bill.due` with no `dates` between. Core has a limit of its own for a timer. One that is past
    comes within the hour. A thread in `day` with no timer waits for the next message."""
    text = [
        rule(
            "b",
            run("bill", message=ref("trigger.message")),
            *put_off(ref("bill.due")),
        )
    ]
    walk = Walk("", yours=text)
    for due, place in (("2027-03-05", "day"), ("2099-01-01", "day"), ("2027-02-01", "now")):
        row = walk.mail("", POWER, "Bill", f"Due {due}")
        assert row["place"] == "day" and bool(row["day"]) == (due != "2099-01-01")
        walk.core.hours_pass(1)
        assert walk.core.threads[row["thread"]]["place"] == place


DAYS = [
    rule(
        "one",
        READ,
        when("message.subject", "is", "one"),
        run("bill", message=ref("trigger.message")),
        *put_off(ref("bill.due")),
    ),
    rule(
        "two",
        READ,
        when("message.subject", "is", "two"),
        run("bill", message=ref("trigger.message")),
        *put_off(ref("bill.due")),
    ),
]


@pytest.mark.parametrize(
    ("subject", "by_hand", "day"),
    [
        ("one", False, "2027-03-05"),  # the same rule, with a newer date
        ("two", False, "2027-03-05"),
        ("one", True, "2027-03-05"),
    ],
)
def test_any_rule_can_change_a_day(subject, by_hand, day):
    walk = Walk("", yours=DAYS)
    first = walk.mail("", POWER, "one", "Due 2027-03-09")
    if by_hand:
        walk.core.you_move(first["thread"], "day", "2027-03-20", "now")
    reply = {"references": [first["message"]]}
    row = walk.mail("", POWER, subject, "Due 2027-03-05", **reply)
    assert (row["thread"], row["place"], row["day"]) == (first["thread"], "day", day)
    if subject == "one" and not by_hand:
        # Its place is the same, so a date that can't be used leaves the timer it had.
        assert walk.mail("", POWER, "one", "Due 2027-03-07", **reply)["day"] == "2027-03-07"
        assert walk.mail("", POWER, "one", "Due 2099-03-07", **reply)["day"] == "2027-03-07"


def test_two_weeks_from_now():
    text = [
        rule(
            "later",
            READ,
            run("dates", from_=ref("message.arrived"), plusDays=14),
            *put_off(ref("dates.day")),
        )
    ]
    assert Walk("", yours=text).mail("", SHOP, "Hello")["day"] == "2027-03-15"


def test_a_delay_is_counted_from_when_it_was_set():
    text = [rule("l", *later("archive", 2))]
    walk = Walk("", yours=text)
    walk.core.hours_pass(5)
    thread = walk.mail("", SHOP, "Hello")["thread"]
    places = []
    for _ in range(2):
        walk.core.hours_pass(1)
        places.append(walk.core.threads[thread]["place"])
    assert places == ["inbox", "archive"]


def test_moving_it_by_hand_cancels_a_delay():
    walk = Walk("")
    code = walk.mail("", "login@bank.example", "Your code is 123456")
    walk.core.you_move(code["thread"], "now")
    walk.core.hours_pass(1)
    assert walk.core.threads[code["thread"]]["place"] == "now"


# --- labels ---

LABELS = [
    rule(
        "on", READ, when("message.subject", "contains", "on"), do("labelThread", label=pick("lb_x"))
    ),
    rule(
        "off",
        READ,
        when("message.subject", "contains", "off"),
        do("unlabelThread", label=pick("lb_x")),
    ),
]


def label_after(rules, *subjects, by_hand=False):
    walk = Walk("", yours=rules)
    first = walk.mail("", SHOP, "Hello")
    if by_hand:
        walk.core.you_label(first["thread"], "lb_x")
    for subject in subjects:
        walk.mail("", SHOP, subject, references=[first["message"]])
    return walk.rows[-1]["labels"]


def test_a_rule_takes_off_a_label_only_if_a_rule_put_it_on():
    rules = LABELS
    assert label_after(rules, "on") == ["x"]
    assert label_after(rules, "on", "off") == []
    assert label_after(rules, "off", by_hand=True) == ["x"]
    assert label_after(rules, "on", "off", by_hand=True) == ["x"]


def test_on_and_off_for_one_message_the_first_rule_decides():
    rules = LABELS
    assert label_after(rules, "on, off") == ["x"]
    assert label_after(rules[::-1], "on", "on, off") == []


# --- fields of a message, summaries, and adding messages ---


def stored(steps):
    walk = Walk("", yours=[rule("r", READ, *steps)])
    row = walk.mail("", SHOP, "person")
    return walk.core.messages["m1"], row


@pytest.mark.parametrize(
    ("steps", "read", "kind"),
    [
        ("", False, None),
        ([do("setMessage", read=True)], True, None),
        ([do("setMessage", read=False), do("setMessage", read=True)], True, None),
        (
            [do("setMessage", senderKind="bulk"), do("setMessage", senderKind="person")],
            False,
            "bulk",
        ),
        ([do("setMessage", senderKind="bulk", read=True)], True, "bulk"),
        (
            [do("setMessage", senderKind="friend"), do("setMessage", senderKind="person")],
            False,
            "person",
        ),
        ([do("setMessage", colour=1, thread=2)], False, None),
    ],
)
def test_each_field_has_its_values_and_its_way_to_combine(steps, read, kind):
    message, _ = stored(steps)
    assert (message["read"], message["senderKind"]) == (read, kind)
    assert "colour" not in message and message["thread"] == "th_2"


def test_a_new_field_is_one_more_row(monkeypatch):
    row = {"kind": "number", "allowed": (1, 2, 3), "combine": lambda v: max(v, default=0)}
    monkeypatch.setitem(core.FIELDS, "weight", row)
    message, _ = stored(
        [do("setMessage", weight=1), do("setMessage", weight=3), do("setMessage", weight=2)]
    )
    assert message["weight"] == 3


@pytest.mark.parametrize(
    ("steps", "summary"),
    [
        ("", "standard"),
        (
            [
                do("summariseThread", summariser=pick("none")),
                do("summariseThread", summariser=pick("standard")),
            ],
            "none",
        ),
        (
            [
                do("summariseThread", summariser=pick("text"), text="Mine"),
                do("summariseThread", summariser=pick("standard")),
            ],
            '"Mine"',
        ),
        (  # `none` is the only one that wins from below
            [
                do("summariseThread", summariser=pick("text"), text="Mine"),
                do("summariseThread", summariser=pick("none")),
            ],
            "none",
        ),
        (
            [
                do("summariseThread", summariser=pick("clever")),
                do("summariseThread", summariser=pick("none")),
            ],
            "none",
        ),
        ([do("summariseThread", summariser="none")], "standard"),  # text is not a summariser
    ],
)
def test_the_first_summary_that_can_be_made_wins(steps, summary):
    assert stored(steps)[1]["summary"] == summary


def test_a_rule_never_adds_a_message_that_sends(monkeypatch):
    """`check` refuses these rules. Core doesn't rely on that, and goes by the flag."""
    steps = [
        do("addMessage", type=pick("email"), text="Away"),
        do("addMessage", type=pick("poem"), text="Hi"),
    ]
    walk = Walk("", yours=[rule("r", *steps)])
    walk.mail("", SHOP, "Hello")
    assert list(walk.core.messages) == ["m1"]
    monkeypatch.setitem(TYPES, "email", {"sends": False, "private": True, "untilDone": True})
    assert stored(steps)[1]["todo"] == ["Away"]


# --- after everything ---


@pytest.mark.parametrize("rules_ran", [False, True])
def test_mail_is_stored_when_the_handler_itself_raises_an_error(monkeypatch, rules_ran):
    """Even if every rule had run first, none of what they asked for counts."""

    def broken(rules, *rest):
        actions = run_rules(rules, *rest) if rules_ran else []
        raise RuntimeError(f"after {len(actions)} actions")

    monkeypatch.setattr(core, "run_rules", broken)
    walk = Walk("")
    rows = [walk.mail("", SISTER, "Hello"), walk.mail("", NAS, "Backup succeeded")]
    assert [(row["place"], row["labels"], row["summary"]) for row in rows] == [
        ("inbox", [], "none")
    ] * 2
    assert len({row["thread"] for row in rows} | {"th_backups"}) == 3
    assert all(row["rules"] == ["Core itself"] for row in rows)
    assert set(walk.core.messages) == {"m1", "m2"}


def test_a_stop_cant_skip_what_comes_after_everything():
    walk = Walk("")
    walk.core.rules = [*[rule("s", STOP)], *walk.core.rules]
    row = walk.mail("", SHOP, "Order 1001", "Thank you.")
    assert (row["place"], row["rules"]) == ("inbox", ["No thread yet", "No place yet"])


def test_after_everything_leaves_alone_what_the_rules_chose():
    walk = Walk("")
    first = walk.mail("", SISTER, "Hello")
    again = walk.mail("", SISTER, "Re: Hello", references=[first["message"]])
    assert first["place"] == again["place"] == "now"
    assert first["rules"] == again["rules"] == ["Join", "Family", "Summarise", "Notify"]


def test_each_of_the_two_works_without_the_other():
    walk = Walk("")
    walk.core.rules = [rule("m", do("moveThread", place=pick("now")))]
    row = walk.mail("", SHOP, "Hello")
    # It has no thread to move until the list is over, so nothing it asks for is done.
    assert (row["place"], row["rules"]) == ("inbox", ["No thread yet", "No place yet"])
    walk.core.rules = [
        rule("m", do("joinThread", thread=pick("new")), do("moveThread", place=pick("now")))
    ]
    row = walk.mail("", SHOP, "Hello")
    assert (row["place"], row["rules"]) == ("now", ["M"])
    walk.core.rules = [r for r in load("starting") if r["id"] == "join"]
    row = walk.mail("", SHOP, "Hello")
    assert (row["place"], row["rules"]) == ("inbox", ["Join", "No place yet"])


def test_after_everything_still_runs_when_the_rules_above_break_the_handler(monkeypatch):
    walk = Walk("")

    def broken(rules, *rest):
        if not isinstance(rules, list):  # only core's own come as one
            raise RuntimeError("broken")
        return run_rules(rules, *rest)

    monkeypatch.setattr(core, "run_rules", broken)
    row = walk.mail("", SHOP, "Hello")
    assert (row["place"], row["rules"]) == ("inbox", ["No thread yet", "No place yet"])


def test_a_message_with_no_text_worth_summarising():
    standard = [rule("s", do("summariseThread", summariser=pick("standard")))]
    own = [rule("s", do("summariseThread", summariser=pick("text"), text="A photo"))]
    for rules, summary in (([], "none"), (standard, "none"), (own, '"A photo"')):
        assert Walk("", yours=rules).mail("", SHOP, "Hi", canSummarise=False)["summary"] == summary


def test_nothing_is_sent_to_the_phone_for_what_a_rule_marked_read():
    _, row = stored([do("setMessage", read=True), do("notify", phone=True)])
    assert (row["place"], row["notify"]) == ("inbox", False)


def test_at_most_two_added_and_two_finished_for_one_message():
    adds = [
        rule(
            f"a{n}",
            READ,
            when("message.subject", "is", "add"),
            do("addMessage", type=pick("next-step"), text=f"{n}"),
        )
        for n in (1, 2, 3)
    ]
    finish = [do("finishMessages", rule=pick(f"a{n}")) for n in (1, 2, 3)]
    done = rule("f", READ, when("message.subject", "is", "done"), *finish)
    walk = Walk("", yours=[*adds, done])
    first = walk.mail("", SHOP, "add")
    reply = {"references": [first["message"]]}
    assert first["todo"] == ["1", "2"]
    # The third had no room the first time, and is not counted as open.
    assert walk.mail("", SHOP, "add", **reply)["todo"] == ["1", "2", "3"]
    assert walk.mail("", SHOP, "done", **reply)["todo"] == ["3"]


# --- a rule that breaks ---

BAD_STEPS = [{"if": []}, "not a step", {"run": "nothing-of-that-name"}]


def break_rule(walk, rule_id):
    """Its first step raises an error."""
    (rule,) = [r for r in walk.core.rules if r["id"] == rule_id]
    rule["steps"] = [{"if": []}, *rule["steps"]]
    return walk


@pytest.mark.parametrize("bad", BAD_STEPS)
def test_a_bad_rule_of_yours_stops_no_other(bad):
    walk = Walk(
        "", yours=[{"id": "bad", "when": ARRIVES, "name": "Bad", "steps": [bad]}, *load("yours")]
    )
    order = walk.mail("", SHOP, "Order 1001", "Thank you.")
    assert (order["labels"], order["place"]) == (["shopping"], "inbox")
    assert "rule bad: " in order["log"][0]
    assert walk.mail("", "x@y.example", "Hello", WINNER)["place"] == "spam"


@pytest.mark.parametrize("bad", BAD_STEPS)
def test_text_is_kept_back_if_the_rule_that_broke_could_have_said_none(bad):
    def summary(says):
        broken = rule("p", bad, do("summariseThread", summariser=pick(says)))
        return Walk("", yours=[broken]).mail("", SHOP, "Hello")["summary"]

    assert summary("none") == "none"
    assert summary("standard") == ("none" if bad == "not a step" else "standard")


def test_suspect_mail_never_joins_even_when_its_rule_has_broken():
    walk = break_rule(Walk(""), "suspect-mail")
    order = walk.mail("", SHOP, "Order 1001", "Thank you.")
    walk.write(order["thread"], "you1")
    for how in ({"references": ["you1"]}, {}):
        row = walk.mail("", SHOP, "Order 1001", "TRK-A1", suspect=True, **how)
        assert (row["thread"] != order["thread"], row["place"]) == (True, "inbox")
        assert walk.core.threads[row["thread"]]["tags"] == set()
        assert "rule suspect-mail: " in row["log"][0]


def test_spam_is_seen_and_your_rules_run_when_the_spam_check_has_broken():
    walk = break_rule(Walk(""), "spam-check")
    assert walk.mail("", "x@y.example", "Hello", WINNER)["place"] == "inbox"
    forged = walk.mail("", SHOP, "Order 1001", WINNER, verified=False)
    assert (forged["place"], forged["labels"]) == ("inbox", [])
    assert walk.mail("", SHOP, "Order 1001", "Thank you.")["labels"] == ["shopping"]


def test_an_action_that_core_cant_carry_out_doesnt_lose_the_message():
    walk = Walk("")
    draft = walk.draft(SHOP, "Hello", id="m1")
    draft["actions"].append({"do": "tagThread", "args": None, "rule": "bad"})
    plan = walk.core.commit(draft)
    kept = walk.core.messages["m1"]
    assert (plan["used"], plan["summary"]["summariser"]) == ([], "none")
    assert walk.core.threads[kept["thread"]]["place"] == "inbox"


# --- tags ---


def tags(**given):
    return rule(
        "tags",
        READ,
        when("message.domain", "is", "shop.example"),
        run("contacts", email=ref("message.from")),
        run("order", "o", message=ref("trigger.message"), issuer=ref("contacts.id")),
        run("courier", "order", message=ref("trigger.message")),
        do("joinThread", thread=ref("o.thread")),
        do("tagThread", **given),
    )


@pytest.mark.parametrize(
    ("tag", "stored"),
    [
        ({"value": ref("o.number")}, {("order.number", "ct_shop/1001")}),
        # `order` is what the rule calls it.
        ({"value": ref("order.tracking")}, {("courier.tracking", "TRK-A1")}),
        ({"value": ref("o.tracking"), "key": "my.parcel"}, {("my.parcel", "TRK-A1")}),
        ({"value": ref("o.tracking"), "key": "order.number"}, set()),
        ({"value": "shop.example/7", "key": "order.number"}, set()),
        ({"value": "7"}, set()),
    ],
)
def test_a_rule_cant_write_under_a_modules_name(tag, stored):
    walk = Walk("", yours=[tags(**tag)])
    row = walk.mail("", SHOP, "Order 1001", "TRK-A1")
    assert walk.core.threads[row["thread"]]["tags"] == stored


def test_no_rule_can_tag_for_a_forged_sender():
    walk = Walk("", yours=[])
    text = [
        rule(
            "t",
            run("order", message=ref("trigger.message"), issuer="ct_shop"),
            do("tagThread", value=ref("order.tracking")),
        )
    ]
    walk.core.rules += text
    for verified, tags in ((False, set()), (True, {("order.tracking", "TRK-A1")})):
        row = walk.mail("", SHOP, "Hello", "TRK-A1", verified=verified)
        assert walk.core.threads[row["thread"]]["tags"] == tags


def test_a_thread_isnt_said_to_have_a_tag_that_now_leads_to_another():
    """It was in spam when the tag moved on, and then it was taken out again."""
    walk = Walk("")
    old = walk.mail("", SHOP, "Order 1001 is on its way", "TRK-A1")["thread"]
    walk.core.you_move(old, "spam")
    new = walk.mail("", SHOP, "Order 1001 is on its way", "TRK-A1")["thread"]
    walk.core.you_move(old, "inbox")
    question = modules.ask("tags", "order.tracking", None)
    message = walk.core.messages["m1"]["message"]
    answers = [walk.core.answer(message, question | {"is": thread}, []) for thread in (old, new)]
    assert answers == [[], ["TRK-A1"]]


def test_a_reply_that_quotes_an_order_doesnt_take_its_tag():
    walk = Walk("")
    order = walk.mail("", SHOP, "Order 1001", "Thank you.")
    other = walk.mail("", SHOP, "Hello")
    walk.write(other["thread"], "you1")
    answer = walk.mail("", SHOP, "About order 1001", references=["you1"])
    assert answer["thread"] == other["thread"]
    assert walk.mail("", SHOP, "Order 1001 is on its way")["thread"] == order["thread"]


# --- any rules, in any order ---


def incoming(walk):
    return [m for m, message in walk.core.messages.items() if message["by"] == "them"]


def chosen_place(actions):
    """What the first `moveThread` that isn't core's own asks for, of those that can be done."""
    own = ("no-thread", "no-place", "not-left-in-trash")
    moves = [a for a in actions if a["do"] == "moveThread" and a["rule"] not in own]
    places = [a["args"]["place"]["value"]["id"] for a in moves]
    return next(iter(places), None)


BIN = [
    rule(
        "bin",
        READ,
        when("message.subject", "contains", "bill"),
        do("moveThread", place=pick("trash")),
    ),
    rule("halt", READ, when("message.subject", "contains", "passed"), STOP),
]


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
            "references": rng.sample(came := incoming(walk), min(1, len(came))),
        }
        extra |= {"list": "a-list"} if rng.random() < 0.3 else {}
        mail = (rng.choice(senders), rng.choice(subjects), rng.choice(texts))
        before = {k: v["place"] for k, v in walk.core.threads.items()}
        draft = walk.draft(*mail, **extra)
        actions = walk.core.usable(draft["message"], draft["actions"])[1]
        row = walk.commit("", draft)
        if row["place"] in ("spam", "trash"):  # only because a rule chose that
            assert chosen_place(actions) == row["place"]
        assert before.get(row["thread"]) != "spam"
        assert not (extra["suspect"] and row["thread"] in before)
        if rng.random() < 0.2:
            place = rng.choice(["now", "desk", "archive", "spam", "trash", "trash"])
            walk.core.you_move(rng.choice(list(walk.core.threads)), place)


def check(walk):
    """Every message is in one thread, and every thread in one place."""
    held = [m for thread in walk.core.threads.values() for m in thread["messages"]]
    assert Counter(held) == Counter(list(walk.core.messages))
    assert all(
        m in walk.core.threads[k["thread"]]["messages"] for m, k in walk.core.messages.items()
    )
    assert all(thread["place"] in PLACES for thread in walk.core.threads.values())


@pytest.mark.parametrize("seed", range(120))
def test_the_guarantees_hold_with_the_whole_list_shuffled_and_any_rules_missing(seed):
    rng = random.Random(seed)
    walk = Walk("")
    rules = [one for one in [*account(), *BIN] if rng.random() < rng.choice([1, 0.7])]
    rng.shuffle(rules)
    if steps := seed % 3 == 0:
        for one in rules:
            rng.shuffle(one["steps"])
    walk.core.rules = rules
    busy_week(walk, rng)
    check(walk)
    assert len(incoming(walk)) == 25
    if not steps:
        assert walk.core.log == []
        if any(one["id"] == "clinic" for one in rules):
            clinic = [
                m for m in from_them(walk) if m["message"]["claimedDomain"] == "clinic.example"
            ]
            assert all(m["summary"] == {"summariser": "none"} for m in clinic)


def from_them(walk):
    return [m for m in walk.core.messages.values() if m["by"] == "them"]


def test_with_no_rules_at_all_mail_is_stored_in_the_inbox():
    walk = Walk("")
    walk.core.rules = []
    rows = [walk.mail("", SHOP, "Hello") for _ in range(3)]
    assert len({row["thread"] for row in rows}) == 3
    assert {row["place"] for row in rows} == {"inbox"}
    assert load("starting")  # the files are untouched
