"""`thread.moved`: its rules run once after a move. And what a move does to the timer."""

import pytest
from test_core import check
from test_saved import her_thread

from rulespike.build import READ, STOP, do, later, on, pick, ref, rule, run, when
from rulespike.check import ACTIONS, problems
from rulespike.core import DAY
from rulespike.setup import IDS
from rulespike.types import MOVED, PRE_SEND, SAVED
from rulespike.types import TIME as COMES
from rulespike.walks import EMAIL, SHOP, SISTER, Walk, crashes


def state(core, thread="th_2"):
    found = core.threads[thread]
    return found["place"], found["time"] and (found["time"]["due"], found["time"]["next"])


def says(place):
    return when("thread.place", "is", pick(place))


LOOK = run("thread", thread=ref("trigger.thread"))


# --- the timer ---


def test_a_rule_that_moves_a_thread_cancels_its_timer():
    walk = her_thread([rule("r", do("moveThread", place=pick("archive")))], off=["back-again"])
    walk.core.you_move("th_2", "day", "2027-03-05", "now")
    walk.mail("", SISTER, "Re", references=["m1"])
    assert state(walk.core) == ("archive", None)
    assert walk.core.hours_pass(90 * DAY) == []


@pytest.mark.parametrize("order", [1, -1])
def test_a_timer_set_in_the_same_run_stays_whichever_came_first(order):
    steps = [do("moveThread", place=pick("now")), *later("archive", 5)]
    timer = [rule("t", *steps[1:]), rule("m", steps[0])][::order]
    walk = her_thread(timer)
    assert state(walk.core) == ("now", (5, "archive"))


def test_a_move_and_a_timer_by_hand_are_one_request_and_a_later_move_cancels_it():
    core = her_thread().core
    core.you_move("th_2", "trash", "2027-03-02", "archive")
    assert state(core) == ("trash", (DAY, "archive"))  # and "Keep for 30 days" left it alone
    core.you_move("th_2", "spam")
    assert state(core) == ("spam", (30 * DAY, None))


def test_you_can_undo_a_move_and_get_its_timer_back():
    core = her_thread().core
    core.you_move("th_2", "day", "2027-03-05", "now")
    before = core.you_move("th_2", "trash")["undo"]
    assert state(core) == ("trash", (30 * DAY, None))
    core.you_move("th_2", **before)
    assert state(core) == ("day", (4 * DAY, "now"))
    core.you_set_timer("th_2")
    core.you_move("th_2", **core.you_move("th_2", "archive")["undo"])
    assert state(core) == ("day", None)


def test_a_thread_in_trash_that_is_set_to_go_somewhere_goes_there():
    core = her_thread().core
    core.you_move("th_2", "trash", "2027-03-02", "inbox")
    (plan,) = core.hours_pass(DAY)
    assert (state(core), plan["deleted"]) == (("inbox", None), False)


def test_one_set_to_go_to_trash_while_in_trash_stays_with_no_timer():
    """Nothing moves, so "Keep for 30 days" doesn't run. It isn't lost, and isn't emptied either."""
    core = her_thread().core
    core.you_move("th_2", "trash", "2027-03-02", "trash")
    core.hours_pass(DAY)
    assert state(core) == ("trash", None)


def test_a_login_code_goes_to_archive_and_is_never_deleted():
    walk = Walk("")
    thread = walk.mail("", "login@bank.example", "Your code is 123456")["thread"]
    assert state(walk.core, thread)[1] == (1, "archive")
    walk.core.hours_pass(1)
    walk.core.hours_pass(400 * DAY)
    assert state(walk.core, thread) == ("archive", None)


# --- once, after the move ---


def runs_of(core, monkeypatch):
    """Each time that the rules for a move ran, and where the thread was then."""
    seen, has_moved = [], core.has_moved

    def spy(thread_id, *more):
        seen.append((thread_id, core.threads[thread_id]["place"]))
        return has_moved(thread_id, *more)

    monkeypatch.setattr(core, "has_moved", spy)
    return seen


