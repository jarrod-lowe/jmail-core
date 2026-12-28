"""`deleteForGood`: the message that the rule ran for is deleted, and never its thread."""

import random
from copy import deepcopy

import pytest
from test_core import check
from test_saved import HOLD, STRANGER, finds, her_thread, state

from rulespike.build import READ, STOP, changed, do, later, on, pick, ref, rule, run, when
from rulespike.check import problems
from rulespike.setup import IDS, account, load
from rulespike.types import ARRIVES, PRE_SEND, SAVED
from rulespike.walks import CI, EMAIL, SHOP, SISTER, Walk, crashes, deletes, swap

GONE = [rule("gone", READ, when("message.subject", "contains", "bye"), do("deleteForGood"))]
ALL = [
    rule(
        "all",
        READ,
        do("joinThread", thread=pick("th_2")),
        do("tagThread", value=ref("message.subject"), key="my.about"),
        do("labelThread", label=pick("lb_x")),
        do("addMessage", type=pick("next-step"), text="Look"),
        do("moveThread", place=pick("now")),
        do("notify", phone=True),
        do("summariseThread", summariser=pick("standard")),
    )
]


def in_it(core, thread="th_2"):
    return core.threads[thread]["messages"]


def test_mail_is_deleted_with_no_check_of_who_sent_it_and_no_thread_is_made():
    walk = Walk("", yours=GONE)
    before = state(walk.core)
    row = walk.mail("", STRANGER, "bye", verified=False)
    assert (row["thread"], row["rules"], row["notify"]) == (None, ["Gone"], False)
    assert state(walk.core) == before
    assert walk.mail("", STRANGER, "Hello")["thread"] == "th_2"


def test_what_else_was_asked_for_counts_in_a_thread_it_joined():
    walk = her_thread()
    core = walk.core
    core.rules = GONE + ALL
    row = walk.mail("", SISTER, "bye")
    assert in_it(core) == ["m1", (row["message"], "all")]
    assert (row["place"], row["labels"], row["todo"]) == ("now", ["x"], ["Look"])
    assert (row["notify"], row["summary"]) == (False, "none")
    assert core.tags["my.about", "bye"] == "th_2"
    assert row["message"] not in core.messages
    check(walk)


def test_a_thread_that_would_have_been_new_isnt_made_for_what_else_was_asked():
    walk = her_thread()
    walk.core.rules = GONE + changed(ALL, "th_2", "new")
    before = state(walk.core)
    assert walk.mail("", SISTER, "bye")["thread"] is None
    assert state(walk.core) == before


@pytest.mark.parametrize("place", ["trash", "archive", "desk"])
def test_a_thread_it_joined_is_as_it_was_if_nothing_else_was_asked(place):
    """So core doesn't take it out of trash, a delay goes on, and it can still be archived whole."""
    walk = her_thread()
    core = walk.core
    core.you_move("th_2", place)
    core.threads["th_2"] |= {"time": {"due": 9, "next": "trash", "by": "r"}}
    core.rules = [
        *GONE,
        rule(
            "j",
            run("findThread", message=ref("trigger.message")),
            do("joinThread", thread=ref("findThread.thread")),
        ),
    ]
    before = deepcopy(core.threads["th_2"])
    row = walk.mail("", SISTER, "bye", references=["m1"])
    assert (row["thread"], core.threads["th_2"]) == ("th_2", before)


@pytest.mark.parametrize(
    ("trigger", "join", "move"),
    [
        (ARRIVES, pick("th_2"), later("trash", 5)),
        (ARRIVES, ref("findThread.thread"), [do("moveThread", place=pick("now"))]),
        (SAVED, ref("message.wantedThread"), [do("moveThread", place=pick("now"))]),
    ],
)
def test_a_thread_it_joined_can_be_moved(trigger, join, move):
    walk = her_thread()
    core = walk.core
    looks = run("findThread" if trigger == ARRIVES else "message", message=ref("trigger.message"))
    core.rules = on(trigger, *GONE, rule("j", looks, do("joinThread", thread=join), *move))
    if trigger == SAVED:
        core.you_draft("th_2", "y1", type=EMAIL, subject="bye")
        core.you_send("y1")
    else:
        walk.mail("", SISTER, "bye", references=["m1"])
    thread = core.threads["th_2"]
    due = {"next": "trash", "due": 5, "by": "j"} if len(move) == 2 else None
    assert (thread["time"], thread["place"]) == (due, "inbox" if due else "now")
    assert thread["messages"] == ["m1"]


