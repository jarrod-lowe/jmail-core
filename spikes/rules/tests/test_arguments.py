"""A module gets only its arguments. The trigger gives the first ones, and a `run` the rest."""

import pytest
from test_core import check
from test_saved import STRANGER, her_thread

from rulespike.build import READ, do, on, pick, put_off, ref, rule, run, when, without
from rulespike.check import FOR_A_THREAD, problems
from rulespike.exchange import PARTS
from rulespike.modules import BUILT_IN, module, needed, parts
from rulespike.setup import IDS, load, new_core
from rulespike.types import ARRIVES, MOVED, PRE_SEND, SAVED, TIME, TRIGGERS
from rulespike.walks import EMAIL, SHOP, SISTER, Walk, crashes, swap

THREAD = parts("thread", "place", "labels")
KINDS = {
    "generic": {"with": "text"},
    "now": {"now": needed("time")},
    "message": {"message": parts("message", "subject")},
    "thread": {"thread": THREAD},
    "both": {"message": parts("message", "subject"), "thread": THREAD},
}
GIVEN = {
    "with": "x",
    "now": ref("trigger.now"),
    "message": ref("trigger.message"),
    "thread": pick("th_2"),
}
GOT = {
    "with": "x",
    "now": "2027-03-01T07:00",
    "message": {"subject": "Hello"},
    "thread": {"place": {"id": "now"}, "labels": []},
}
JOIN = [rule("j", do("joinThread", thread=pick("th_2")))]
IN_LABEL = [
    rule(
        "look",
        run("findThread", message=ref("trigger.message")),
        run("thread", thread=ref("findThread.thread")),
        when("thread.labels", "contains", pick("lb_x")),
        when("thread.place", "is", pick("archive")),
        do("joinThread", thread=pick("new")),
        do("moveThread", place=pick("now")),
    )
]


def spy(wants, values=None, says=None):
    """A plugin that keeps all that it was sent."""
    sent = []

    def mine(args, answers):
        sent.append(args)
        return {"result": says(args) if says else {"said": "yes"}}

    return sent, module(mine, values or {"said": "text"}, wants, plugin=True)


def mine(wants, **given):
    """A rule that runs it, with these arguments or the usual ones."""
    args = {name: (GIVEN | given)[name] for name in wants}
    return rule(
        "r",
        run("mine", **args),
        when("mine.said", "is", "yes"),
        do("labelThread", label=pick("lb_x")),
    )


def core_with(rules, plugin, trigger=ARRIVES):
    walk = her_thread(replace=[plugin])
    walk.core.you_move("th_2", "now")
    walk.core.threads["th_2"]["labels"] = {}
    walk.core.rules = on(trigger, *rules)
    return walk


def happens(walk, trigger=ARRIVES):
    core = walk.core
    if trigger == ARRIVES:
        walk.mail("", SISTER, "Hello", id="x1")
    elif trigger == TIME:
        core.you_set_timer("th_2", "2027-03-02")
        core.hours_pass(24)
    elif trigger == MOVED:
        core.threads["th_2"]["place"] = "archive"
        core.you_move("th_2", "now")
    else:
        core.you_draft("th_2", "x1", type=EMAIL, subject="Hello")
        assert core.you_send("x1")["sent"]
    check(walk)


def wrong(core, one):
    known = IDS | {"thread": (*IDS["thread"], "th_2")}
    return problems(one, {k: m["manifest"] for k, m in core.modules.items()}, known)


# --- what it is sent ---


@pytest.mark.parametrize("when", TRIGGERS)
@pytest.mark.parametrize("kind", KINDS)
def test_each_kind_can_be_saved_and_run_wherever_there_is_what_it_wants(kind, when):
    wants = KINDS[kind]
    sent, plugin = spy(wants)
    walk = core_with([*([] if when in FOR_A_THREAD else JOIN), mine(wants)], plugin, when)
    found = wrong(walk.core, walk.core.rules[-1])
    if when in FOR_A_THREAD and "message" in wants:
        assert found == [f"there is no trigger.message when {when}"]
        return
    assert found == []
    happens(walk, when)
    # It is sent its arguments, cut to the parts it wants, and nothing else.
    now = {"now": walk.core.now} if "now" in wants else {}
    assert sent == [{name: GOT[name] for name in wants} | now]
    assert walk.core.threads["th_2"]["labels"] == {"lb_x": "r"}


