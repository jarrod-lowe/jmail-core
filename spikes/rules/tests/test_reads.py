"""What a module reads: parts of the message, of the thread, of both, or only its arguments."""

import pytest
from test_core import check
from test_saved import her_thread

from rulespike.check import problems
from rulespike.exchange import READS
from rulespike.modules import BUILT_IN, module
from rulespike.notation import parse
from rulespike.setup import IDS, new_core
from rulespike.types import ARRIVES, TIME, TRIGGERS
from rulespike.walks import SHOP, SISTER, Walk

GENERIC, MESSAGE, THREAD = [], ["message.subject"], ["thread.place", "thread.labels"]
KINDS = {
    "generic": GENERIC,
    "today": ["today"],
    "message": MESSAGE,
    "thread": THREAD,
    "both": MESSAGE + THREAD,
}
SEEN = {"message": {"subject": "Hello"}, "thread": {"place": {"id": "now"}, "labels": []}}


def spy(reads):
    """A plugin that keeps all that it was sent."""
    sent = []

    def mine(message, args, answers, **more):
        sent.append({"message": message, "args": args, "answers": answers} | more)
        return {"result": {"said": "yes"}}

    return sent, module(mine, {"said": "text"}, {"with": "text"}, plugin=True, reads=reads)


def core_with(text, plugin, when):
    walk = her_thread()
    core = walk.core
    core.you_move("th_2", "now")
    core.threads["th_2"]["labels"] = {}
    core.register(plugin)
    core.rules = parse(f"when {when}\n{text}")
    return walk


def happens(walk, when):
    core = walk.core
    if when == ARRIVES:
        walk.mail("", SISTER, "Hello", id="x1")
    elif when == TIME:
        core.set_days("now", 1)
        core.hours_pass(24)
    else:
        core.you_draft("th_2", "x1", type={"id": "email"}, subject="Hello")
        assert core.you_send("x1")["sent"]
    check(walk)


MINE = """
rule r "R"
  run mine with="x"
  if mine.said is "yes"
  labelThread label=lb_x"""
JOIN = 'rule j "J"\n joinThread thread=th_2\n'


@pytest.mark.parametrize("when", TRIGGERS)
@pytest.mark.parametrize("kind", KINDS)
def test_each_kind_can_be_saved_and_run_where_there_is_what_it_reads(kind, when):
    sent, plugin = spy(KINDS[kind])
    walk = core_with(("" if when == TIME else JOIN) + MINE, plugin, when)
    manifests = {k: m["manifest"] for k, m in walk.core.modules.items()}
    rule = walk.core.rules[-1]
    found = problems(rule, manifests, IDS)
    if when == TIME and "message.subject" in KINDS[kind]:
        assert found == ["mine has no message when time.comes"]
        return
    assert found == []
    happens(walk, when)
    # It is sent what it lists, its arguments, and nothing else.
    part = {"message": {}, "args": {"with": "x"}, "answers": []}
    part |= {"message": SEEN["message"]} if kind in ("message", "both") else {}
    part |= {"thread": SEEN["thread"]} if kind in ("thread", "both") else {}
    part |= {"today": walk.core.today} if kind == "today" else {}
    assert sent == [part]
    assert walk.core.threads["th_2"]["labels"] == {"lb_x": "r"}


@pytest.mark.parametrize("when", TRIGGERS)
def test_a_thread_plugin_sees_what_the_rules_above_have_done(when):
    sent, plugin = spy(["thread.isNew", *THREAD, "thread.next"])
    text = f"""{"" if when == TIME else JOIN}
rule m "M"
  moveThread place=inbox
  labelThread label=lb_y
{MINE}"""
    happens(core_with(text, plugin, when), when)
    labels = [{"id": "lb_y"}]
    assert [one["thread"] for one in sent] == [
        {"isNew": False, "place": {"id": "inbox"}, "labels": labels}
    ]


def test_it_can_give_a_place_or_label_that_it_was_sent_and_no_other():
    def mine(message, args, answers, thread):
        return {"result": {"where": thread["place"] if args["with"] == "own" else {"id": "spam"}}}

    plugin = module(mine, {"where": "place"}, {"with": "text"}, plugin=True, reads=["thread.place"])
    for given, labels in (("own", {"lb_x": "r"}), ("other", {})):
        text = f'{JOIN}rule r "R"\n run mine with="{given}"\n if mine.where is now\n'
        walk = core_with(f"{text} labelThread label=lb_x", plugin, ARRIVES)
        happens(walk, ARRIVES)
        assert walk.core.threads["th_2"]["labels"] == labels
        assert ("Refused" in str(walk.core.log)) == (given == "other")


