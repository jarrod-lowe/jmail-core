"""An ID is written `{"id": …}` whatever it is the ID of. So these check, while the rules run, that
one of the wrong kind does nothing, and that text never becomes one. `check` refuses nearly all of
these rules. Core doesn't rely on that."""

import pytest

from rulespike.modules import module, parts
from rulespike.notation import parse
from rulespike.walks import SHOP, Walk

KINDS = {"thread": "thread", "label": "label", "place": "place", "type": "type", "words": "text"}
KINDS["thread"] = parts("thread", "id") | {"needed": False}
VALUES = KINDS | {"thread": "thread", "labels": "labels"}


def run(steps, reply=lambda args: args, subject="Hello", reads=("subject",)):
    """One message through one rule. There is a label and a thread called `now`, and a label called
    `trash`, just as there are places. The `echo` plugin hands back its arguments, or `reply`."""

    def echo(args, answers):
        return {"result": reply({k: v for k, v in args.items() if k != "message"})}

    plugin = module(echo, VALUES, KINDS | {"message": parts("message", *reads)}, plugin=True)
    walk = Walk("", yours=parse(f'rule r "R"\n{steps}'), replace=[plugin])
    walk.core.labels |= {"now", "trash"}
    walk.core.new_thread("now", "now")
    row = walk.mail("", SHOP, subject)
    return row, walk.core.threads[row["thread"]]["tags"]


def nothing_happened(steps, **more):
    row, tags = run(steps, **more)
    assert row["thread"] not in ("now", "th_backups")
    assert (row["place"], row["labels"], row["todo"]) == ("inbox", [], [])
    assert (row["summary"], tags) == ("standard", set())
    return row


# --- an ID of the wrong kind ---


def test_a_label_and_a_place_with_the_same_id_stay_apart():
    """The control: each works where it belongs."""
    row, _ = run("  labelThread label=trash")
    assert (row["place"], row["labels"]) == ("inbox", ["trash"])
    row, _ = run("  moveThread place=trash")
    assert (row["place"], row["labels"]) == ("trash", [])
    row, _ = run("  run echo message=trigger.message label=trash\n  labelThread label=echo.label")
    assert (row["place"], row["labels"]) == ("inbox", ["trash"])


def test_a_place_isnt_a_thread_or_a_label_even_when_one_has_its_id():
    row, tags = run(
        "  moveThread place=now\n"
        "  run thread thread=now\n"
        "  joinThread thread=thread.place\n"
        "  labelThread label=thread.place\n  tagThread value=thread.place\n"
        "  addMessage type=next-step text=thread.place"
    )
    assert row["thread"] != "now"
    assert (row["place"], row["labels"], row["todo"], tags) == ("now", [], [], set())


@pytest.mark.parametrize(
    "steps",
    [
        "  run echo message=trigger.message label=trash\n  moveThread place=echo.label",
        "  run echo message=trigger.message label=now\n  joinThread thread=echo.label",
        "  run echo message=trigger.message thread=now\n  labelThread label=echo.thread",
        "  run echo message=trigger.message label=none\n  summariseThread summariser=echo.label",
        '  run echo message=trigger.message label=next-step\n  addMessage type=echo.label text="x"',
        "  run contacts email=message.from\n  labelThread label=contacts.labels",
        "  run contacts email=message.from\n  tagThread value=contacts.labels",
    ],
)
def test_a_modules_id_goes_only_where_its_manifest_says(steps):
    nothing_happened(f"  run message message=trigger.message\n{steps}")


@pytest.mark.parametrize(
    "step",
    [
        "joinThread thread=inbox",
        "labelThread label=inbox",
        "labelThread label=r",
        "moveThread place=lb_family",
        "moveThreadLater place=lb_family hours=1",
        'addMessage type=now text="x"',
        "finishMessages rule=now",
        "summariseThread summariser=now",
    ],
)
def test_a_picked_id_of_the_wrong_kind_finds_nothing(step):
    assert nothing_happened(f"  {step}")["log"] == []


def test_a_module_cant_turn_an_id_into_another_kind():
    """Neither by its answer, nor by a rule that passes the ID on under another name."""
    swaps = nothing_happened(
        "  run echo message=trigger.message label=trash\n  moveThread place=echo.place",
        reply=lambda args: {"place": args["label"]},
    )
    assert "Refused" in swaps["log"][0]
    passed_on = nothing_happened(
        "  run echo message=trigger.message label=trash\n"
        "  run echo as again message=trigger.message place=echo.label\n"
        "  moveThread place=again.place"
    )
    assert "echo: an argument is of the wrong kind" in passed_on["log"][0]