@pytest.mark.parametrize("when", TRIGGERS)
def test_the_thread_of_the_message_is_as_the_rules_above_have_left_it(when):
    wants = {"thread": parts("thread", *PARTS["thread"])}
    sent, plugin = spy(wants)
    moves = [
        rule("m", do("moveThread", place=pick("inbox")), do("labelThread", label=pick("lb_y")))
    ]
    if when in FOR_A_THREAD:
        text = [*moves, mine(wants, thread=ref("trigger.thread"))]
    else:
        text = [*JOIN, *moves, rule("r", READ, run("mine", thread=ref("message.thread")))]
    happens(core_with(text, plugin, when), when)
    ours = {"id": "th_2", "isNew": False, "place": {"id": "inbox"}, "labels": [{"id": "lb_y"}]}
    ours |= {"hasUnread": True, "hasOpen": False}  # your sister's first one
    assert sent == [{"thread": ours}]


def test_and_any_other_is_as_it_is_stored():
    wants = {"thread": parts("thread", "id", "isNew", "place", "labels")}
    sent, plugin = spy(wants)
    text = [
        *JOIN,
        rule("m", do("moveThread", place=pick("inbox")), do("labelThread", label=pick("lb_y"))),
    ]
    walk = core_with([*text, mine(wants, thread=pick("th_backups"))], plugin)
    happens(walk)
    stored = {"id": "th_backups", "isNew": False, "place": {"id": "archive"}, "labels": []}
    assert sent == [{"thread": stored}]


# --- from one module to the next ---


def test_a_rule_looks_at_the_thread_a_message_leads_to_before_it_joins_and_acts_on_that():
    """The chain: the message, then its thread, then what that thread is."""
    for label, place, alone in (
        ("lb_x", "archive", True),
        ("lb_y", "archive", False),
        ("lb_x", "desk", False),
    ):
        walk = her_thread(IN_LABEL)
        assert wrong(walk.core, IN_LABEL[0]) == []
        walk.core.you_move("th_2", place)
        walk.core.threads["th_2"]["labels"] = {label: "you"}
        before = {**walk.core.threads["th_2"]}
        row = walk.mail("", STRANGER, "Re", references=["m1"])
        assert (row["thread"] != "th_2") == alone
        if alone:  # it looked, and changed nothing there
            assert walk.core.threads["th_2"] == before
            assert row["place"] == "now"


def test_a_plugin_that_wants_a_message_can_give_the_thread_that_another_wants():
    text = [
        rule(
            "r",
            run("order", message=ref("trigger.message"), issuer="ct_shop"),
            run("thread", "before", thread=ref("order.thread")),
            when("before.place", "is", pick("archive")),
            do("joinThread", thread=ref("order.thread")),
            do("labelThread", label=pick("lb_y")),
        )
    ]
    walk = Walk("")
    first = walk.mail("", SHOP, "Order 1001", "Thank you.")
    walk.core.rules = text + walk.core.rules
    assert walk.mail("", SHOP, "Order 1001")["labels"] == ["shopping"]
    walk.core.you_move(first["thread"], "archive")
    row = walk.mail("", SHOP, "Order 1001")
    assert (row["thread"], row["labels"]) == (first["thread"], ["shopping", "y"])


def test_an_action_never_touches_another_thread_that_was_looked_at():
    look = [
        rule(
            "r",
            run("thread", thread=pick("th_backups")),
            when("thread.place", "is", pick("archive")),
            do("labelThread", label=pick("lb_x")),
            do("moveThread", place=pick("desk")),
        )
    ]
    for trigger in TRIGGERS:
        walk = core_with([*([] if trigger == TIME else JOIN), *look], spy({})[1], trigger)
        before = {**walk.core.threads["th_backups"]}
        happens(walk, trigger)
        assert walk.core.threads["th_backups"] == before
        assert walk.core.threads["th_2"]["labels"] == {"lb_x": "r"}


