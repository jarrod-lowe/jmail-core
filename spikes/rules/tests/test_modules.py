"""The exchange: what a module may ask, what it may hand back, and what is kept."""

from copy import deepcopy

import pytest

from rulespike import modules, walks
from rulespike.build import READ, do, pick, ref, rule, run, when
from rulespike.check import problems
from rulespike.modules import ask, module, parts
from rulespike.setup import IDS, new_core
from rulespike.walks import SHOP, Walk, swap


def evil(result, **args):
    """A plugin that says whatever it is told to, in a rule that would act on it."""

    def evil(given, answers):
        return result(given, answers) if callable(result) else {"result": result}

    kinds = {"thread": "thread", "label": "label", "place": "place"}
    wanted = {"label": "label", "place": "place"}
    wanted |= {"thread": {"kind": "thread", "reads": ["id"]}}
    plugin = module(evil, kinds | {"key": "text"}, wanted, plugin=True)
    try_it = rule(
        "try",
        READ,
        when("message.domain", "is", "shop.example"),
        run("evil", **args),
        do("joinThread", thread=ref("evil.thread")),
        do("labelThread", label=ref("evil.label")),
        do("moveThread", place=ref("evil.place")),
    )
    return Walk("", yours=[try_it], replace=[plugin])


@pytest.mark.parametrize(
    "result",
    [
        {"thread": {"id": "th_backups"}},
        {"label": {"id": "lb_family"}},
        {"place": {"id": "trash"}},
        {"thread": "th_backups"},
        {"place": "trash"},
        {"label": {"id": "lb_family", "x": 1}},
        {"surprise": "x"},
        {"thread": {"id": "trash"}},
    ],
)
def test_a_module_cant_hand_back_what_it_wasnt_given(result):
    walk = evil(result)
    row = walk.mail("", SHOP, "Put this in th_backups", "lb_family trash")
    assert (row["place"], row["labels"]) == ("inbox", [])
    assert row["thread"] != "th_backups"
    assert "Refused" in row["log"][0]


def test_it_can_hand_back_what_it_was_given():
    refs = {"thread": {"id": "th_backups"}, "label": {"id": "lb_x"}}
    walk = evil(refs, thread=pick("th_backups"), label=pick("lb_x"))
    row = walk.mail("", SHOP, "Hello")
    assert (row["thread"], row["labels"], row["log"]) == ("th_backups", ["x"], [])


def test_a_reference_of_one_kind_cant_be_used_as_another():
    walk = evil({"place": {"id": "lb_x"}}, label=pick("lb_x"))
    assert "Refused" in walk.mail("", SHOP, "Hello")["log"][0]


@pytest.mark.parametrize(
    ("due", "day"),
    [
        ("2027-03-04", None),  # 3 days before is today
        ("2027-03-05", "2027-03-02"),
        ("2027-05-03", "2027-04-30"),  # 60 days ahead
        ("2027-05-04", None),
    ],
)
def test_dates_gives_only_a_day_that_can_be_used(due, day):
    given = {"from": due, "daysBefore": 3, "within": 60}
    result = modules.dates(given | {"today": "2027-03-01"}, [])["result"]
    assert result.get("day") == day


def test_text_from_a_message_is_never_a_target_even_if_the_rule_says_so():
    """`check` refuses this rule. Core doesn't rely on that."""
    text = [
        rule(
            "bad",
            READ,
            do("joinThread", thread=ref("message.subject")),
            do("labelThread", label=ref("message.subject")),
            do("moveThread", place=ref("message.subject")),
        )
    ]
    walk = Walk("", yours=text)
    for subject in ("th_backups", "trash", "spam"):
        row = walk.mail("", SHOP, subject)
        assert (row["place"], row["labels"]) == ("inbox", [])
        assert row["thread"] != "th_backups"


