"""What you send or save: a rule puts it in its thread, and rules can also act before it goes."""

import random
from copy import deepcopy
from itertools import chain, combinations

import pytest
from test_core import check

from rulespike.build import READ, STOP, do, on, pick, ref, rule, run, when
from rulespike.exchange import exchange
from rulespike.modules import module
from rulespike.setup import account, load
from rulespike.types import PRE_SEND, SAVED
from rulespike.walks import EMAIL, NOTE, SHOP, SISTER, Walk, crashes, put, swap

STRANGER, YOU = "new@stranger.example", "you@home.example"
STARTING = [rule["id"] for rule in load("starting") if rule["when"] == SAVED]
SOME_OFF = list(chain(*(combinations(STARTING, n) for n in range(len(STARTING) + 1))))
HOLD = do("holdMessage", text="No")


def her_thread(rules=(), **setup):
    """Your sister wrote, in `th_2`. `rules` are yours, above those you started with."""
    walk = Walk("", yours=rules, **setup)
    assert walk.mail("", SISTER, "Hello", id="m1")["thread"] == "th_2"
    return walk


def finds(walk, *references):
    """What `findThread` says of an answer to these messages."""
    message = walk.draft(STRANGER, "Re: Hello", references=list(references))["message"]
    find, core = walk.core.modules["findThread"], walk.core
    args = {"message": {"id": message["id"]}}
    return exchange(find, args, lambda q: core.answer(message, q, []))["thread"]["id"]


# --- where it goes ---


@pytest.mark.parametrize("place", ["inbox", "now", "desk", "day", "archive", "trash", "spam"])
@pytest.mark.parametrize("private", [False, True])
def test_it_lands_where_you_wrote_it_and_an_answer_finds_it_there(private, place):
    walk = her_thread()
    put(walk.core, "th_2", place)
    time = walk.core.threads["th_2"]["time"]
    assert walk.write("th_2", "y1", private, subject="Order 1001") == "th_2"
    thread = walk.core.threads["th_2"]
    assert thread["messages"] == ["m1", "y1"]
    # It moves nothing, but from trash it comes back, and from spam if you sent it.
    back = place == "trash" or (place == "spam" and not private)
    assert thread["place"] == ("inbox" if back else place)
    assert thread["time"] == (None if back else time)
    if not private:
        assert finds(walk, "m1", "y1") == "th_2"
        assert walk.mail("", STRANGER, "Re", references=["y1"])["thread"] == "th_2"


@pytest.mark.parametrize("wants", [None, "deleted", "deleted while your rules run"])
def test_with_no_thread_to_go_to_it_gets_a_new_one(wants):
    def evil(args, answers):
        if "th_2" in walk.core.threads:
            walk.core.you_delete("th_2")
        return {"result": {}}

    slow = on(PRE_SEND, rule("r", run("evil"))) if wants and "while" in wants else []
    walk = her_thread(slow, replace=[module(evil, {}, plugin=True)])
    if wants == "deleted":
        walk.core.you_delete("th_2")
    new = walk.write(wants and "th_2", "y1")
    assert new == "th_3"  # an ID is never used again
    assert walk.core.threads[new]["messages"] == ["y1"]
    assert walk.core.threads[new]["place"] == "now"
    assert walk.write(None, "y2") != new  # with the same subject
    assert finds(walk, "m1", "y1") == new


def test_a_thread_deleted_while_the_second_list_runs_is_noticed():
    def evil(args, answers):
        walk.core.threads.get("th_2") and walk.core.you_delete("th_2")
        return {"result": {}}

    walk = her_thread(replace=[module(evil, {}, plugin=True)])
    walk.core.rules += on(SAVED, rule("r", run("evil")))  # below the one that joins
    new = walk.write("th_2", "y1")
    assert new == "th_3" and walk.core.threads[new]["place"] == "now"


PROJECT = [
    rule(
        "project",
        READ,
        when("message.subject", "startsWith", "Boat:"),
        do("joinThread", thread=pick("th_backups")),
    )
]
BY_ORDER = [
    rule(
        "by-order",
        run("order", message=ref("trigger.message"), issuer="ct_shop"),
        do("joinThread", thread=ref("order.thread")),
        do("tagThread", value=ref("order.number")),
        name="By order",
    )
]