def test_it_runs_once_for_each_move_and_not_for_anything_else(monkeypatch):
    walk = her_thread()
    core = walk.core
    seen = runs_of(core, monkeypatch)
    walk.mail("", SISTER, "New")  # its first place counts
    core.you_move("th_2", "inbox")  # where it is
    core.you_label("th_2", "lb_x")
    core.you_set_timer("th_2", "2027-03-02", "now")
    walk.mail("", SISTER, "Re", references=["m1"])
    core.you_move("th_2", "desk")
    core.you_set_timer("th_2", "2027-03-02", "now")
    core.hours_pass(DAY)
    assert seen == [("th_3", "inbox"), ("th_2", "desk"), ("th_2", "now")]


def test_a_move_by_hand_says_what_the_rules_did():
    acts = on(
        MOVED,
        rule("a", LOOK, says("desk"), do("notify", phone=True)),
        rule("b", LOOK, says("trash"), do("deleteForGood"), STOP),
    )
    core = her_thread(acts).core

    def move(place, **more):
        done = core.you_move("th_2", place, **more)
        return done["notify"], done["deleted"], [a["rule"] for a in done["used"]], done["undo"]

    assert move("desk")[:3] == (True, False, ["a"])
    assert move("desk")[:3] == (False, False, [])  # it was there already
    *_, undo = move("think")
    assert move(**undo)[:3] == (True, False, ["a"])  # undoing is a move too
    assert move("trash")[:3] == (False, True, ["b"])


@pytest.mark.parametrize("trigger", [MOVED, COMES])
def test_a_rule_for_a_thread_can_ask_for_nothing_that_would_be_lost(trigger):
    """All it can do is what `change` does and what the answer says. The rest can't be saved."""
    manifests = {k: m["manifest"] for k, m in Walk("").core.modules.items()}
    can = {"labelThread", "unlabelThread", "moveThread", "setTimer", "notify", "deleteForGood"}
    for verb in ACTIONS:
        (one,) = on(trigger, rule("r", LOOK, says("now"), {"do": verb, "args": {"x": 1}}))
        refused = f"there is no {verb} when {trigger}" in problems(one, manifests, IDS)
        assert refused == (verb not in can)


def test_its_own_moves_dont_run_it_again(monkeypatch):
    back_and_forth = on(
        MOVED,
        rule("a", LOOK, says("desk"), do("moveThread", place=pick("think")), STOP),
        rule("b", LOOK, says("think"), do("moveThread", place=pick("desk")), STOP),
    )
    core = her_thread(back_and_forth).core
    seen = runs_of(core, monkeypatch)
    core.you_move("th_2", "desk")
    assert (state(core)[0], len(seen)) == ("think", 1)


def test_one_that_moves_to_trash_goes_above_keep_for_30_days():
    """Below it, the thread wasn't in trash yet when that looked, so it has no timer."""
    moves = on(MOVED, rule("a", LOOK, says("desk"), do("moveThread", place=pick("trash"))))
    core = her_thread(moves).core
    core.you_move("th_2", "desk")
    assert state(core) == ("trash", (30 * DAY, None))
    core = her_thread().core
    core.rules += moves
    core.you_move("th_2", "desk")
    assert state(core) == ("trash", None)


def test_it_sees_where_the_thread_ended_up_and_can_label_notify_or_delete():
    acts = on(
        MOVED,
        rule("a", LOOK, says("archive"), do("labelThread", label=pick("lb_x"))),
        rule("b", LOOK, says("trash"), do("deleteForGood"), STOP),
        rule("c", LOOK, says("desk"), do("notify", phone=True)),
    )
    walk = her_thread([*acts, *on(COMES, rule("t", do("moveThread", place=pick("desk"))))])
    core = walk.core
    core.you_move("th_2", "archive")
    assert core.threads["th_2"]["labels"] == {"lb_x": "a"}
    core.you_set_timer("th_2", "2027-03-02")
    (plan,) = core.hours_pass(DAY)
    assert (state(core)[0], plan["notify"]) == ("desk", True)
    core.you_move("th_2", "trash")
    assert "th_2" not in core.threads and "m1" in core.deleted
    # The same goes for mail that a rule puts straight in trash.
    core.rules.insert(0, rule("m", do("joinThread", thread=pick("new"))))
    core.rules.insert(1, rule("n", do("moveThread", place=pick("trash"))))
    assert walk.mail("", SHOP, "Hello")["deleted"] and len(core.threads) == 1
    check(walk)