def test_a_repeat_doesnt_bring_it_back():
    walk = Walk("", yours=GONE)
    core = walk.core
    twice = [walk.draft(STRANGER, "bye", id="m1") for _ in range(2)]
    assert core.commit(twice[0]) and core.commit(twice[1]) is None
    core.rules = []
    mail = twice[0]["message"] | {"verified": True}
    assert core.receive(mail) is None
    assert core.messages == {}


def test_a_stop_above_prevents_it():
    walk = Walk("", yours=[rule("s", STOP), *GONE])
    assert walk.mail("", STRANGER, "bye")["message"] in walk.core.messages


@pytest.mark.parametrize("trigger", [PRE_SEND, SAVED])
@pytest.mark.parametrize("wants", ["th_2", None])
def test_what_you_send_goes_and_your_copy_is_deleted(trigger, wants):
    walk = her_thread(
        on(
            trigger,
            *GONE,
            rule("w", READ, do("joinThread", thread=ref("message.wantedThread"))),
            rule("x", do("labelThread", label=pick("lb_x"))),
        )
    )
    core, threads = walk.core, len(walk.core.threads)
    core.you_draft(wants, "y1", type=EMAIL, subject="bye")
    assert core.you_send("y1") == {"sent": True, "held": []}
    assert "y1" not in core.messages and "y1" not in core.drafts
    assert (len(core.threads), in_it(core)) == (threads, ["m1"])
    assert core.threads["th_2"]["labels"] == ({"lb_x": "x"} if wants else {})
    check(walk)


def test_if_it_is_held_the_draft_stays():
    walk = her_thread(on(PRE_SEND, *GONE, rule("h", HOLD)))
    walk.core.you_draft("th_2", "y1", type=EMAIL, subject="bye")
    assert not walk.core.you_send("y1")["sent"]
    assert "y1" in walk.core.drafts


def test_a_note_can_delete_itself():
    walk = her_thread(on(SAVED, *GONE))
    walk.core.you_save("th_2", "n1", type={"id": "note"}, subject="bye")
    assert in_it(walk.core) == ["m1"]


def test_an_answer_finds_no_deleted_message_but_an_older_one_it_names():
    walk = her_thread(GONE)
    gone = walk.mail("", SISTER, "bye", references=["m1"])["message"]
    assert finds(walk, gone) == f"new:message.id={gone}"
    assert finds(walk, "m1", gone) == "th_2"
    new = walk.mail("", SISTER, "An answer", references=[gone])["thread"]
    assert new != "th_2" and len(in_it(walk.core, new)) == 1


def test_a_pass_finishes_the_step_and_deletes_itself():
    walk = deletes()
    failed, passed, alone = walk.rows
    assert (passed["thread"], passed["place"]) == (failed["thread"], "archive")
    assert (passed["todo"], passed["done"]) == ([], 1)
    assert in_it(walk.core, passed["thread"]) == ["m1", ("m1", "build-failed")]
    assert alone["thread"] is None and set(walk.core.threads) == {"th_backups", "th_2"}


def test_actions_that_make_no_sense_delete_nothing(monkeypatch):
    walk = Walk("", yours=GONE)
    draft = walk.draft(STRANGER, "bye", id="m1")
    draft["actions"].append({"do": "tagThread", "args": None, "rule": "gone"})
    walk.core.commit(draft)
    assert "m1" in walk.core.messages