@pytest.mark.parametrize("trigger", [PRE_SEND, SAVED])
def test_a_rule_of_yours_chooses_another_on_its_own_condition(trigger):
    walk = her_thread(on(trigger, *PROJECT))
    assert walk.write("th_2", "y1", subject=" boat: paint") == "th_backups"
    assert walk.write("th_2", "y2", subject="The boat: paint") == "th_2"
    assert finds(walk, "m1", "y1") == "th_backups"  # the newest that it names
    row = walk.mail("", STRANGER, "Re: Boat", references=["m1", "y1"])
    assert row["thread"] == "th_backups"


@pytest.mark.parametrize("trigger", [PRE_SEND, SAVED])
def test_a_plugin_finds_the_thread_by_its_tag(trigger):
    walk = Walk("", yours=load("yours") + on(trigger, *BY_ORDER))
    order = walk.mail("", SHOP, "Order 1001", "Thank you.")["thread"]
    hers = walk.mail("", SISTER, "Hello")["thread"]
    assert walk.write(hers, "y1", text="Where is order 1001?") == order
    assert walk.write(hers, "y2", text="Hello") == hers
    new = walk.write(hers, "y3", text="About order 1002")  # what you write can be the first
    assert new not in (hers, order)
    assert walk.mail("", SHOP, "Order 1002", "Thank you.")["thread"] == new


@pytest.mark.parametrize("how", ["off", "deleted"])
def test_without_the_rule_each_reply_starts_a_thread_and_nothing_is_lost(how):
    walk = her_thread(off=["keep-place"] if how == "off" else [])
    if how == "deleted":
        walk.core.rules = [r for r in walk.core.rules if r["id"] != "keep-place"]
    threads = {walk.write("th_2", f"y{n}", private=n == 2) for n in range(3)}
    assert len(threads) == 3 and "th_2" not in threads
    assert {walk.core.threads[t]["place"] for t in threads} == {"now"}
    assert finds(walk, "m1", "y1") == walk.core.messages["y1"]["thread"]
    check(walk)


def test_a_note_can_be_summarised_or_not():
    walk = her_thread()
    walk.write("th_2", "n1", private=True)
    assert walk.core.messages["n1"]["summary"] == {"summariser": "standard"}
    walk = her_thread(on(SAVED, rule("r", do("summariseThread", summariser=pick("none")))))
    walk.write("th_2", "n1", private=True)
    assert walk.core.messages["n1"]["summary"] == {"summariser": "none"}


def test_a_next_step_of_your_own_is_open_until_it_is_done():
    walk = her_thread()
    walk.core.you_save("th_2", "n1", type={"id": "next-step"}, text="Ring her")
    assert walk.written("", "n1")["todo"] == ["Ring her"]
    walk.core.you_finish("n1")
    assert walk.written("", "n1")["todo"] == []


@pytest.mark.parametrize("place", ["now", "archive"])
@pytest.mark.parametrize("trigger", [None, PRE_SEND, SAVED])
def test_what_you_write_takes_no_tag_from_another(trigger, place):
    """Even if a rule of yours put it there, and not only the thread it asked for."""
    walk = Walk("", yours=load("yours") + (on(trigger, *BY_ORDER) if trigger else []))
    order = walk.mail("", SHOP, "Order 1001", "Thank you.")["thread"]
    walk.core.you_move(order, place)
    walk.write(order, "y1", text="Where is order 1001?")
    take = rule(
        "t",
        run("order", message=ref("trigger.message"), issuer="ct_shop"),
        do("joinThread", thread=pick("th_backups")),
        do("tagThread", value=ref("order.number")),
    )
    walk.core.rules = on(SAVED, take)
    assert walk.write(None, "y2", text="Order 1001") == "th_backups"
    assert walk.core.tags["order.number", "ct_shop/1001"] == order


@pytest.mark.parametrize("place", ["desk", "archive", "now"])
def test_a_rule_can_file_a_thread_you_write_in_from_spam(place):
    walk = her_thread(IN_PLACE + on(PRE_SEND, rule("r", do("moveThread", place=pick(place)))))
    walk.core.you_move("th_2", "spam")
    walk.write("th_2", "y1")
    assert walk.core.threads["th_2"]["place"] == place


