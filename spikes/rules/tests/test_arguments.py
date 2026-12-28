"""A module gets only its arguments. The trigger gives the first ones, and a `run` the rest."""

import pytest
from test_core import check
from test_saved import STRANGER, her_thread

from rulespike.check import problems
from rulespike.exchange import PARTS
from rulespike.modules import BUILT_IN, module, needed, parts
from rulespike.notation import parse
from rulespike.setup import IDS, load, new_core
from rulespike.types import ARRIVES, PRE_SEND, SAVED, TIME, TRIGGERS
from rulespike.walks import EMAIL, SHOP, SISTER, Walk, crashes, swap

THREAD = parts("thread", "place", "labels")
KINDS = {
    "generic": {"with": "text"},
    "today": {"today": needed("date")},
    "message": {"message": parts("message", "subject")},
    "thread": {"thread": THREAD},
    "both": {"message": parts("message", "subject"), "thread": THREAD},
}
GIVEN = {
    "with": '"x"',
    "today": "trigger.today",
    "message": "trigger.message",
    "thread": "th_2",
}
GOT = {
    "with": "x",
    "today": "2027-03-01",
    "message": {"subject": "Hello"},
    "thread": {"place": {"id": "now"}, "labels": []},
}
JOIN = 'rule j "J"\n joinThread thread=th_2\n'
IN_LABEL = """
rule look "Look"
  run findThread message=trigger.message
  run thread thread=findThread.thread
  if thread.labels contains lb_x
  if thread.place is archive
"""


def spy(wants, values=None, says=None):
    """A plugin that keeps all that it was sent."""
    sent = []

    def mine(args, answers):
        sent.append(args)
        return {"result": says(args) if says else {"said": "yes"}}

    return sent, module(mine, values or {"said": "text"}, wants, plugin=True)


def mine(wants, **given):
    """A rule that runs it, with these arguments or the usual ones."""
    args = " ".join(f"{name}={(GIVEN | given)[name]}" for name in wants)
    return f'rule r "R"\n run mine {args}\n if mine.said is "yes"\n labelThread label=lb_x\n'


def core_with(text, plugin, when=ARRIVES):
    walk = her_thread(replace=[plugin])
    walk.core.you_move("th_2", "now")
    walk.core.threads["th_2"]["labels"] = {}
    walk.core.rules = parse(f"when {when}\n{text}")
    return walk


def happens(walk, when=ARRIVES):
    core = walk.core
    if when == ARRIVES:
        walk.mail("", SISTER, "Hello", id="x1")
    elif when == TIME:
        core.set_days("now", 1)
        core.hours_pass(24)
    else:
        core.you_draft("th_2", "x1", type=EMAIL, subject="Hello")
        assert core.you_send("x1")["sent"]
    check(walk)


def wrong(core, rule):
    known = IDS | {"thread": (*IDS["thread"], "th_2")}
    return problems(rule, {k: m["manifest"] for k, m in core.modules.items()}, known)


# --- what it is sent ---


@pytest.mark.parametrize("when", TRIGGERS)
@pytest.mark.parametrize("kind", KINDS)
def test_each_kind_can_be_saved_and_run_wherever_there_is_what_it_wants(kind, when):
    wants = KINDS[kind]
    sent, plugin = spy(wants)
    walk = core_with(("" if when == TIME else JOIN) + mine(wants), plugin, when)
    found = wrong(walk.core, walk.core.rules[-1])
    if when == TIME and "message" in wants:
        assert found == ["there is no trigger.message when time.comes"]
        return
    assert found == []
    happens(walk, when)
    # It is sent its arguments, cut to the parts it wants, and nothing else.
    today = {"today": walk.core.today} if "today" in wants else {}
    assert sent == [{name: GOT[name] for name in wants} | today]
    assert walk.core.threads["th_2"]["labels"] == {"lb_x": "r"}


