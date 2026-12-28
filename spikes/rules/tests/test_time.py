"""`time.comes`: a thread has at most one time, and when that comes its rules run once."""

import random
from datetime import timedelta

import pytest
from test_core import check
from test_saved import her_thread

from rulespike.build import STOP, changed, do, later, on, pick, put_off, ref, rule, run, when
from rulespike.check import problems
from rulespike.core import DAY, START
from rulespike.modules import module, needed
from rulespike.setup import IDS
from rulespike.types import MOVED
from rulespike.types import TIME as COMES
from rulespike.walks import NOTE, POWER, SHOP, SISTER, Walk, crashes, put, swap, time_comes


def place(core, thread="th_2"):
    return core.threads[thread]["place"]


def days(place, number, name="days"):
    """A rule like "Keep for 30 days", for any place."""
    return on(
        MOVED,
        rule(
            name,
            run("thread", thread=ref("trigger.thread")),
            when("thread.place", "is", pick(place)),
            when("thread.timer", "missing"),
            run("dates", from_=ref("trigger.now"), plusDays=number),
            do("setTimer", at=ref("dates.time")),
        ),
    )


def time(core, thread="th_2"):
    found = core.threads[thread]["time"]
    return found and (found["due"], found["next"])


# --- where a time comes from ---


def test_a_day_that_you_or_a_rule_chose():
    core = her_thread().core
    core.you_move("th_2", "day", "2027-03-04", "now")
    assert time(core) == (3 * DAY, "now")
    assert core.hours_pass(3 * DAY - 1) == [] and place(core) == "day"
    (plan,) = core.hours_pass(1)
    assert (place(core), time(core), plan["notify"]) == ("now", None, True)
    walk = Walk(
        "",
        yours=[
            rule(
                "b",
                run("bill", message=ref("trigger.message")),
                *put_off(ref("bill.due")),
            )
        ],
    )
    walk.mail("", POWER, "Bill", "Due 2027-03-03")
    walk.core.hours_pass(2 * DAY)
    assert place(walk.core) == "now"


@pytest.mark.parametrize("to", ["archive", "trash"])
def test_a_delay_that_a_rule_set(to):
    walk = Walk("", yours=[rule("l", *later(to, 2))])
    walk.mail("", SHOP, "Hello")
    core = walk.core
    assert time(core) == (2, to)
    core.hours_pass(1)
    assert place(core) == "inbox"
    (plan,) = core.hours_pass(1)
    # In trash it isn't deleted at once, as "Emptying" is above "Its time". Its 30 days start.
    assert (place(core), plan["notify"]) == (to, False)
    assert time(core) == ((2 + 30 * DAY, None) if to == "trash" else None)
    core.hours_pass(30 * DAY)
    assert ("th_2" in core.threads) == (to == "archive")


def test_with_emptying_below_its_time_a_delay_to_trash_deletes_at_once():
    """Core doesn't prevent it. The rule's description and the README say so."""
    walk = Walk("", yours=[rule("l", *later("trash", 2))])
    walk.core.rules.sort(key=lambda rule: rule["id"] == "emptying")
    walk.mail("", SHOP, "Hello")
    walk.core.hours_pass(2)
    assert "th_2" not in walk.core.threads


@pytest.mark.parametrize(
    ("move", "seen"),
    [
        ([], True),
        ([do("moveThread", place=pick("now"))], False),  # the move cancelled it
        (put_off(ref("dates.day")), True),
        (later("archive", 5), True),
        ([do("setTimer", at=ref("dates.day"))], False),
    ],
)
def test_the_rules_below_see_the_timer_as_it_is_now(move, seen):
    text = on(
        COMES,
        rule("a", run("dates", now=ref("trigger.now"), from_="2027-03-02", plusDays=3), *move),
        rule(
            "b",
            run("thread", thread=ref("trigger.thread")),
            when("thread.next", "exists"),
            do("labelThread", label=pick("lb_x")),
        ),
    )
    core = her_thread(text).core
    core.threads["th_2"]["time"] = {"due": DAY, "next": "archive", "by": "r"}
    core.rules = [rule for rule in core.rules if rule["id"] in ("a", "b")]
    core.hours_pass(DAY)
    assert core.threads["th_2"]["labels"] == ({"lb_x": "b"} if seen else {})