def test_no_mail_can_take_the_id_of_a_note():
    walk = her_thread()
    walk.write("th_2", "n1", private=True)
    assert walk.core.commit(walk.draft(STRANGER, "Hello", id="n1")) is None


def test_only_what_sends_is_sent_and_only_what_doesnt_is_saved():
    walk = her_thread()
    with pytest.raises(ValueError, match="is a type that sends"):
        walk.core.you_save("th_2", "y1", type=EMAIL)
    assert walk.core.drafts == {} and "y1" not in walk.core.messages
    assert NOTE["id"] == "note"


# --- what rules ask for before it goes ---

# A draft is in no thread, so a list that acts on the thread first says which.
IN_PLACE = on(
    PRE_SEND,
    rule("asked", READ, do("joinThread", thread=ref("message.wantedThread"))),
    rule(
        "started",
        run("findThread", message=ref("trigger.message")),
        do("joinThread", thread=ref("findThread.thread")),
    ),
)
ACTS = IN_PLACE + on(
    PRE_SEND,
    rule(
        "acts",
        READ,
        run("order", message=ref("trigger.message"), issuer="ct_shop"),
        do("labelThread", label=pick("lb_x")),
        do("tagThread", value=ref("order.number")),
        do("addMessage", type=pick("next-step"), text="Chase it"),
        do("moveThread", place=pick("desk")),
    ),
    rule(
        "soft",
        READ,
        when("message.sendAnyway", "isNot", True),
        when("message.text", "contains", "attached"),
        HOLD,
    ),
)


def state(core):
    return deepcopy((core.threads, core.messages, core.tags))


def test_nothing_is_done_until_it_goes_and_then_each_thing_once():
    walk = her_thread(ACTS)
    core = walk.core
    before = state(core)
    core.you_draft(None, "y1", type=EMAIL, text="Order 1001 is attached")
    for _ in range(2):
        assert not core.you_send("y1")["sent"]
        assert state(core) == before
    assert core.you_send("y1", anyway=True)["sent"]
    thread = core.threads[core.messages["y1"]["thread"]]
    assert thread["labels"] == {"lb_x": "acts"}
    assert thread["tags"] == {("order.number", "ct_shop/1001")}
    assert thread["messages"] == ["y1", ("y1", "acts")]
    assert thread["place"] == "desk"  # it beats "New thread of yours"


def test_a_draft_edited_after_a_hold_starts_afresh():
    walk = her_thread(ACTS)
    walk.core.you_draft(None, "y1", type=EMAIL, text="Order 1001 is attached")
    assert not walk.core.you_send("y1")["sent"]
    thread = walk.write(None, "y1", text="Order 1002")
    assert walk.core.threads[thread]["tags"] == {("order.number", "ct_shop/1002")}
    assert ("order.number", "ct_shop/1001") not in walk.core.tags


def test_the_first_to_choose_wins_across_both_lists():
    def files(name, place, label, *more):
        return rule(
            name,
            *more,
            do("moveThread", place=pick(place)),
            do("labelThread", label=pick(label)),
        )

    first = files("a", "desk", "lb_x", do("joinThread", thread=pick("new")))
    second = files("b", "think", "lb_y", do("unlabelThread", label=pick("lb_x")))
    walk = her_thread(on(PRE_SEND, first) + on(SAVED, second))
    thread = walk.core.threads[walk.write("th_2", "y1")]
    assert thread["messages"] == ["y1"]  # it beats "Where you wrote it"
    assert (thread["place"], thread["labels"]) == ("desk", {"lb_x": "a", "lb_y": "b"})


def test_the_second_list_sees_what_the_first_chose():
    see = rule(
        "b",
        READ,
        run("thread", thread=ref("message.thread")),
        when("message.thread", "is", pick("th_backups")),
        when("thread.isNew", "is", False),
        when("thread.place", "is", pick("archive")),
        do("labelThread", label=pick("lb_x")),
    )
    join = rule("a", do("joinThread", thread=pick("th_backups")))
    walk = her_thread(on(PRE_SEND, join) + on(SAVED, see))
    walk.write("th_2", "y1")
    assert walk.core.threads["th_backups"]["labels"] == {"lb_x": "b"}