# --- a result that was kept ---


@pytest.mark.parametrize(
    ("between", "reads", "times"),
    [
        ("moveThread place=inbox", ["thread.place"], 2),
        ("moveThread place=inbox", ["thread.labels"], 1),  # it didn't read what changed
        ("moveThread place=inbox", GENERIC, 1),
        ("moveThread place=inbox", MESSAGE, 1),
        ("labelThread label=lb_y", ["thread.labels"], 2),
        ("notify phone=false", ["thread.place", "thread.labels"], 1),
    ],
)
def test_a_result_is_used_again_unless_part_of_the_thread_that_it_read_has_changed(
    between, reads, times
):
    sent, plugin = spy(reads)
    mine = 'rule {} "Mine"\n run mine with="x"\n'
    text = f'{JOIN}{mine.format("a")}rule b "B"\n {between}\n{mine.format("c")}'
    happens(core_with(text, plugin, ARRIVES), ARRIVES)
    assert len(sent) == times


@pytest.mark.parametrize(("reads", "times"), [(["thread.place"], 2), (["thread.labels"], 1)])
def test_and_at_the_commit(reads, times):
    sent, plugin = spy(reads)
    walk = core_with(JOIN + MINE.replace("lb_x", "lb_gone"), plugin, ARRIVES)
    draft = walk.draft(SISTER, "Hello", id="x1")
    walk.core.you_move("th_2", "desk")
    assert walk.core.commit(draft)["reruns"] == 1  # as core's own rules read the place
    assert len(sent) == times


@pytest.mark.parametrize(("reads", "times"), [(["today"], 2), (GENERIC, 1), (MESSAGE, 1)])
def test_a_result_from_an_earlier_day_isnt_used_again_if_it_read_today(reads, times):
    sent, plugin = spy(reads)
    walk = core_with(JOIN + MINE, plugin, ARRIVES)
    walk.core.hours_pass(23)
    draft = walk.draft(SISTER, "Hello", id="x1")
    walk.core.hours_pass(1)
    assert walk.core.commit(draft)["reruns"] == times - 1
    assert [one["today"] for one in sent if "today" in one] == ["2027-03-01", "2027-03-02"][
        : 2 * (times - 1)
    ]
    assert len(sent) == times


# --- days are counted from today ---


DUE = """
rule bill "Bill"
  run bill
  run dates from=bill.due daysBefore=3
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
  run currentThread
  if currentThread.place is archive
  run dates
  run dates as later from=dates.today daysAfter=7
  moveThread place=day date=later.day"""
    walk = her_thread(text)
    core = walk.core
    manifests = {k: m["manifest"] for k, m in core.modules.items()}
    assert problems(parse(text)[0], manifests, IDS) == []
    core.set_days("archive", 1)
    core.you_move("th_2", "archive")
    core.hours_pass(24)
    thread = core.threads["th_2"]
    assert (thread["place"], thread["time"]["due"]) == ("day", 8 * 24)
    core.hours_pass(7 * 24)
    assert thread["place"] == "now"


# --- the names ---


@pytest.mark.parametrize(
    "name",
    ["subject", "thread", "message.id", "message.suspect", "message.colour", "thread.tags", "x.y"],
)
def test_a_plugin_that_reads_what_there_isnt_is_refused(name):
    with pytest.raises(ValueError, match="reads what can't be read"):
        new_core().register(spy([name])[1])


def test_the_built_in_modules_say_what_they_read():
    """They are sent only that too, so what they say is true."""
    reads = {m["manifest"]["name"]: set(m["manifest"]["reads"]) for m in BUILT_IN}
    assert {k for k, names in reads.items() if not names} == {"contacts", "taggedThread"}
    assert reads["currentThread"] == {name for name in READS if name.startswith("thread.")}
    assert reads["dates"] == {"today"}
    for name in ("message", "email", "findThread"):
        assert reads[name] and all(one.startswith("message.") for one in reads[name])


def test_a_date_that_isnt_one_is_skipped_and_what_else_the_rule_asked_for_counts():
    walk = Walk(
        "", yours=parse('rule r "R"\n moveThread place=day date=3\n labelThread label=lb_x')
    )
    row = walk.mail("", SHOP, "Hello")
    assert (row["place"], row["labels"]) == ("inbox", ["x"])