@pytest.mark.parametrize(("who", "to"), [("you", "trash"), ("rule", "trash"), ("rule", "spam")])
def test_days_in_a_place_count_from_when_it_got_there_whoever_moved_it(who, to):
    walk = Walk("", yours=[rule("r", do("moveThread", place=pick(to)))] if who == "rule" else [])
    core = walk.core
    core.hours_pass(7)
    walk.mail("", SISTER, "Hello")
    if who == "you":
        core.hours_pass(5)
        core.you_move("th_2", to)
    start = core.hours
    assert time(core) == (start + 30 * DAY, None)
    core.hours_pass(30 * DAY - 1)
    assert "th_2" in core.threads
    (plan,) = core.hours_pass(1)
    assert plan["deleted"] and "th_2" not in core.threads and not core.messages
    check(walk)


def test_any_place_can_have_a_number_of_days():
    core = her_thread(days("now", 10)).core
    core.you_move("th_2", "day", "2027-03-02", "now")
    core.hours_pass(DAY)
    assert (place(core), time(core)) == ("now", (11 * DAY, None))
    assert len(core.hours_pass(10 * DAY)) == 1
    assert (place(core), time(core)) == ("now", None)


def test_a_timer_set_in_the_same_run_goes_before_the_days_of_the_place():
    walk = Walk("", yours=[rule("l", *later("archive", 1)), *days("inbox", 10)])
    walk.mail("", SHOP, "Hello")
    assert time(walk.core) == (1, "archive")


# --- a move cancels it ---


@pytest.mark.parametrize("first", [("day", "2027-03-04"), ("trash",), ("spam",)])
def test_a_move_cancels_it(first):
    core = her_thread().core
    core.you_move("th_2", *first)
    core.you_move("th_2", "archive")
    assert time(core) is None
    assert core.hours_pass(90 * DAY) == [] and place(core) == "archive"


def test_out_of_trash_on_day_29_is_safe_and_going_back_starts_again():
    core = her_thread().core
    core.you_move("th_2", "trash")
    core.hours_pass(29 * DAY)
    core.you_move("th_2", "inbox")
    core.hours_pass(5 * DAY)
    core.you_move("th_2", "trash")
    core.hours_pass(29 * DAY)
    assert place(core) == "trash"
    core.hours_pass(DAY)
    assert "th_2" not in core.threads


def test_nothing_but_a_move_cancels_it():
    core = her_thread().core
    core.you_move("th_2", "day", "2027-03-04", "now")
    core.you_save("th_2", "n1", type=NOTE)
    core.you_label("th_2", "lb_x")
    core.you_move("th_2", "day")  # where it is already
    assert time(core) == (3 * DAY, "now")
    core.you_move("th_2", "trash")
    core.hours_pass(DAY)
    core.you_move("th_2", "trash")
    assert time(core) == (30 * DAY, None)


def test_if_you_move_it_while_its_rules_run_your_move_stands():
    core = her_thread().core
    core.you_move("th_2", "trash")
    core.hours = 30 * DAY
    drafts = [core.prepare_time("th_2") for _ in range(2)]
    core.you_move("th_2", "inbox")
    assert core.commit(drafts[0]) is None and place(core) == "inbox"
    core.you_delete("th_2")
    assert core.commit(drafts[1]) is None


# --- once, and in order ---


def test_after_an_outage_everything_that_is_due_runs_once_in_order():
    core = Walk("").core
    threads = [core.new_thread("inbox") for _ in range(4)]
    for thread, day in zip(threads, ("04", "02", "10", "03"), strict=True):
        core.you_move(thread, "day", f"2027-03-{day}", "now")
    plans = core.hours_pass(3 * DAY)
    assert [plan["thread"] for plan in plans] == [threads[n] for n in (1, 3, 0)]
    assert [place(core, thread) for thread in threads] == ["now", "now", "day", "now"]
    assert core.hours_pass(DAY) == []