@pytest.mark.parametrize("when", TRIGGERS)
def test_the_thread_of_the_message_is_as_the_rules_above_have_left_it(when):
    wants = {"thread": parts("thread", *PARTS["thread"])}
    sent, plugin = spy(wants)
    moves = 'rule m "M"\n moveThread place=inbox\n labelThread label=lb_y\n'
    if when == TIME:
        text = moves + mine(wants, thread="trigger.thread")
    else:
        run = 'rule r "R"\n run message message=trigger.message\n run mine thread=message.thread'
        text = JOIN + moves + run
    happens(core_with(text, plugin, when), when)
    ours = {"id": "th_2", "isNew": False, "place": {"id": "inbox"}, "labels": [{"id": "lb_y"}]}
    assert sent == [{"thread": ours}]


def test_and_any_other_is_as_it_is_stored():
    wants = {"thread": parts("thread", "id", "isNew", "place", "labels")}
    sent, plugin = spy(wants)
    text = JOIN + 'rule m "M"\n moveThread place=inbox\n labelThread label=lb_y\n'
    walk = core_with(text + mine(wants, thread="th_backups"), plugin)
    happens(walk)
    stored = {"id": "th_backups", "isNew": False, "place": {"id": "archive"}, "labels": []}
    assert sent == [{"thread": stored}]


# --- from one module to the next ---


def test_a_rule_looks_at_the_thread_a_message_leads_to_before_it_joins_and_acts_on_that():
    """The chain: the message, then its thread, then what that thread is."""
    chooses = f"{IN_LABEL}  joinThread thread=new\n  moveThread place=now"
    for label, place, alone in (
        ("lb_x", "archive", True),
        ("lb_y", "archive", False),
        ("lb_x", "desk", False),
    ):
        walk = her_thread(chooses)
        assert wrong(walk.core, parse(chooses)[0]) == []
        walk.core.you_move("th_2", place)
        walk.core.threads["th_2"]["labels"] = {label: "you"}
        before = {**walk.core.threads["th_2"]}
        row = walk.mail("", STRANGER, "Re", references=["m1"])
        assert (row["thread"] != "th_2") == alone
        if alone:  # it looked, and changed nothing there
            assert walk.core.threads["th_2"] == before
            assert row["place"] == "now"


def test_a_plugin_that_wants_a_message_can_give_the_thread_that_another_wants():
    text = """rule r "R"
  run order message=trigger.message issuer="ct_shop"
  run thread as before thread=order.thread
  if before.place is archive
  joinThread thread=order.thread
  labelThread label=lb_y"""
    walk = Walk("")
    first = walk.mail("", SHOP, "Order 1001", "Thank you.")
    walk.core.rules = parse(text) + walk.core.rules
    assert walk.mail("", SHOP, "Order 1001")["labels"] == ["shopping"]
    walk.core.you_move(first["thread"], "archive")
    row = walk.mail("", SHOP, "Order 1001")
    assert (row["thread"], row["labels"]) == (first["thread"], ["shopping", "y"])


def test_an_action_never_touches_another_thread_that_was_looked_at():
    look = """rule r "R"
  run thread thread=th_backups
  if thread.place is archive
  labelThread label=lb_x
  moveThread place=desk
"""
    for when in TRIGGERS:
        walk = core_with(("" if when == TIME else JOIN) + look, spy({})[1], when)
        before = {**walk.core.threads["th_backups"]}
        happens(walk, when)
        assert walk.core.threads["th_backups"] == before
        assert walk.core.threads["th_2"]["labels"] == {"lb_x": "r"}


def test_another_threads_next_cant_put_a_thread_you_can_see_in_trash():
    text = """rule r "R"
  run thread thread=th_backups
  moveThread place=thread.next"""
    walk = core_with(text, spy({})[1], TIME)
    delay = {"due": 999, "next": "trash", "by": "r"}
    walk.core.threads["th_backups"] |= {"place": "inbox", "time": delay}
    happens(walk, TIME)
    assert walk.core.threads["th_2"]["place"] == "now"