# --- an argument that is missing ---


@pytest.mark.parametrize("name", ["message.wantedThread", "message.thread"])
def test_without_a_value_for_what_it_needs_it_isnt_called_and_hasnt_failed(name):
    sent, plugin = spy({"thread": THREAD, "with": "text"})
    text = [
        rule(
            "r",
            READ,
            run("mine", thread=ref(name), with_="x"),
            when("mine.said", "missing"),
            do("holdMessage", text="No"),
        )
    ]
    core = core_with(text, plugin, PRE_SEND).core
    core.you_draft(None, "x1", type=EMAIL)
    # A module that failed would hold nothing.
    assert not core.you_send("x1")["sent"]
    assert (sent, core.log) == ([], [])
    assert "mine" not in [name for _, name in core.runs]


def test_what_it_doesnt_need_is_left_out():
    sent, plugin = spy({"with": "text", "now": needed("time")})
    text = [
        rule(
            "r",
            run("contacts", email="x@y.example"),
            run("mine", with_=ref("contacts.id"), now=ref("trigger.now")),
        )
    ]
    happens(core_with(text, plugin))
    assert sent == [{"now": "2027-03-01T07:00"}]


# --- the threads it can look at ---


def look(number, label):
    return [
        run("thread", f"a{number}", thread=pick(f"th_{number}")),
        when(f"a{number}.isNew", "is", False),
        do("labelThread", label=pick(label)),
    ]


NEW = [rule("n", do("joinThread", thread=pick("new")))]


def looks(*numbers, own=(), join=NEW):
    """A message that looks at some threads, and what it came to. `th_2` to `th_5` are there."""
    labels = ("lb_x", "lb_y", "lb_family", "lb_builds")
    looking = [rule(f"r{n}", *look(n, k)) for n, k in zip(numbers, labels, strict=False)]
    walk = core_with([*join, *looking, *own], spy({})[1])
    for _ in range(3):
        walk.core.new_thread("now")
    row = walk.mail("", SISTER, "Hello", id="x1")
    check(walk)
    return row


def test_a_message_can_look_at_two_threads_besides_its_own():
    assert looks(3, 4)["labels"] == ["x", "y"]
    third = looks(3, 4, 5)
    assert third["labels"] == ["x", "y"]
    assert "more than 2 threads" in third["log"][0]
    # Again is no more, and neither is its own or a new one.
    assert looks(3, 4, 3)["labels"] == ["family", "x", "y"]
    assert looks(3, 2, 4, join=JOIN)["labels"] == ["family", "x", "y"]
    assert looks(3, 4, 2, join=JOIN)["log"] == []


def test_its_own_can_be_looked_at_even_after_that_failed():
    """Or "No place yet" would take it for a new one, and move it to the inbox."""
    own = [rule("j", do("joinThread", thread=pick("th_5")))]
    row = looks(3, 4, 5, own=own, join=())
    assert (row["thread"], row["place"], len(row["log"])) == ("th_5", "now", 1)


def test_one_whose_tags_a_module_read_counts_too():
    walk = Walk("", yours=load("yours"))
    walk.mail("", SHOP, "Order 1001", "Thank you.")
    walk.core.new_thread("now")
    walk.core.new_thread("now")
    walk.core.rules = [rule("r", *look(3, "lb_x"), *look(4, "lb_y")), *walk.core.rules]
    assert "order: TooMany" in walk.mail("", SHOP, "Order 1001", "Is on its way.")["log"][0]


# --- a thread that changes ---


@pytest.mark.parametrize(
    ("change", "place", "reruns"),
    [
        (lambda core: core.you_move("th_2", "desk"), "desk", 1),
        (lambda core: core.threads["th_2"]["labels"].clear(), "inbox", 1),
        (lambda core: core.you_delete("th_2"), "inbox", 1),
        (lambda core: core.you_move("th_backups", "desk"), "now", 0),
    ],
)
def test_a_thread_that_was_only_looked_at_is_checked_at_the_commit(change, place, reruns):
    walk = her_thread(IN_LABEL, off=["back-again", "answers"])
    walk.core.you_move("th_2", "archive")
    walk.core.threads["th_2"]["labels"] = {"lb_x": "you"}
    draft = walk.draft(STRANGER, "Re", references=["m1"])
    change(walk.core)
    row = walk.commit("", draft)
    expected = "archive" if row["thread"] == "th_2" and place == "inbox" else place
    assert (row["place"], row["reruns"]) == (expected, reruns)