@pytest.mark.parametrize("how", ["module", "rule", "handler"])
@pytest.mark.parametrize("by", ["you", "mail", "time"])
def test_if_it_breaks_the_move_stands(by, how, monkeypatch):
    archives = rule(
        "r", do("joinThread", thread=pick("th_2")), do("moveThread", place=pick("trash"))
    )
    walk = her_thread()
    core = walk.core
    if by == "time":
        core.you_set_timer("th_2", "2027-03-02", "trash")
    if how == "rule":
        for one in core.rules:
            one["steps"] = ["x"] if one["when"] == MOVED else one["steps"]
    elif how == "handler":
        real = core.run_new
        ran = []

        def broken(message, looked=()):
            draft = real(message, looked)
            if message["when"] == MOVED:
                ran.append(1)
                draft["actions"] = [{"do": "labelThread", "args": None, "rule": "x"}]
            return draft

        monkeypatch.setattr(core, "run_new", broken)
    else:
        dates = core.modules["dates"]
        core.modules["dates"] = dates | {"run": crashes}
    if by == "you":
        core.you_move("th_2", "trash")
    elif by == "time":
        core.hours_pass(DAY)
    else:
        core.rules.insert(0, archives)
        walk.mail("", SHOP, "Hello", id="m9")
        assert core.messages["m9"]["thread"] == "th_2"
    assert state(core) == ("trash", None)
    assert core.hours_pass(400 * DAY) == []  # and it stays, as nothing gave it a timer


def test_it_doesnt_run_for_a_message_that_core_stored_because_the_rules_failed(monkeypatch):
    walk = Walk("")
    seen = runs_of(walk.core, monkeypatch)
    draft = walk.draft(SHOP, "Hello", id="m1")
    draft["actions"].append({"do": "tagThread", "args": None, "rule": "bad"})
    walk.core.commit(draft)
    assert seen == [] and "m1" in walk.core.messages


# --- what both lists come to together ---


SAYS_ALL = [
    rule("j", do("joinThread", thread=pick("new"))),
    rule(
        "all",
        READ,
        run("order", message=ref("trigger.message"), issuer="ct_shop"),
        do("labelThread", label=pick("lb_x")),
        do("addMessage", type=pick("next-step"), text="Do it"),
        do("tagThread", value=ref("order.number")),
        do("summariseThread", summariser=pick("standard")),
        do("notify", phone=True),
    ),
]
TAG = ("order.number", "ct_shop/1001")


def arrives(*rules):
    """What mail comes to when a rule says everything there is about its thread."""
    walk = Walk("", yours=[*SAYS_ALL, *rules])
    row = walk.mail("", SHOP, "Order 1001", "Thank you.")
    check(walk)
    kept = row["place"], row["labels"], row["todo"], row["notify"]
    return *kept, TAG in walk.core.tags, row["summary"]


def sends(place, to, *steps):
    return on(MOVED, rule("s", LOOK, says(place), *steps, do("moveThread", place=pick(to)), STOP))


@pytest.mark.parametrize(
    ("to", "tagged"),
    [("spam", False), ("trash", True), ("desk", True)],
)
def test_what_a_place_refuses_goes_by_where_the_thread_ends_up(to, tagged):
    """It comes to the same as when a rule in the first list had moved it there."""
    labels = do("labelThread", label=pick("lb_family"))
    got = arrives(*sends("inbox", to, labels))
    if to == "desk":
        assert got == ("desk", ["family", "x"], ["Do it"], True, tagged, "standard")
        return
    assert got == (to, [], [], False, tagged, "standard")
    assert got == arrives(rule("m", do("moveThread", place=pick(to))))


@pytest.mark.parametrize(("place", "tagged"), [("spam", False), ("trash", True)])
def test_a_thread_taken_out_gains_nothing_that_was_refused(place, tagged):
    moves = rule("m", do("moveThread", place=pick(place)))
    out = sends(place, "inbox", do("labelThread", label=pick("lb_family")))
    # What the second list says itself still counts.
    assert arrives(moves, *out) == ("inbox", ["family"], [], False, tagged, "standard")


MINE = do("summariseThread", summariser=pick("text"), text="Mine")
NONE = do("summariseThread", summariser=pick("none"))