def test_a_stop_ends_only_its_own_list():
    text = on(PRE_SEND, rule("a", STOP), rule("b", do("labelThread", label=pick("lb_x"))))
    walk = her_thread(text)
    assert walk.write("th_2", "y1") == "th_2"  # by a rule in the second
    assert walk.core.threads["th_2"]["labels"] == {}
    walk = her_thread(on(SAVED, rule("a", STOP)))
    new = walk.write("th_2", "y1")
    assert walk.core.threads[new]["place"] == "inbox"


NONE = [
    rule(
        "n",
        READ,
        run("order", message=ref("trigger.message"), issuer="ct_shop"),
        do("summariseThread", summariser=pick("none")),
    )
]
NONE_IF = [
    rule("n", *NONE[0]["steps"][:-1], when("order.isOrder", "is", True), NONE[0]["steps"][-1])
]
TEXT = [rule("t", do("summariseThread", summariser=pick("text"), text="Mine"))]


@pytest.mark.parametrize(
    ("text", "summariser"),
    [
        (IN_PLACE + on(PRE_SEND, *TEXT), "text"),
        ([*on(PRE_SEND, *TEXT), *on(SAVED, *NONE)], "none"),
        ([*on(PRE_SEND, *NONE), *on(SAVED, *TEXT)], "none"),
        (on(PRE_SEND, rule("s", STOP), *NONE), "none"),  # it never ran, so nobody knows
        (on(PRE_SEND, *NONE_IF), "standard"),
    ],
)
def test_none_wins_in_either_list(text, summariser):
    walk = her_thread(text)
    walk.write("th_2", "y1")
    assert walk.core.messages["y1"]["summary"]["summariser"] == summariser


def test_none_wins_if_it_couldnt_be_said_as_a_module_failed():
    text = on(PRE_SEND, *NONE_IF)
    walk = her_thread(text, replace=[swap("order", crashes)])
    walk.write("th_2", "y1")
    assert walk.core.messages["y1"]["summary"]["summariser"] == "none"


def test_a_limit_is_for_both_lists_together():
    a, b, c = (rule(name, do("addMessage", type=pick("note"), text="x")) for name in "abc")
    walk = her_thread(IN_PLACE + on(PRE_SEND, a) + on(SAVED, b, c))
    walk.write("th_2", "y1")
    assert walk.core.threads["th_2"]["messages"] == ["m1", "y1", ("y1", "a"), ("y1", "b")]


def test_a_broken_rule_loses_its_hold_and_not_what_else_it_did():
    text = IN_PLACE + on(PRE_SEND, rule("r", do("labelThread", label=pick("lb_x")), HOLD))
    walk = her_thread(text)
    walk.core.you_draft("th_2", "y1", type=EMAIL)
    assert not walk.core.you_send("y1")["sent"]
    walk.core.rules[[r["id"] for r in walk.core.rules].index("r")]["steps"].append("not a step")
    assert walk.core.you_send("y1")["sent"]
    assert walk.core.threads["th_2"]["labels"] == {"lb_x": "r"}


@pytest.mark.parametrize("during", ["the tag moves", "the thread is deleted"])
def test_what_was_chosen_when_you_pressed_send_stands(during):
    core = her_thread(on(PRE_SEND, *BY_ORDER)).core
    first, second = core.new_thread("inbox"), core.new_thread("inbox")
    core.tag(("order.number", "ct_shop/1001"), first, may_move=True)
    core.you_draft("th_2", "y1", type=EMAIL, text="Order 1001")
    assert core.press("y1") == {"sent": True, "held": []}
    if during == "the tag moves":
        core.tag(("order.number", "ct_shop/1001"), second, may_move=True)
    else:
        core.you_delete(first)
    core.go("y1")
    # One that is gone counts as not chosen, so "Where you wrote it" has its turn.
    assert core.messages["y1"]["thread"] == (first if during == "the tag moves" else "th_2")