@pytest.mark.parametrize(
    ("between", "wants", "times"),
    [
        ([do("moveThread", place=pick("inbox"))], parts("thread", "place"), 2),
        (
            [do("moveThread", place=pick("inbox"))],
            parts("thread", "labels"),
            1,
        ),  # not what it wants
        ([do("labelThread", label=pick("lb_y"))], parts("thread", "labels"), 2),
        ([do("notify", phone=False)], THREAD, 1),
    ],
)
def test_a_result_is_used_again_unless_a_part_that_it_wants_has_changed(between, wants, times):
    sent, plugin = spy({"thread": wants})
    mine = run("mine", thread=pick("th_2"))
    text = [*JOIN, rule("a", mine), rule("b", *between), rule("c", mine)]
    happens(core_with(text, plugin))
    assert len(sent) == times


def test_now_is_when_the_rules_ran_and_a_commit_an_hour_later_runs_none_again():
    sent, plugin = spy(KINDS["now"])
    walk = core_with([*JOIN, mine(KINDS["now"])], plugin)
    draft = walk.draft(SISTER, "Hello", id="x1")
    walk.core.hours_pass(1)
    assert walk.core.commit(draft)["reruns"] == 0
    assert sent == [{"now": "2027-03-01T07:00"}]


# --- what it can give back ---


def test_it_can_give_a_place_or_thread_that_it_was_sent_and_no_other():
    values = {"where": "place", "found": "thread"}
    for says, ok in (
        (lambda args: {"where": args["thread"]["place"]}, True),
        (lambda args: {"found": {"id": args["thread"]["id"]}}, True),
        (lambda args: {"where": {"id": "spam"}}, False),
        (lambda args: {"found": {"id": "th_backups"}}, False),
    ):
        _, plugin = spy({"thread": parts("thread", "id", "place")}, values, says)
        walk = core_with([*JOIN, rule("r", run("mine", thread=pick("th_2")))], plugin)
        happens(walk)
        assert ("Refused" in str(walk.core.log)) != ok
    # One that didn't ask for the ID wasn't given the thread.
    _, plugin = spy({"thread": THREAD}, values, lambda _: {"found": {"id": "th_2"}})
    walk = core_with([*JOIN, rule("r", run("mine", thread=pick("th_2")))], plugin)
    happens(walk)
    assert "never given" in walk.core.log[0]


def test_core_gives_no_message_but_the_one_the_rules_are_for():
    """`check` refuses this rule. Core doesn't rely on that."""
    sent, plugin = spy(KINDS["message"])
    walk = core_with([rule("r", run("mine", message=pick("m1")))], plugin)
    happens(walk)
    assert sent == [] and "Refused" in walk.core.log[0]


# --- days are counted from now ---


DUE = [
    rule(
        "bill",
        run("bill", message=ref("trigger.message")),
        run("dates", now=ref("trigger.now"), from_=ref("bill.due"), daysBefore=3),
        when("dates.day", "exists"),
        *put_off(ref("dates.day")),
    )
]


@pytest.mark.parametrize("rules", [DUE, without(DUE, when("dates.day", "exists"))])
def test_a_rule_run_on_an_old_message_uses_no_day_that_has_gone_by(rules):
    """When the mail arrived makes no difference. Without the `if`, it is moved to `day` with no
    timer, and nothing brings it back."""
    for due, place in (("2027-04-20", "inbox"), ("2027-05-20", "day")):
        walk = Walk("", yours=rules)
        walk.core.hours_pass(60 * 24)  # 30 April
        row = walk.mail("", SHOP, "Bill", f"Amount due. Due {due}")
        assert walk.core.messages["m1"]["message"]["arrived"] == "2027-03-01"
        careful = when("dates.day", "exists") in rules[0]["steps"]
        assert row["place"] == (place if careful else "day")
        assert bool(row["day"]) == (place == "day")