@pytest.mark.parametrize("moves", [[], sends("now", "spam")])
@pytest.mark.parametrize(
    ("says", "summary"), [([MINE], '"Mine"'), ([MINE, NONE], "none"), ([NONE, MINE], "none")]
)
def test_in_spam_too_your_own_words_stand_and_none_wins(moves, says, summary):
    to = pick("now" if moves else "spam")
    first = rule("m", do("joinThread", thread=pick("new")), do("moveThread", place=to))
    rules = [rule(f"r{n}", step) for n, step in enumerate(says)]
    row = Walk("", yours=[first, *rules, *moves]).mail("", SHOP, "Hello")
    assert (row["place"], row["summary"]) == ("spam", summary)


@pytest.mark.parametrize(("before", "after"), [(MINE, NONE), (NONE, MINE)])
def test_none_wins_from_before_or_after_sending_in_a_thread_that_ends_in_spam(before, after):
    joins = rule("j", READ, do("joinThread", thread=ref("message.wantedThread")), before)
    saved = rule("s", READ, do("moveThread", place=pick("now")), after)
    walk = her_thread([*on(PRE_SEND, joins), *on(SAVED, saved), *sends("now", "spam")])
    walk.write("th_2", "y1")
    assert state(walk.core)[0] == "spam"
    assert walk.core.messages["y1"]["summary"]["summariser"] == "none"


def test_a_tag_isnt_taken_from_another_thread_by_mail_that_ends_in_spam():
    walk = Walk("", yours=[])
    first = walk.mail("", SHOP, "Hello")["thread"]
    walk.core.tag(TAG, first, may_move=True)
    joins = rule("j", do("joinThread", thread=pick("th_backups")))
    walk.core.rules = [joins, *SAYS_ALL[1:], *sends("now", "spam")]
    walk.core.rules.insert(1, rule("m", do("moveThread", place=pick("now"))))
    walk.mail("", SHOP, "Order 1001", "Thank you.")
    assert state(walk.core, "th_backups")[0] == "spam"
    assert walk.core.tags[TAG] == first and TAG in walk.core.threads[first]["tags"]


def test_the_rules_for_a_move_see_what_the_first_list_did_even_if_it_is_then_refused():
    sees = on(
        MOVED,
        rule(
            "s",
            LOOK,
            when("thread.labels", "contains", pick("lb_x")),
            when("thread.hasOpen", "is", True),
            do("moveThread", place=pick("trash")),
        ),
    )
    assert arrives(*sees)[:3] == ("trash", [], [])


def test_when_its_time_comes_the_same_goes_for_both_lists():
    acts = rule("a", do("labelThread", label=pick("lb_x")), do("notify", phone=True))
    core = her_thread([*on(COMES, acts), *sends("now", "trash")]).core
    core.you_set_timer("th_2", "2027-03-02", "now")
    (plan,) = core.hours_pass(DAY)
    assert (state(core)[0], core.threads["th_2"]["labels"], plan["notify"]) == ("trash", {}, False)


# --- what an action acts on ---


@pytest.mark.parametrize("trigger", ["message.arrives", SAVED])
def test_above_every_join_a_rule_has_no_thread_to_act_on(trigger):
    """What it asks of a thread is skipped, and the rest counts. There is still one thread and one
    place."""
    walk = her_thread()
    core = walk.core
    early = rule(
        "early",
        do("setMessage", senderKind="person"),
        do("labelThread", label=pick("lb_x")),
        do("moveThread", place=pick("trash")),
        *later("spam", 5),
    )
    core.rules = on(trigger, early) + core.rules
    if trigger == SAVED:
        core.you_draft("th_2", "x1", type=EMAIL)
        assert core.you_send("x1")["sent"]
    else:
        walk.mail("", SISTER, "Hello", id="x1")
    message = core.messages["x1"]
    assert message["senderKind"] == "person"
    assert state(core, message["thread"]) == ("inbox", None)
    assert core.threads[message["thread"]]["labels"] == {}
    check(walk)


def test_an_action_on_another_thread_is_skipped():
    """A module can name any thread, so this can't be refused when the rule is saved."""
    other = rule(
        "r",
        do("joinThread", thread=pick("new")),
        run("findThread", message=ref("trigger.message")),
        do("moveThread", thread=ref("findThread.thread"), place=pick("trash")),
        do("labelThread", label=pick("lb_x")),
    )
    walk = her_thread()
    walk.core.rules.insert(0, other)
    row = walk.mail("", SISTER, "Re", references=["m1"])
    assert (row["place"], row["labels"], state(walk.core)[0]) == ("inbox", ["x"], "inbox")