@pytest.mark.parametrize("off", ["emptying", "its-time"])
def test_with_the_rule_off_nothing_moves_and_it_doesnt_come_again(off):
    core = her_thread(off=[off]).core
    where = "trash" if off == "emptying" else "day"
    core.you_move("th_2", where, "2027-03-04", None if off == "emptying" else "now")
    assert len(core.hours_pass(30 * DAY)) == 1
    assert (place(core), time(core)) == (where, None)
    assert core.hours_pass(90 * DAY) == []
    assert core.messages.keys() == {"m1"}


def test_a_day_that_came_and_moved_nothing_breaks_no_rule_that_sets_one():
    text = [
        rule(
            "b",
            run("bill", message=ref("trigger.message")),
            *put_off(ref("bill.due")),
            do("labelThread", label=pick("lb_x")),
        )
    ]
    walk = Walk("", yours=text, off=["its-time"])
    first = walk.mail("", POWER, "Bill", "Due 2027-03-03")
    walk.core.hours_pass(2 * DAY)
    row = walk.mail("", POWER, "Bill", "Due 2027-03-09", day=2, references=[first["message"]])
    assert (row["place"], row["labels"], row["log"]) == ("day", ["x"], [])


# --- something breaks ---


BAD = [
    rule(
        "bad",
        run("holiday", now=ref("trigger.now")),
        when("holiday.name", "missing"),
        do("labelThread", label=pick("lb_x")),
    )
]


def holiday(args, answers):
    return {"result": {}}


HOLIDAY = module(holiday, {"name": "text"}, {"now": needed("time")}, plugin=True)


@pytest.mark.parametrize("how", ["module", "off", "rule"])
@pytest.mark.parametrize("where", ["trash", "day"])
def test_if_anything_failed_nothing_is_deleted_and_it_is_tried_again(how, where):
    """A rule that would have kept the thread may be the one that failed."""
    core = her_thread(on(COMES, *BAD) if how != "rule" else [], replace=[dict(HOLIDAY)]).core
    if how == "rule":
        core.rules.insert(0, {"id": "r", "when": COMES, "name": "R", "steps": ["x"]})
    if how == "module":
        core.modules["holiday"] |= {"run": crashes}
    if how == "off":
        core.off = {"holiday"}
    core.you_move("th_2", where, "2027-03-31", "now" if where == "day" else None)
    due = time(core)
    (plan,) = core.hours_pass(30 * DAY)
    if where == "day":  # what other rules asked for still counts, and so it has moved
        assert (place(core), time(core), plan["notify"]) == ("now", None, True)
        assert core.hours_pass(1) == []
        return
    assert (place(core), time(core), plan["deleted"]) == ("trash", due, False)
    assert len(core.hours_pass(1)) == 1
    core.rules = [rule for rule in core.rules if rule["id"] not in ("r", "bad")]
    core.hours_pass(1)
    assert "th_2" not in core.threads


def test_while_it_is_tried_again_the_phone_is_quiet():
    core = her_thread(
        on(COMES, *BAD, rule("n", do("notify", phone=True))), replace=[dict(HOLIDAY)]
    ).core
    core.modules["holiday"] |= {"run": crashes}
    core.you_move("th_2", "now", "2027-03-02")
    assert [plan["notify"] for plan in core.hours_pass(DAY)] == [False]
    core.rules = [rule for rule in core.rules if rule["id"] != "bad"]
    assert [plan["notify"] for plan in core.hours_pass(1)] == [True]


def test_a_rule_that_names_a_deleted_label_is_no_reason_to_try_again():
    text = on(
        COMES,
        rule(
            "g",
            run("thread", thread=ref("trigger.thread")),
            when("thread.labels", "contains", pick("lb_gone")),
            STOP,
        ),
        rule("p", do("labelThread", label=pick("lb_gone"))),
    )
    core = her_thread(text, off=["emptying"]).core
    core.you_move("th_2", "trash")
    core.hours_pass(30 * DAY)
    assert time(core) is None