def test_dates_can_be_used_when_a_time_comes_and_to_wait_for_another_day():
    text = on(
        TIME,
        rule(
            "wait",
            run("thread", thread=ref("trigger.thread")),
            when("thread.place", "is", pick("archive")),
            run("dates", now=ref("trigger.now"), from_=ref("trigger.now"), plusDays=7),
            *put_off(ref("dates.day")),
        ),
    )
    core = her_thread(text).core
    assert wrong(core, text[0]) == []
    core.you_move("th_2", "archive", "2027-03-02")
    core.hours_pass(24)
    thread = core.threads["th_2"]
    assert (thread["place"], thread["time"]["due"]) == ("day", 8 * 24)
    core.hours_pass(7 * 24)
    assert thread["place"] == "now"


def test_a_date_that_isnt_one_is_skipped_and_what_else_the_rule_asked_for_counts():
    text = [rule("r", *put_off(3), do("labelThread", label=pick("lb_x")))]
    row = Walk("", yours=text).mail("", SHOP, "Hello")
    assert (row["place"], row["day"], row["labels"]) == ("day", None, ["x"])


# --- the parts ---


@pytest.mark.parametrize(
    ("kind", "part"),
    [
        ("message", "id"),
        ("message", "suspect"),
        ("thread", "tags"),
        ("text", "x"),
        ("thread", "to"),
    ],
)
def test_a_plugin_that_wants_a_part_there_isnt_is_refused(kind, part):
    with pytest.raises(ValueError, match="reads what can't be read"):
        new_core().register(spy({"it": parts(kind, part)})[1])


def test_the_built_in_modules_say_what_they_want():
    """They are sent only that too, so what they say is true."""
    wants = {m["manifest"]["name"]: m["manifest"]["args"] for m in BUILT_IN}
    assert set(wants["thread"]["thread"]["reads"]) == set(PARTS["thread"]) - {"id"}
    assert [k for k, args in wants.items() if "message" in args] == [
        "message",
        "email",
        "findThread",
    ]
    assert all("reads" not in m["manifest"] for m in BUILT_IN)


@pytest.mark.parametrize("trigger", [PRE_SEND, SAVED])
def test_for_what_you_write_find_thread_gives_a_new_one(trigger):
    rules = on(
        trigger,
        rule(
            "r",
            run("findThread", message=ref("trigger.message")),
            run("thread", thread=ref("findThread.thread")),
            when("thread.isNew", "is", True),
            do("notify", phone=False),
        ),
    )
    walk = her_thread(rules)
    assert wrong(walk.core, rules[0]) == []
    walk.core.you_draft("th_2", "x1", type=EMAIL, references=["m1"])
    walk.core.you_send("x1")
    assert walk.core.messages["x1"]["thread"] == "th_2"
    assert "r" in walk.core.messages["x1"]["rules"] and walk.core.log == []


def test_with_join_off_mail_that_a_rule_archived_notifies_too():
    """Known and accepted: until it is in a thread there is none to look at."""
    text = [rule("a", do("moveThread", place=pick("archive")))]
    for off, notify in (([], False), (["join", "replies-to-you"], True)):
        assert Walk("", yours=text, off=off).mail("", SHOP, "Hello")["notify"] == notify


@pytest.mark.parametrize("name", ["contacts", "message"])
def test_spam_is_scored_unless_the_sender_is_somebody_you_know(name):
    text = "winner, act now, free money"
    rule = [rule for rule in load("starting") if rule["id"] == "spam-check"]
    for setup, sender, verified, place in (
        ({}, STRANGER, True, "spam"),
        ({}, SISTER, True, "inbox"),
        ({}, SISTER, False, "spam"),
        # Core's own read of its table. If that fails, so most likely does the commit.
        (
            {"replace": [swap(name, crashes)]},
            SISTER,
            True,
            "spam" if name == "contacts" else "inbox",
        ),
    ):
        walk = Walk("", yours=[], **setup)
        assert rule[0] in walk.core.rules
        assert walk.mail("", sender, "Hi", text, verified=verified)["place"] == place