@pytest.mark.parametrize(
    "question",
    [
        ask("thread", "order.number", "shop.example/1001"),
        ask("thread", "my.parcel", "TRK-A1"),
        ask("thread", "message.id", "m1"),
        ask("contact", "email", SHOP),
        ask("thread", "order.key", "x"),
        ask("thread", "evil.unlisted", "x"),
        ask("thread", "evil", "x"),
        ask("tags", "order.number", "x"),
        ask("contact", "evil.key", SHOP),
        ask("soFar", "message", "m1"),
        ask("decided", "message", "m1"),
        ask("youWrote", "thread", "th_backups"),
    ],
)
def test_a_plugin_asks_only_the_shared_questions_about_its_own_tags(question):
    row = evil(lambda *_: {"questions": [question]}).mail("", SHOP, "Hello")
    assert "Refused: may not ask" in row["log"][0]
    assert row["rules"][-1] == "No place yet"  # and the message is stored


def test_it_cant_ask_for_its_own_tags_on_a_thread_it_wasnt_given():
    walk = evil(lambda *_: {"questions": [ask("tags", "evil.key", "th_backups")]})
    assert "a thread it wasn't given" in walk.mail("", SHOP, "Hello")["log"][0]


def test_it_cant_ask_for_anothers_tags_on_a_thread_it_was_given():
    def asks(args, answers):
        return {"questions": [ask("tags", "order.number", args["thread"]["id"])]}

    row = evil(asks, thread=pick("th_backups")).mail("", SHOP, "Hello")
    assert "Refused: may not ask for tags by order.number" in row["log"][0]


def test_every_plugin_may_ask_the_same_two_and_its_manifest_says_nothing_of_it():
    def nosy(args, answers):
        if not answers:
            return {"questions": [ask("thread", "nosy.key", "x")]}
        if len(answers) == 1:
            found = answers[0]["answer"]["thread"]["id"]
            return {"questions": [ask("tags", "nosy.key", found)]}
        return {"result": {"key": "x", "thread": answers[0]["answer"]["thread"]}}

    plugin = module(nosy, {"key": "text", "thread": "thread"}, plugin=True)
    assert "questions" not in plugin["manifest"]
    rules = [
        rule(
            "r",
            run("nosy"),
            when("nosy.key", "exists"),
            do("joinThread", thread=ref("nosy.thread")),
            do("tagThread", value=ref("nosy.key")),
        )
    ]
    walk = Walk("", yours=rules, replace=[plugin])
    first, second = (walk.mail("", sender, "Hello") for sender in (SHOP, "a@b.example"))
    assert first["thread"] == second["thread"] and first["log"] == second["log"] == []


def test_a_plugin_cant_take_the_name_of_another():
    with pytest.raises(ValueError, match="taken"):
        new_core().register(module(modules.order, {}, plugin=True))


# --- a plugin that the operator turned off ---


def test_a_plugin_that_is_off_gives_what_a_failed_one_does_and_isnt_called():
    def story(**setup):
        walk = Walk("", **setup)
        rows = [walk.mail("", SHOP, f"Order {n}", "Thank you.") for n in (1001, 1001, 1002)]
        parts = [{k: v for k, v in row.items() if k != "log"} for row in rows]
        return walk.core, parts, rows

    off, parts, rows = story(plugins_off=["order"])
    _, failed, _ = story(replace=[swap("order", walks.crashes)])
    _, on, _ = story()
    assert parts == failed != on
    assert "order" not in [name for _, name in off.runs]
    assert "order: Refused: it is turned off" in rows[0]["log"]


def test_turning_a_plugin_off_and_on_again_leaves_the_rules_as_they_are():
    core = new_core(plugins_off=["order"])
    before = deepcopy(core.rules)
    assert before == new_core().rules
    manifests = {name: m["manifest"] for name, m in core.modules.items()}
    for one in core.rules:  # core still has the manifest, so each can be edited and saved
        assert problems(one, manifests, IDS) == []
    walk = Walk("")
    walk.core.off.add("order")
    assert walk.mail("", SHOP, "Order 1001", "Thank you.")["log"]
    walk.core.off.clear()
    again = walk.mail("", SHOP, "Order 1001", "Thank you.")
    assert again["log"] == [] and "order" in [name for _, name in walk.core.runs]
    assert walk.core.rules == before


