"""An ID is written `{"id": …}` whatever it is the ID of. So these check, while the rules run, that
one of the wrong kind does nothing, and that text never becomes one. `check` refuses nearly all of
these rules. Core doesn't rely on that."""

import pytest

from rulespike.build import READ, do, later, pick, ref, rule, run, when
from rulespike.modules import module, parts
from rulespike.walks import SHOP, Walk

KINDS = {"thread": "thread", "label": "label", "place": "place", "type": "type", "words": "text"}
KINDS["thread"] = parts("thread", "id") | {"needed": False}
VALUES = KINDS | {"thread": "thread", "labels": "labels"}


def after(steps, reply=lambda args: args, subject="Hello", reads=("subject",)):
    """One message through one rule. There is a label and a thread called `now`, and a label called
    `trash`, just as there are places. The `echo` plugin hands back its arguments, or `reply`."""

    def echo(args, answers):
        return {"result": reply({k: v for k, v in args.items() if k != "message"})}

    plugin = module(echo, VALUES, KINDS | {"message": parts("message", *reads)}, plugin=True)
    walk = Walk("", yours=[rule("r", *steps)], replace=[plugin])
    rest = [step for step in steps if step.get("do") != "joinThread"]
    if len(rest) < len(steps):
        # If its join finds nothing, it has no thread to act on. Below "Join" the rest has one.
        below = [one["id"] for one in walk.core.rules].index("join") + 1
        walk.core.rules[below:below] = [rule("rest", *rest)] if rest else []
    walk.core.labels |= {"now", "trash"}
    walk.core.new_thread("now", "now")
    row = walk.mail("", SHOP, subject)
    thread = walk.core.threads[row["thread"]]
    return row | {"timer": thread["time"]}, thread["tags"]


def nothing_happened(steps, **more):
    row, tags = after(steps, **more)
    assert row["thread"] not in ("now", "th_backups")
    assert (row["place"], row["labels"], row["todo"]) == ("inbox", [], [])
    assert (row["summary"], row["timer"], tags) == ("standard", None, set())
    return row


# --- an ID of the wrong kind ---


def test_a_label_and_a_place_with_the_same_id_stay_apart():
    """The control: each works where it belongs."""
    row, _ = after([do("labelThread", label=pick("trash"))])
    assert (row["place"], row["labels"]) == ("inbox", ["trash"])
    row, _ = after([do("moveThread", place=pick("trash"))])
    assert (row["place"], row["labels"]) == ("trash", [])
    row, _ = after(
        [
            run("echo", message=ref("trigger.message"), label=pick("trash")),
            do("labelThread", label=ref("echo.label")),
        ]
    )
    assert (row["place"], row["labels"]) == ("inbox", ["trash"])


def test_a_place_isnt_a_thread_or_a_label_even_when_one_has_its_id():
    row, tags = after(
        [
            do("moveThread", place=pick("now")),
            run("thread", thread=pick("now")),
            do("joinThread", thread=ref("thread.place")),
            do("labelThread", label=ref("thread.place")),
            do("tagThread", value=ref("thread.place")),
            do("addMessage", type=pick("next-step"), text=ref("thread.place")),
        ]
    )
    assert row["thread"] != "now"
    assert (row["place"], row["labels"], row["todo"], tags) == ("now", [], [], set())


@pytest.mark.parametrize(
    "steps",
    [
        [
            run("echo", message=ref("trigger.message"), label=pick("trash")),
            do("moveThread", place=ref("echo.label")),
        ],
        [
            run("echo", message=ref("trigger.message"), label=pick("now")),
            do("joinThread", thread=ref("echo.label")),
        ],
        [
            run("echo", message=ref("trigger.message"), thread=pick("now")),
            do("labelThread", label=ref("echo.thread")),
        ],
        [
            run("echo", message=ref("trigger.message"), label=pick("text")),
            do("summariseThread", summariser=ref("echo.label"), text="x"),
        ],
        [
            run("echo", message=ref("trigger.message"), label=pick("next-step")),
            do("addMessage", type=ref("echo.label"), text="x"),
        ],
        [
            run("contacts", email=ref("message.from")),
            do("labelThread", label=ref("contacts.labels")),
        ],
        [run("contacts", email=ref("message.from")), do("tagThread", value=ref("contacts.labels"))],
    ],
)
def test_a_modules_id_goes_only_where_its_manifest_says(steps):
    nothing_happened([READ, *steps])


@pytest.mark.parametrize(
    "step",
    [
        [do("joinThread", thread=pick("inbox"))],
        [do("labelThread", label=pick("inbox"))],
        [do("labelThread", label=pick("r"))],
        [do("moveThread", place=pick("lb_family"))],
        [*later("lb_family", 1)],
        [do("addMessage", type=pick("now"), text="x")],
        [do("finishMessages", rule=pick("now"))],
        [do("summariseThread", summariser=pick("now"))],
    ],
)
def test_a_picked_id_of_the_wrong_kind_finds_nothing(step):
    assert nothing_happened([*step])["log"] == []