def test_if_the_handler_breaks_it_is_tried_again(monkeypatch):
    core = her_thread().core
    core.you_move("th_2", "day", "2027-03-02", "now")
    with monkeypatch.context() as patch:
        patch.setattr("rulespike.core.run_rules", crashes)
        core.hours_pass(DAY)
        assert (place(core), time(core)) == ("day", (DAY, "now"))
    core.hours_pass(1)
    assert place(core) == "now"


def test_actions_that_make_no_sense_are_tried_again():
    core = her_thread().core
    core.you_move("th_2", "trash")
    core.hours = 30 * DAY
    draft = core.prepare_time("th_2")
    draft["actions"].append({"do": "labelThread", "args": None, "rule": "x"})
    core.commit(draft)
    assert (place(core), time(core)) == ("trash", (30 * DAY, None))


# --- the number of days is in a rule ---


def test_a_changed_number_is_for_threads_that_move_from_then_on():
    """There is no setting, so nothing goes over the threads that are there already."""
    core = her_thread().core
    core.you_move("th_2", "trash")
    other = core.new_thread("inbox")
    keep = next(rule for rule in core.rules if rule["id"] == "keep-30")
    keep["steps"] = changed(keep["steps"], 30, 10)
    core.you_move(other, "trash")
    assert (time(core), time(core, other)) == ((30 * DAY, None), (10 * DAY, None))


# --- rules of your own ---


KEEP = on(
    COMES,
    rule(
        "keep",
        run("thread", thread=ref("trigger.thread")),
        when("thread.labels", "contains", pick("lb_family")),
        STOP,
    ),
)


def test_a_rule_of_yours_keeps_one_label_out_of_emptying():
    core = her_thread(KEEP).core
    other = core.new_thread("inbox")
    core.you_move(other, "trash")
    core.you_label("th_2", "lb_family")
    core.you_move("th_2", "trash")
    core.hours_pass(30 * DAY)
    assert "th_2" in core.threads and other not in core.threads
    assert core.hours_pass(90 * DAY) == []


@pytest.mark.parametrize("stops", [True, False])
def test_a_rule_can_give_it_another_time_and_needs_a_stop(stops):
    """Or "Its time", below it, sees the new `next` and goes there at once."""
    text = on(
        COMES,
        rule(
            "a",
            run("thread", thread=ref("trigger.thread")),
            when("thread.next", "missing"),
            when("thread.place", "is", pick("inbox")),
            *later("archive", 5),
            *([STOP] if stops else []),
        ),
    )
    core = her_thread(text).core
    core.you_set_timer("th_2", "2027-03-02")
    core.hours_pass(DAY)
    assert (place(core), time(core)) == ("inbox" if stops else "archive", (DAY + 5, "archive"))
    core.hours_pass(5)
    assert place(core) == "archive"


def test_it_can_move_a_thread_you_can_see_anywhere():
    core = her_thread(
        on(COMES, rule("a", do("moveThread", place=pick("trash")))), off=["emptying"]
    ).core
    core.you_move("th_2", "now", "2027-03-02")
    core.hours_pass(DAY)
    assert (place(core), time(core)) == ("trash", (31 * DAY, None))


def test_a_rule_sees_the_labels_that_rules_above_it_put_on_or_took_off():
    text = on(
        COMES,
        rule("a", do("labelThread", label=pick("lb_x")), do("unlabelThread", label=pick("lb_y"))),
        rule(
            "b",
            run("thread", thread=ref("trigger.thread")),
            when("thread.labels", "contains", pick("lb_x")),
            when("thread.labels", "containsNot", pick("lb_y")),
            do("moveThread", place=pick("inbox")),
        ),
    )
    core = her_thread(text).core
    core.threads["th_2"]["labels"]["lb_y"] = "r"
    core.you_move("th_2", "day", "2027-03-02", "now")
    core.hours_pass(DAY)
    assert (place(core), core.threads["th_2"]["labels"]) == ("inbox", {"lb_x": "a"})