@pytest.mark.parametrize("trigger", [ARRIVES, PRE_SEND, SAVED])
@pytest.mark.parametrize("why", ["it failed", "it is off", "the rule broke", None])
@pytest.mark.parametrize(
    "check",
    [
        when("contacts.labels", "containsNot", pick("lb_family")),
        when("order.number", "missing"),
        when("order.number", "isNot", 1),
    ],
)
def test_a_rule_that_breaks_or_uses_a_module_that_failed_deletes_nothing(trigger, why, check):
    """As for a hold. What else the rule asked for still counts."""
    name = check["if"][0].partition(".")[0]
    setup = {"replace": [swap(name, crashes)]} if why == "it failed" else {}
    setup |= {"plugins_off": ["order", "contacts"]} if why == "it is off" else {}
    given = {"message": ref("trigger.message"), "issuer": "x"}
    deletes_it = rule(
        "r",
        READ,
        do("joinThread", thread=pick("th_2")),
        do("labelThread", label=pick("lb_x")),
        run(name, **({"email": ref("message.to")} if name == "contacts" else given)),
        check,
        do("deleteForGood"),
    )
    walk = Walk("", yours=[], **setup)
    core = walk.core
    core.new_thread("inbox", "th_2")
    core.rules = on(trigger, deletes_it)
    if why == "the rule broke":
        core.rules[0]["steps"].append("not a step")
    if trigger != ARRIVES:
        core.you_draft("th_2", "x1", type=EMAIL, to=["aunt@family.example"])
        assert core.you_send("x1")["sent"]
    else:
        walk.mail("", STRANGER, "Hello", id="x1", to=["aunt@family.example"])
    # `contacts` is built in, so nobody can turn it off.
    deleted = why is None or (why == "it is off" and name == "contacts")
    assert in_it(core) == ([] if deleted else ["x1"])
    assert core.threads["th_2"]["labels"] == {"lb_x": "r"}


def test_it_can_be_saved_for_all_three():
    manifests = {k: m["manifest"] for k, m in Walk("").core.modules.items()}
    for one in [*GONE, *on(PRE_SEND, *GONE), *on(SAVED, *GONE)]:
        assert problems(one, manifests, IDS) == []


SOME = [
    rule("a", READ, when("message.subject", "contains", "1001", "bye"), do("deleteForGood")),
    rule(
        "b",
        READ,
        run("thread", thread=ref("message.thread")),
        when("thread.isNew", "is", False),
        do("deleteForGood"),
        do("labelThread", label=pick("lb_x")),
        STOP,
    ),
    *on(PRE_SEND, *GONE),
    *on(SAVED, *changed(changed(GONE, "bye", "boat"), "gone", "gone-too")),
]


def deletes_it(core, draft):
    done = core.usable(draft["message"], draft["actions"])[1]
    return any(action["do"] == "deleteForGood" for action in done)


@pytest.mark.parametrize("seed", range(120))
def test_shuffled_each_message_is_in_one_thread_or_deleted_by_a_rule_that_said_so(seed):
    rng = random.Random(seed)
    walk = Walk("")
    core = walk.core
    rules = [one for one in account(load("yours") + SOME) if rng.random() < 0.8]
    rng.shuffle(rules)
    if seed % 3 == 0:
        for one in rules:
            rng.shuffle(one["steps"])
    core.rules = rules
    core.you_delete(core.new_thread("inbox"))
    came, deleted = [], set()
    for n in range(30):
        others = set(core.messages)
        subject = rng.choice(["Order 1001", "bye", "boat", "Build passed on main", "Hello"])
        if rng.random() < 0.6:
            message = f"m{n}"
            refer = rng.sample(came, min(1, len(came)))
            sender = rng.choice([SHOP, SISTER, STRANGER, CI])
            draft = walk.draft(sender, subject, references=refer, id=message)
            said = deletes_it(core, draft)
            walk.commit("", draft)
            assert core.commit(draft) is None  # it comes again
        else:
            message = f"y{n}"
            core.you_draft(rng.choice([None, *core.threads]), message, type=EMAIL, subject=subject)
            if not core.press(message)["sent"]:
                continue  # with its steps in another order, a one holds everything
            draft = core.run_new(core.drafts.pop(message) | {"when": SAVED})
            said = deletes_it(core, draft)
            core.commit(draft)
        came.append(message)
        deleted |= {message} if said else set()
        assert (message in core.messages) != said
        assert (message in core.deleted) == said
        assert others <= set(core.messages)  # and never another message
        if rng.random() < 0.3:
            core.you_move(rng.choice(list(core.threads)), rng.choice(["trash", "spam", "desk"]))
    assert set(came) - deleted == {m for m in core.messages if isinstance(m, str)}
    check(walk)