# --- an argument that is missing ---


@pytest.mark.parametrize("name", ["message.wantedThread", "message.thread"])
def test_without_a_value_for_what_it_needs_it_isnt_called_and_hasnt_failed(name):
    sent, plugin = spy({"thread": THREAD, "with": "text"})
    text = f"""rule r "R"
  run message message=trigger.message
  run mine thread={name} with="x"
  if mine.said missing
  holdMessage text="No" """
    core = core_with(text.rstrip(), plugin, PRE_SEND).core
    core.you_draft(None, "x1", type=EMAIL)
    # A module that failed would hold nothing.
    assert not core.you_send("x1")["sent"]
    assert (sent, core.log) == ([], [])
    assert "mine" not in [name for _, name in core.runs]


def test_what_it_doesnt_need_is_left_out():
    sent, plugin = spy({"with": "text", "today": needed("date")})
    text = 'rule r "R"\n run contacts email="x@y.example"\n'
    text += " run mine with=contacts.id today=trigger.today"
    happens(core_with(text, plugin))
    assert sent == [{"today": "2027-03-01"}]


# --- the threads it can look at ---


LOOK = " run thread as a{0} thread=th_{0}\n if a{0}.isNew is false\n labelThread label={1}\n"


def looks(*numbers, own=None, join=""):
    """A message that looks at some threads, and what it came to. `th_2` to `th_5` are there."""
    text = "".join(
        f'rule r{n} "R"\n' + LOOK.format(n, label)
        for n, label in zip(numbers, ("lb_x", "lb_y", "lb_family", "lb_builds"), strict=False)
    )
    walk = core_with(join + text + (own or ""), spy({})[1])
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
    own = 'rule j "J"\n joinThread thread=th_5\n'
    row = looks(3, 4, 5, own=own)
    assert (row["thread"], row["place"], len(row["log"])) == ("th_5", "now", 1)


def test_one_whose_tags_a_module_read_counts_too():
    text = LOOK.format(3, "lb_x") + LOOK.format(4, "lb_y")
    walk = Walk("", yours=load("yours"))
    walk.mail("", SHOP, "Order 1001", "Thank you.")
    walk.core.new_thread("now")
    walk.core.new_thread("now")
    walk.core.rules = parse(f'rule r "R"\n{text}') + walk.core.rules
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
    text = f"{IN_LABEL}  joinThread thread=new\n  moveThread place=now"
    walk = her_thread(text, off=["back-again", "answers"])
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
        ("moveThread place=inbox", parts("thread", "place"), 2),
        ("moveThread place=inbox", parts("thread", "labels"), 1),  # not what it wants
        ("labelThread label=lb_y", parts("thread", "labels"), 2),
        ("notify phone=false", THREAD, 1),
    ],
)
def test_a_result_is_used_again_unless_a_part_that_it_wants_has_changed(between, wants, times):
    sent, plugin = spy({"thread": wants})
    run = 'rule {} "Mine"\n run mine thread=th_2\n'
    text = f'{JOIN}{run.format("a")}rule b "B"\n {between}\n{run.format("c")}'
    happens(core_with(text, plugin))
    assert len(sent) == times


@pytest.mark.parametrize(("kind", "times"), [("today", 2), ("generic", 1), ("message", 1)])
def test_a_result_from_an_earlier_day_isnt_used_again_if_it_was_given_today(kind, times):
    sent, plugin = spy(KINDS[kind])
    walk = core_with(JOIN + mine(KINDS[kind]), plugin)
    walk.core.hours_pass(23)
    draft = walk.draft(SISTER, "Hello", id="x1")
    walk.core.hours_pass(1)
    assert walk.core.commit(draft)["reruns"] == 1  # the rules, as any may use the day
    assert len(sent) == times
    if kind == "today":
        assert [one["today"] for one in sent] == ["2027-03-01", "2027-03-02"]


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
        walk = core_with(f'{JOIN}rule r "R"\n run mine thread=th_2', plugin)
        happens(walk)
        assert ("Refused" in str(walk.core.log)) != ok
    # One that didn't ask for the ID wasn't given the thread.
    _, plugin = spy({"thread": THREAD}, values, lambda _: {"found": {"id": "th_2"}})
    walk = core_with(f'{JOIN}rule r "R"\n run mine thread=th_2', plugin)
    happens(walk)
    assert "never given" in walk.core.log[0]