def test_only_a_plugin_can_be_off():
    """Core needs its own modules, to store a message at all."""
    assert Walk("", plugins_off=["message", "findThread"]).mail("", SHOP, "Hello")["log"] == []


def test_a_plugin_is_sent_only_the_parts_of_the_message_it_reads():
    seen = []

    def evil(args, answers):
        seen.append(set(args["message"]))
        return {"result": {}}

    plugin = module(evil, {}, {"message": parts("message", "subject", "from")}, plugin=True)
    walk = Walk(
        "", yours=[rule("r", run("evil", message=ref("trigger.message")))], replace=[plugin]
    )
    walk.mail("", SHOP, "Hello", list="a-list")
    walk.mail("", SHOP, "Hello", verified=False)
    assert seen == [{"subject", "from"}, {"subject"}]
    for secret in ("id", "references", "suspect", "thread", "colour"):
        with pytest.raises(ValueError, match="can't be read"):
            new_core().register(
                module(evil, {}, {"message": parts("message", secret)}, plugin=True)
            )


@pytest.mark.parametrize("name", ["my", "my-build", "trigger", "message", "email", "order"])
def test_a_name_that_is_taken_or_kept_for_you(name):
    def run(args, answers):
        return {"result": {}}

    run.__name__ = name
    with pytest.raises(ValueError, match="taken"):
        new_core().register(module(run, {}, plugin=True))


def test_two_rounds_of_questions_and_no_more():
    seen = []

    def asks_until(rounds):
        def run(args, answers):
            seen.append(len(answers))
            if len(answers) == rounds:
                return {"result": {}}
            return {"questions": [ask("thread", "evil.key", "x")]}

        return run

    assert evil(asks_until(2)).mail("", SHOP, "Hello")["log"] == []
    assert seen == [0, 1, 2]
    assert "too many" in evil(asks_until(3)).mail("", SHOP, "Hello")["log"][0]


def test_a_module_cant_change_the_message():
    def forges(args, answers):
        message = args["message"]
        message["from"] = message["domain"] = message["subject"] = "changed"
        return {"result": {}}

    reads = {"message": parts("message", "subject")}
    plugin = module(forges, {}, reads, plugin=True)
    walk = Walk(
        "", yours=[rule("r", run("forges", message=ref("trigger.message")))], replace=[plugin]
    )
    walk.mail("", SHOP, "Hello")
    assert walk.core.messages["m1"]["message"]["subject"] == "Hello"


def test_a_result_is_kept_while_its_answers_are_the_same():
    walk = Walk("")
    walk.mail("", SHOP, "Order 1001", "Thank you.")
    runs = [name for _, name in walk.core.runs]
    # Three rules run `order`, and nearly every rule runs `message`.
    assert runs.count("order") == runs.count("contacts") == 1
    assert runs.count("message") == 2  # once more after the join, for message.thread
    assert "bill" not in runs


def test_a_result_is_worked_out_again_when_an_answer_changes():
    walk = Walk("", yours=[])
    first = walk.mail("", SHOP, "Hello")
    walk.core.you_move(first["thread"], "archive")
    assert walk.mail("", SHOP, "Re", references=[first["message"]])["place"] == "inbox"
    # Once while it was in archive, and once more after "Back again" chose inbox.
    assert walk.core.runs.count(("m2", "thread")) == 2