def test_only_the_thread_that_the_time_is_for_is_touched():
    core = her_thread(
        on(
            COMES,
            rule(
                "a",
                do("joinThread", thread=pick("th_backups")),
                do("labelThread", label=pick("lb_x")),
            ),
        )
    ).core
    core.you_move("th_2", "day", "2027-03-02", "now")
    core.hours_pass(DAY)
    assert core.threads["th_2"]["labels"] == {"lb_x": "a"}
    assert core.threads["th_backups"]["labels"] == {}


@pytest.mark.parametrize("seed", range(80))
def test_with_emptying_first_only_what_was_30_days_in_trash_or_spam_is_deleted(seed):
    rng = random.Random(seed)
    walk = Walk("")
    core = walk.core
    core.rules = [rule for rule in core.rules + KEEP if rng.random() < 0.9]
    rng.shuffle(core.rules)
    core.rules.sort(key=lambda rule: rule["id"] != "emptying")
    if fails := rng.choice([None, None, "thread", "contacts"]):
        core.modules[fails] = swap(fails, crashes)
    for _ in range(40):
        if rng.random() < 0.4:
            walk.mail("", rng.choice([SHOP, SISTER, POWER]), "Order 1001", "Due 2027-05-01.")
        if core.threads and rng.random() < 0.6:
            thread = rng.choice(list(core.threads))
            day = (
                (START + timedelta(days=core.hours // DAY + rng.randint(1, 20))).date().isoformat()
            )
            put(core, thread, rng.choice(["trash", "spam", "day", "now", "archive"]), day)
        before = {k: (t["place"], t["since"]) for k, t in core.threads.items()}
        plans = core.hours_pass(rng.choice([1, 24, 200, 720]))
        assert len({plan["thread"] for plan in plans}) == len(plans)
        for gone in set(before) - set(core.threads):
            where, since = before[gone]
            assert where in ("trash", "spam") and core.hours - since >= 30 * DAY
            assert fails != "thread"
        for thread in core.threads.values():
            assert fails or not thread["time"] or thread["time"]["due"] > core.hours
        check(walk)


def test_what_its_rules_can_use():
    manifests = {k: m["manifest"] for k, m in Walk("").core.modules.items()}

    def wrong(steps):
        (one,) = on(COMES, rule("r", *steps))
        return " ".join(problems(one, manifests, IDS))

    assert (
        wrong(
            [
                run("thread", thread=ref("trigger.thread")),
                when("thread.labels", "contains", pick("lb_x")),
                STOP,
            ]
        )
        == ""
    )
    for name in ("message", "findThread", "email", "bill", "order"):
        assert f"{name} needs message" in wrong([run(name), STOP])
        steps = [run(name, "m", message=ref("trigger.message")), STOP]
        assert "no trigger.message when time.comes" in wrong(steps)
    start = [run("thread", thread=ref("trigger.thread")), when("thread.place", "is", pick("now"))]
    good = (
        [do("labelThread", label=pick("lb_x"))],
        [do("unlabelThread", label=pick("lb_x"))],
        [do("moveThread", place=pick("desk"))],
    )
    good += (
        [*later("trash", 1)],
        [do("notify", phone=True)],
        [do("deleteForGood")],
    )
    assert [wrong(start + action) for action in good] == [""] * len(good)
    for action in (
        [do("joinThread", thread=pick("new"))],
        [do("addMessage", type=pick("note"), text="x")],
        [do("setMessage", read=True)],
    ):
        assert "when time.comes" in wrong(start + action)


def test_the_walk_through():
    walk = time_comes()
    assert [(row["place"], row["notify"]) for row in walk.rows[1:]] == [
        ("day", False),
        ("now", True),
        ("trash", False),
        ("", False),
    ]
    assert walk.rows[-1]["deleted"]
    check(walk)