def test_core_gives_no_message_but_the_one_the_rules_are_for():
    """`check` refuses this rule. Core doesn't rely on that."""
    sent, plugin = spy(KINDS["message"])
    walk = core_with('rule r "R"\n run mine message=m1', plugin)
    happens(walk)
    assert sent == [] and "Refused" in walk.core.log[0]


# --- days are counted from today ---


DUE = """
rule bill "Bill"
  run bill message=trigger.message
  run dates today=trigger.today from=bill.due daysBefore=3
  moveThread place=day date=dates.day"""


@pytest.mark.parametrize("rule", [DUE, DUE.replace("dates.day", "bill.due")])
def test_a_rule_run_on_an_old_message_uses_no_day_that_has_gone_by(rule):
    """`bill.due` with no `dates` is core's own check. When the mail arrived makes no difference."""
    for due, place in (("2027-04-20", "inbox"), ("2027-05-20", "day")):
        walk = Walk("", yours=parse(rule))
        walk.core.hours_pass(60 * 24)  # 30 April
        row = walk.mail("", SHOP, "Bill", f"Amount due. Due {due}")
        assert walk.core.messages["m1"]["message"]["arrived"] == "2027-03-01"
        assert row["place"] == place


def test_dates_can_be_used_when_a_time_comes_and_to_wait_for_another_day():
    text = """when time.comes
rule wait "Wait"
  run thread thread=trigger.thread
  if thread.place is archive
  run dates today=trigger.today from=trigger.today daysAfter=7
  moveThread place=day date=dates.day"""
    core = her_thread(text).core
    assert wrong(core, parse(text)[0]) == []
    core.set_days("archive", 1)
    core.you_move("th_2", "archive")
    core.hours_pass(24)
    thread = core.threads["th_2"]
    assert (thread["place"], thread["time"]["due"]) == ("day", 8 * 24)
    core.hours_pass(7 * 24)
    assert thread["place"] == "now"


def test_a_date_that_isnt_one_is_skipped_and_what_else_the_rule_asked_for_counts():
    text = 'rule r "R"\n moveThread place=day date=3\n labelThread label=lb_x'
    row = Walk("", yours=parse(text)).mail("", SHOP, "Hello")
    assert (row["place"], row["labels"]) == ("inbox", ["x"])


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


@pytest.mark.parametrize("when", [PRE_SEND, SAVED])
def test_for_what_you_write_find_thread_gives_a_new_one(when):
    text = f"""when {when}
rule r "R"
  run findThread message=trigger.message
  run thread thread=findThread.thread
  if thread.isNew is true
  labelThread label=lb_x"""
    walk = her_thread(text)
    assert wrong(walk.core, parse(text)[0]) == []
    walk.core.you_draft("th_2", "x1", type=EMAIL, references=["m1"])
    walk.core.you_send("x1")
    assert walk.core.messages["x1"]["thread"] == "th_2"
    assert walk.core.threads["th_2"]["labels"] == {"lb_x": "r"} and walk.core.log == []


def test_with_join_off_mail_that_a_rule_archived_notifies_too():
    """Known and accepted: until it is in a thread there is none to look at."""
    text = 'rule a "A"\n moveThread place=archive'
    for off, notify in (([], False), (["join", "replies-to-you"], True)):
        assert Walk("", yours=parse(text), off=off).mail("", SHOP, "Hello")["notify"] == notify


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