SEES = [
    (when("thread.isNew", "isNot", False), False, True),
    (when("thread.place", "missing"), False, True),
    (when("thread.place", "is", pick("inbox")), True, False),
    (when("message.wantedThread", "is", pick("th_2")), True, False),
    (when("message.wantedThread", "missing"), False, True),
    (when("message.thread", "missing"), True, True),  # no rule has joined it yet
]


@pytest.mark.parametrize(("condition", "in_hers", "in_none"), SEES)
def test_before_sending_a_rule_sees_the_thread_you_are_writing_in(condition, in_hers, in_none):
    text = on(
        PRE_SEND,
        rule("r", READ, run("thread", thread=ref("message.wantedThread")), condition, HOLD),
    )
    core = her_thread(text).core
    for draft, thread, held in (
        ("a", "th_2", in_hers),
        ("b", None, in_none),
        ("c", "gone", in_none),
    ):
        core.you_draft(thread, draft, type=EMAIL)
        assert core.you_send(draft)["sent"] != held


def test_and_once_a_rule_has_chosen_another_it_sees_that():
    text = on(
        PRE_SEND,
        rule("j", do("joinThread", thread=pick("th_backups"))),
        rule(
            "r",
            READ,
            run("thread", thread=ref("message.thread")),
            when("thread.place", "is", pick("archive")),
            HOLD,
        ),
    )
    core = her_thread(text).core
    core.you_draft("th_2", "y1", type=EMAIL)
    assert not core.you_send("y1")["sent"]


# --- whatever the lists are ---


@pytest.mark.parametrize("broken", ["message", "thread", None])
@pytest.mark.parametrize("off", SOME_OFF, ids=lambda off: "+".join(off) or "none")
def test_there_is_one_thread_and_one_place_whichever_are_off(off, broken):
    walk = her_thread(off=off, replace=[swap(broken, crashes)] if broken else [])
    core = walk.core
    gone = core.new_thread("inbox")
    core.you_delete(gone)
    ids = []
    for wants in ("th_2", None, gone):
        for place in ("trash", "spam", "desk"):
            for private in (False, True):
                core.you_move("th_2", place)
                ids.append(f"y{len(ids)}")
                thread = walk.write(wants, ids[-1], private)
                kept = private or "out-of-spam" in off
                hidden = thread == "th_2" and place == "spam" and kept and broken is None
                assert (core.threads[thread]["place"] == "spam") == hidden
                assert core.threads[thread]["place"] != "trash"
                if broken != "message":
                    assert (thread == "th_2") == (wants == "th_2" and "keep-place" not in off)
    assert set(ids) <= set(core.messages)
    check(walk)


MIXED = [
    *on(
        PRE_SEND,
        *PROJECT,
        *BY_ORDER,
        rule(
            "soft",
            READ,
            when("message.sendAnyway", "isNot", True),
            when("message.text", "contains", "attached"),
            HOLD,
        ),
        rule(
            "files",
            READ,
            when("message.text", "contains", "delivered"),
            do("moveThread", place=pick("archive")),
            STOP,
        ),
    ),
    *on(
        SAVED,
        rule(
            "later",
            READ,
            run("thread", thread=ref("message.thread")),
            when("thread.isNew", "is", False),
            do("labelThread", label=pick("lb_x")),
            do("addMessage", type=pick("next-step"), text="Chase it"),
            do("moveThread", place=pick("desk")),
        ),
        rule(
            "elsewhere",
            READ,
            when("message.subject", "endsWith", "failed"),
            do("joinThread", thread=pick("new")),
            STOP,
        ),
    ),
]