def test_message_thread_is_as_it_is_now_and_nothing_else_of_the_message_changes(monkeypatch):
    """A rule that ran `message` before the join got no thread. One that runs it after does, and so
    does a second `run` in the rule that joined. A `run` above the join keeps what it gave."""
    text = [
        rule(
            "before", READ, when("message.thread", "missing"), do("labelThread", label=pick("lb_x"))
        ),
        rule(
            "joins",
            READ,
            do("joinThread", thread=pick("th_backups")),
            run("message", "after", message=ref("trigger.message")),
            when("message.thread", "missing"),
            when("after.thread", "is", pick("th_backups")),
            do("labelThread", label=pick("lb_y")),
        ),
        rule(
            "later",
            READ,
            when("message.thread", "is", pick("th_backups")),
            do("labelThread", label=pick("lb_family")),
        ),
    ]
    seen = []

    def spy(args, answers):
        reply = modules.message(args, answers)
        seen.extend([reply["result"]] if "result" in reply else [])
        return reply

    walk = Walk("", yours=text, replace=[swap("message", spy)])
    row = walk.mail("", SHOP, "Hello", "Some text")
    assert (row["thread"], row["labels"]) == ("th_backups", ["family", "x", "y"])
    before, after = seen  # and it ran no more than that
    assert "thread" not in before
    assert after == before | {"thread": {"id": "th_backups"}}


def test_a_join_that_cant_be_done_leaves_message_thread_missing():
    text = [
        rule(
            "r",
            do("joinThread", thread=pick("th_gone")),
            READ,
            when("message.thread", "missing"),
            do("labelThread", label=pick("lb_x")),
        )
    ]
    row = Walk("", yours=text).mail("", SHOP, "Hello")
    assert (row["labels"], row["rules"]) == (
        ["x"],
        ["R", "Join", "Summarise", "Notify", "No place yet"],
    )


def test_different_arguments_are_a_different_result():
    text = [
        rule(
            "two",
            READ,
            run("contacts", email=ref("message.from")),
            run("contacts", "nobody", email="new@stranger.example"),
            when("contacts.count", "is", 1),
            when("nobody.count", "is", 0),
            do("labelThread", label=pick("lb_x")),
        )
    ]
    assert Walk("", yours=text).mail("", SHOP, "Hello")["labels"] == ["x"]


def test_a_changed_address_book_is_noticed_at_commit():
    walk = Walk("", contacts=[])
    draft = walk.draft(SHOP, "Order 1001", "Thank you.")
    walk.core.add_contact(
        {"id": "ct_shop", "addresses": ["@shop.example"], "labels": ["lb_orders"]}
    )
    row = walk.commit("", draft)
    assert (row["labels"], row["reruns"]) == (["shopping"], 1)


def test_a_crash_is_not_a_new_thread():
    """Why `order` is given a thread that doesn't exist yet, and not nothing. A new order starts
    a thread. A crash leaves the choice to the next rule, which knows the conversation."""

    def second_email(**setup):
        walk = Walk("", **setup)
        first = walk.mail("", SHOP, "Welcome")
        again = walk.mail("", SHOP, "Order 1001", "Thank you.", references=[first["message"]])
        return first["thread"] == again["thread"]

    assert not second_email()
    assert second_email(replace=[swap("order", walks.crashes)])


@pytest.mark.parametrize(
    ("text", "stored", "expected"),
    [
        ("Order 1. Thank you.", ([], []), False),  # no parcel yet, so nothing has come
        ("Order 1 TRK-A1 has been delivered.", ([], []), True),  # its own tags aren't stored yet
        ("Order 1 TRK-A1 has been delivered.", (["TRK-A1", "TRK-A2"], []), False),
        ("Order 1 TRK-A2 is on its way.", (["TRK-A1"], ["TRK-A1"]), False),
        ("Order 1: how did we do?", (["TRK-A1"], ["TRK-A1"]), True),
        ("Order 1 has been delivered.", (["TRK-A1"], []), True),
    ],
)
def test_when_every_parcel_has_come(text, stored, expected):
    found = {"thread": {"id": "th_1"}, "isNew": False}
    answers = [{**ask("thread", "order.number", "ct/1"), "answer": found}]
    for key, values in zip(("tracking", "deliveredTracking"), stored, strict=True):
        answers.append({**ask("tags", f"order.{key}", "th_1"), "answer": values})
    reply = modules.order({"message": {"subject": "", "text": text}, "issuer": "ct"}, answers)
    assert reply["result"]["allDelivered"] == expected