def test_a_module_cant_turn_an_id_into_another_kind():
    """Neither by its answer, nor by a rule that passes the ID on under another name."""
    swaps = nothing_happened(
        [
            run("echo", message=ref("trigger.message"), label=pick("trash")),
            do("moveThread", place=ref("echo.place")),
        ],
        reply=lambda args: {"place": args["label"]},
    )
    assert "Refused" in swaps["log"][0]
    passed_on = nothing_happened(
        [
            run("echo", message=ref("trigger.message"), label=pick("trash")),
            run("echo", "again", message=ref("trigger.message"), place=ref("echo.label")),
            do("moveThread", place=ref("again.place")),
        ]
    )
    assert "echo: an argument is of the wrong kind" in passed_on["log"][0]


def test_an_id_is_never_text():
    for reply in ({"words": {"id": "now"}}, {"words": ["now"]}):
        row = nothing_happened(
            [run("echo", message=ref("trigger.message")), do("tagThread", value=ref("echo.words"))],
            reply=lambda _, r=reply: r,
        )
        assert "Refused" in row["log"][0]
    assert (
        "wrong kind"
        in nothing_happened([run("echo", message=ref("trigger.message"), words=pick("now"))])[
            "log"
        ][0]
    )


def test_a_message_type_is_an_id_that_core_gives():
    for says, labels in ((pick("email"), ["now"]), ("email", [])):
        steps = [READ, when("message.type", "is", says), do("labelThread", label=pick("now"))]
        assert after(steps)[0]["labels"] == labels
    says = {"reply": lambda _: {"type": {"id": "email"}}}
    steps = [
        run("echo", message=ref("trigger.message")),
        when("echo.type", "is", pick("email")),
        do("labelThread", label=pick("now")),
    ]
    assert after(steps, **says, reads=["type"])[0]["labels"] == ["now"]
    assert "Refused" in after(steps, **says)[0]["log"][0]  # it wasn't given the type
    says = {"reply": lambda _: {"label": {"id": "email"}}}
    assert "Refused" in after(steps, **says, reads=["type"])[0]["log"][0]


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
    steps = [
        run("echo", message=ref("trigger.message"), label=pick("now")),
        when("echo.labels", "missing"),
        do("labelThread", label=ref("echo.label")),
    ]
    assert "Refused: " in nothing_happened(steps, reply=lambda _: result)["log"][0]


def test_text_is_kept_back_when_a_wrong_argument_stopped_the_module():
    steps = [
        run("echo", message=ref("trigger.message"), label="x"),
        when("echo.words", "exists"),
        do("summariseThread", summariser=pick("none")),
    ]
    assert after(steps)[0]["summary"] == "none"


# --- text from a message ---


def test_text_in_the_rule_itself_isnt_an_id_either():
    row = nothing_happened([do("labelThread", label="now"), do("joinThread", thread="now")])
    assert (row["rules"], row["log"]) == (["Join", "Summarise", "Notify", "No place yet"], [])


@pytest.mark.parametrize("subject", ["now", "th_backups", "none", "next-step", '{"id": "now"}'])
def test_text_from_a_message_is_never_an_id(subject):
    said = ref("message.subject")
    steps = [
        READ,
        do("joinThread", thread=said),
        do("labelThread", label=said),
        do("moveThread", place=said),
        do("setTimer", at=ref("trigger.now"), next=said),
        do("addMessage", text="x", type=said),
        do("finishMessages", rule=said),
        do("summariseThread", summariser=said),
    ]
    nothing_happened(steps, subject=subject)


def test_nor_when_it_goes_through_a_module():
    for reply in (lambda args: args, lambda _: {"thread": {"id": "now"}, "place": {"id": "now"}}):
        row = nothing_happened(
            [
                READ,
                run("echo", message=ref("trigger.message"), thread=ref("message.subject")),
                do("joinThread", thread=ref("echo.thread")),
                do("moveThread", place=ref("echo.place")),
            ],
            reply=reply,
            subject="now",
        )
        assert "wrong kind" in row["log"][0]
    # Passed as text, which is allowed, and then handed back as an ID.
    row = nothing_happened(
        (
            [
                READ,
                run("echo", message=ref("trigger.message"), words=ref("message.subject")),
                do("joinThread", thread=ref("echo.thread")),
            ]
        ),
        reply=lambda args: {"thread": {"id": args["words"]}},
        subject="now",
    )
    assert "Refused" in row["log"][0]


def test_text_from_a_message_is_never_the_key_of_a_tag():
    """A key is plain text, so this is the one place where text could pass for what you wrote."""
    row = nothing_happened(
        [
            READ,
            do("tagThread", value=ref("message.from"), key=ref("message.subject")),
            run("taggedThread", key=ref("message.subject"), value=ref("message.from")),
            do("joinThread", thread=ref("taggedThread.thread")),
        ],
        subject="my.parcel",
    )
    assert "taggedThread: an argument is of the wrong kind" in row["log"][0]


def test_not_solved_an_if_that_compares_two_kinds_can_hold():
    """The handler sees two equal IDs. `check` refuses the rule, and nothing else would."""
    steps = [
        run("thread", thread=pick("now")),
        run("echo", message=ref("trigger.message"), label=pick("now")),
        when("thread.place", "is", ref("echo.label")),
        do("joinThread", thread=pick("now")),
    ]
    assert after(steps)[0]["thread"] == "now"