@pytest.mark.parametrize("seed", range(120))
def test_and_with_both_lists_shuffled_and_any_rules_missing_or_broken(seed):
    rng = random.Random(seed)
    fails = rng.choice([None, None, "message", "thread", "order", "findThread"])
    walk = Walk("", replace=[swap(fails, crashes)] if fails else [])
    core = walk.core
    rules = account(load("yours") + MIXED)
    rules = [one for one in rules if rng.random() < rng.choice([1, 0.7])]
    rng.shuffle(rules)
    for one in rules:
        if seed % 3 == 0:
            rng.shuffle(one["steps"])
        if seed % 5 == 0 and rng.random() < 0.2:
            one["steps"].insert(rng.randint(0, len(one["steps"])), rng.choice(["x", {"if": []}]))
    core.rules = rules
    texts = ["Order 1001", "It is attached", "Order 1001 has been delivered.", "TRK-A1"]
    wrote = []
    for n in range(30):
        if rng.random() < 0.4:
            seen = [m for m in core.messages if isinstance(m, str)]
            refer = rng.sample(seen, min(1, len(seen)))
            sender = rng.choice([SHOP, SISTER, STRANGER])
            walk.mail("", sender, rng.choice(texts), "Hello", references=refer, id=f"m{n}")
            continue
        wants = rng.choice([None, "th_deleted", *core.threads])
        spam = {k for k, thread in core.threads.items() if thread["place"] == "spam"}
        subject = rng.choice(["Boat: x", "It failed", "Hello"])
        about = {"subject": subject, "text": rng.choice(texts)}
        if rng.random() < 0.3:
            walk.write(wants, f"y{n}", private=True, **about)
        else:
            before = state(core)
            core.you_draft(wants, f"y{n}", type=EMAIL, **about)
            if not core.you_send(f"y{n}")["sent"]:
                assert state(core) == before
                if not core.you_send(f"y{n}", anyway=True)["sent"]:
                    continue  # its steps are in another order, so it never gives way
        wrote.append(f"y{n}")
        thread = core.messages[wrote[-1]]["thread"]
        place = core.threads[thread]["place"]
        # No one here chooses one. Those after everything need `message` to find its thread.
        assert fails == "message" or place != "trash"
        assert place != "spam" or thread in spam
        if rng.random() < 0.3:
            thread = rng.choice(list(core.threads))
            core.you_move(thread, rng.choice(["trash", "spam", "archive", "desk"]))
    assert set(wrote) <= set(core.messages) and not set(wrote) & set(core.drafts)
    check(walk)


def test_if_the_handler_breaks_what_you_save_is_in_the_inbox(monkeypatch):
    walk = her_thread()

    def broken(*_):
        raise RuntimeError("broken")

    monkeypatch.setattr("rulespike.core.run_rules", broken)
    new = walk.write("th_2", "n1", private=True)
    assert walk.core.threads[new]["place"] == "inbox"
    assert walk.core.messages["n1"]["summary"] == {"summariser": "none"}
    check(walk)


# --- a copy of a message that is here already ---


def mail_like(walk, message_id, **changes):
    return walk.core.messages[message_id]["message"] | {"verified": True} | changes


@pytest.mark.parametrize("early", [False, True])
@pytest.mark.parametrize("sender", [YOU, STRANGER])
def test_a_copy_of_what_you_sent_is_the_same_message_and_runs_no_rules(sender, early):
    """Mail to yourself, or a stranger who sends your own mail back. `early` is when its rules ran
    before you sent it."""
    everything = [
        rule(
            "r",
            do("joinThread", thread=pick("th_backups")),
            do("labelThread", label=pick("lb_x")),
            do("moveThread", place=pick("trash")),
            do("setMessage", read=True),
            do("notify", phone=True),
            do("deleteForGood"),
        )
    ]
    walk = her_thread()
    core = walk.core
    copy = {"id": "y1", "references": ["m1"], "to": [YOU], "verified": sender == YOU}
    draft = walk.draft(sender, "Hello", **copy) if early else None
    assert walk.write("th_2", "y1", to=[YOU]) == "th_2"
    core.rules = everything
    before = state(core)
    if draft:
        assert core.commit(draft) is None
    core.runs.clear()
    assert core.receive(mail_like(walk, "m1", **copy, claimedFrom=sender)) is None
    assert (state(core), core.runs) == (before, [])
    check(walk)


def test_nor_does_one_that_a_rule_deleted_come_back():
    walk = her_thread(on(SAVED, rule("r", do("deleteForGood"))))
    walk.core.you_draft("th_2", "y1", type=EMAIL, to=[YOU])
    walk.core.you_send("y1")
    assert walk.core.receive(mail_like(walk, "m1", id="y1")) is None
    assert "y1" not in walk.core.messages
    check(walk)