def test_an_id_is_never_text():
    for reply in ({"words": {"id": "now"}}, {"words": ["now"]}):
        row = nothing_happened(
            "  run echo message=trigger.message\n  tagThread value=echo.words",
            reply=lambda _, r=reply: r,
        )
        assert "Refused" in row["log"][0]
    assert (
        "wrong kind" in nothing_happened("  run echo message=trigger.message words=now")["log"][0]
    )


def test_a_message_type_is_an_id_that_core_gives():
    steps = (
        "  run message message=trigger.message\n  if message.type is {}\n  labelThread label=now"
    )
    assert run(steps.format("email"))[0]["labels"] == ["now"]
    assert run(steps.format('"email"'))[0]["labels"] == []
    says = {"reply": lambda _: {"type": {"id": "email"}}}
    steps = "  run echo message=trigger.message\n  if echo.type is email\n  labelThread label=now"
    assert run(steps, **says, reads=["type"])[0]["labels"] == ["now"]
    assert "Refused" in run(steps, **says)[0]["log"][0]  # it wasn't given the type
    says = {"reply": lambda _: {"label": {"id": "email"}}}
    assert "Refused" in run(steps, **says, reads=["type"])[0]["log"][0]


@pytest.mark.parametrize(
    "result",
    [
        {"labels": [{"id": "lb_family"}]},  # not a label it was given
        {"labels": {}},
        {"labels": "lb_family"},
        {"label": {"id": "now", "place": "trash"}},
        {"label": {"id": ["now"]}},
        {"label": {"label": "now"}},
        {"label": ["now"]},
    ],
)
def test_what_isnt_quite_an_id_is_refused(result):
    steps = (
        "  run echo message=trigger.message label=now\n"
        "  if echo.labels missing\n"
        "  labelThread label=echo.label"
    )
    assert "Refused: " in nothing_happened(steps, reply=lambda _: result)["log"][0]


def test_text_is_kept_back_when_a_wrong_argument_stopped_the_module():
    steps = (
        '  run echo message=trigger.message label="x"\n'
        "  if echo.words exists\n"
        "  summariseThread summariser=none"
    )
    assert run(steps)[0]["summary"] == "none"


# --- text from a message ---


def test_text_in_the_rule_itself_isnt_an_id_either():
    row = nothing_happened('  labelThread label="now"\n  joinThread thread="now"')
    assert (row["rules"], row["log"]) == (["Join", "Summarise", "Notify", "No place yet"], [])


@pytest.mark.parametrize("subject", ["now", "th_backups", "none", "next-step", '{"id": "now"}'])
def test_text_from_a_message_is_never_an_id(subject):
    steps = "  run message message=trigger.message\n" + "\n".join(
        f"  {step}=message.subject"
        for step in (
            "joinThread thread",
            "labelThread label",
            "moveThread place",
            "moveThreadLater hours=1 place",
            'addMessage text="x" type',
            "finishMessages rule",
            "summariseThread summariser",
        )
    )
    nothing_happened(steps, subject=subject)


def test_nor_when_it_goes_through_a_module():
    for reply in (lambda args: args, lambda _: {"thread": {"id": "now"}, "place": {"id": "now"}}):
        row = nothing_happened(
            "  run message message=trigger.message\n"
            "  run echo message=trigger.message thread=message.subject\n"
            "  joinThread thread=echo.thread\n"
            "  moveThread place=echo.place",
            reply=reply,
            subject="now",
        )
        assert "wrong kind" in row["log"][0]
    # Passed as text, which is allowed, and then handed back as an ID.
    row = nothing_happened(
        (
            "  run message message=trigger.message\n"
            "  run echo message=trigger.message words=message.subject\n"
            "  joinThread thread=echo.thread"
        ),
        reply=lambda args: {"thread": {"id": args["words"]}},
        subject="now",
    )
    assert "Refused" in row["log"][0]


def test_text_from_a_message_is_never_the_key_of_a_tag():
    """A key is plain text, so this is the one place where text could pass for what you wrote."""
    row = nothing_happened(
        "  run message message=trigger.message\n"
        "  tagThread value=message.from key=message.subject\n"
        "  run taggedThread key=message.subject value=message.from\n"
        "  joinThread thread=taggedThread.thread",
        subject="my.parcel",
    )
    assert "taggedThread: an argument is of the wrong kind" in row["log"][0]


def test_not_solved_an_if_that_compares_two_kinds_can_hold():
    """The handler sees two equal IDs. `check` refuses the rule, and nothing else would."""
    steps = "  run thread thread=now\n  run echo message=trigger.message label=now\n"
    steps += "  if thread.place is echo.label\n  joinThread thread=now"
    assert run(steps)[0]["thread"] == "now"
