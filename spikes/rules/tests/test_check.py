"""What can't be saved."""

import pytest

from rulespike.build import READ, STOP, do, pick, ref, rule, run, when
from rulespike.check import problems
from rulespike.modules import BUILT_IN, PLUGINS
from rulespike.setup import FILES, IDS, load
from rulespike.types import TYPES

MANIFESTS = {m["manifest"]["name"]: m["manifest"] for m in BUILT_IN + PLUGINS}
SHOP = [
    READ,
    when("message.domain", "is", "shop.example"),
    run("order", message=ref("trigger.message"), issuer="ct_shop"),
]

IF = [READ, when("message.type", "is", pick("email"))]


def wrong_with(steps, **more):
    return " ".join(problems(rule("r", *steps, **more), MANIFESTS, IDS))


@pytest.mark.parametrize("name", FILES)
def test_the_shipped_rules_can_be_saved_and_each_says_why_it_is_there(name):
    for one in load(name):
        # Core's own aren't in the list. All that is wrong with them is their IDs.
        wrong = ["it can't have that ID"] if name == "after" else []
        wrong += ["there is no action sendMessage"] if one["id"] == "send" else []
        assert problems(one, MANIFESTS, IDS) == wrong
        assert one["description"]


@pytest.mark.parametrize(
    ("steps", "why"),
    [
        ([do("joinThread", thread=ref("order.thread"))], "no run above it"),
        (
            [READ, do("labelThread", label=ref("message.subject"))],
            "must be a label",
        ),
        (
            [READ, do("moveThread", place=ref("message.subject"))],
            "must be a place",
        ),
        ([*SHOP, do("joinThread", thread=ref("order.number"))], "must be a thread"),
        ([*SHOP, do("tagThread", value=ref("order.colour"))], "doesn't exist"),
        (
            [*SHOP, do("tagThread", value=ref("order.tracking"), key="order.number")],
            "starts with my.",
        ),
        (
            [*SHOP, do("tagThread", value=ref("order.tracking"), key=ref("message.subject"))],
            "starts with my.",
        ),
        ([*SHOP, do("tagThread", value=ref("order.tracking"), key=pick("my"))], "starts with my."),
        ([run("taggedThread", key="order.number", value="1")], "starts with my."),
        ([do("tagThread", value="1001")], "must be a module's value"),
        ([run("message", "my", message=ref("trigger.message"))], "can't be used"),
        ([run("order", issuer=1)], "order needs message"),
        ([run("contacts")], "contacts needs email"),
        ([run("thread")], "thread needs thread"),
        ([run("thread", thread=ref("trigger.message"))], "must be a thread, and this is a message"),
        ([run("message", message=ref("trigger.today"))], "must be a message, and this is a date"),
        ([run("message", message=pick("m1"))], "no message called m1"),
        ([run("thread", thread=ref("trigger.thread"))], "no trigger.thread when message.arrives"),
        (
            [*IF, do("joinThread", thread=ref("trigger.thread"))],
            "no trigger.thread when message.arrives",
        ),
        ([run("message", "trigger", message=ref("trigger.message"))], "can't be used"),
        ([run("trigger")], "no module trigger"),
        ([run("order", colour=1)], "no argument colour"),
        ([do("explode")], "no action explode"),
        # The order of the steps, and two of an action.
        ([*IF, STOP, do("notify", phone=True)], "after a stop"),
        (
            [READ, do("notify", phone=True), *IF],
            "before its first if",
        ),
        ([*IF, do("notify", phone=True), do("notify", phone=False)], "two notify"),
        (
            [*IF, do("moveThread", place=pick("now")), do("moveThread", place=pick("desk"))],
            "two moveThread",
        ),
        # What an action needs.
        ([*IF, do("joinThread")], "joinThread needs thread"),
        ([*IF, do("addMessage", type=pick("next-step"))], "addMessage needs text"),
        ([*IF, do("setMessage")], "setMessage needs a field"),
        ([*IF, do("moveThread", place=pick("day"))], "place=day needs a date"),
        (
            [
                *IF,
                run("bill", message=ref("trigger.message")),
                do("moveThread", place=pick("now"), date=ref("bill.due")),
            ],
            "no other place takes one",
        ),
        (
            [*IF, do("moveThread", place=pick("archive"), wholeThread=True)],
            "no argument wholeThread",
        ),
        ([*IF, do("moveThread", place=pick("garden"))], "no place called garden"),
        ([*IF, do("moveThreadLater", place=pick("now"), hours=1)], "only to archive or trash"),
        *(
            ([*IF, do("moveThreadLater", place=pick("trash"), hours=n)], "whole hours")
            for n in (0, 1.5, 721)
        ),
        ([*IF, do("tagThread", value="x", key="my.x")], "must be a module's value"),
        # Text of your own.
        (
            [*IF, do("addMessage", type=pick("next-step"), text=ref("message.subject"))],
            "text must be written",
        ),
        ([*IF, do("addMessage", type=pick("next-step"), text="Fix {x}")], "text must be written"),
        ([*IF, do("summariseThread", summariser=pick("text"), text="x" * 201)], "at most 200"),
        ([*IF, do("addMessage", type=pick("next-step"), text="x" * 501)], "at most 500"),
        # Comparing.
        (
            [run("contacts"), when("contacts.labels", "is", pick("lb_orders"))],
            "a list needs contains",
        ),
        (
            [run("contacts"), when("contacts.labels", "startsWith", pick("lb_orders"))],
            "startsWith needs text",
        ),
        ([run("contacts"), when("contacts.count", "endsWith", "1")], "endsWith needs text"),
        (
            [READ, when("message.subject", "endsWith", 1)],
            "endsWith needs text",
        ),
        (
            [READ, when("message.type", "startsWith", pick("email"))],
            "startsWith needs text",
        ),
        (
            [READ, when("message.subject", "startsWith", "a", " ")],
            "is true of everything",
        ),
        (
            [READ, when("message.to", "endsWith", "")],
            "is true of everything",
        ),
        (
            [READ, when("message.subject", "atLeast", "1")],
            "atLeast needs a number",
        ),
        ([run("contacts"), when("contacts.count", "atLeast", "1")], "atLeast needs a number"),
        (
            [READ, when("message.subject", "is", ref("order.number"))],
            "no run above it",
        ),
        ([run("contacts", email=pick("lb_x"))], "must be a text"),
        # An ID of the wrong kind.
        ([*IF, do("labelThread", label=pick("clinic"))], "no label called clinic"),
        ([*IF, do("labelThread", label=pick("now"))], "no label called now"),
        ([*IF, do("moveThread", place=pick("lb_family"))], "no place called lb_family"),
        ([*IF, do("finishMessages", rule=pick("lb_family"))], "no rule called lb_family"),
        ([*SHOP, do("joinThread", thread=pick("inbox"))], "no thread called inbox"),
        (
            [
                *IF,
                run("thread", thread=ref("message.thread")),
                do("labelThread", label=ref("thread.place")),
            ],
            "must be a label",
        ),
        (
            [
                *IF,
                run("thread", thread=ref("message.thread")),
                do("tagThread", value=ref("thread.place")),
            ],
            "must be a text",
        ),
        (
            [READ, when("message.type", "is", "email")],
            "can't be compared",
        ),
        ([READ, when("message.type", "is", pick("poem"))], "no type called poem"),
        (
            [READ, when("message.subject", "is", pick("hello"))],
            "can't be compared",
        ),
        (
            [
                run("thread", thread=pick("th_backups")),
                when("thread.place", "is", pick("inbox"), pick("desc")),
            ],
            "no place called desc",
        ),
        (
            [run("thread", thread=pick("th_backups")), when("thread.place", "isNot", "spam")],
            "can't be compared",
        ),
        (
            (
                [
                    run("findThread", message=ref("trigger.message")),
                    run("thread", thread=ref("findThread.thread")),
                    when("thread.place", "is", ref("findThread.thread")),
                ]
            ),
            "can't be compared",
        ),
        *(
            (
                [run("contacts"), when("contacts.labels", "contains", pick("lb_x"), pick(label))],
                f"{label} can't go on",
            )
            for label in ("inbox", "flagged", "unread")
        ),
        (
            [run("contacts"), when("contacts.labels", "contains", pick("lb_none"))],
            "no label called lb_none",
        ),
        ([run("contacts"), when("contacts.labels", "contains", "lb_family")], "can't be compared"),
        (
            [run("contacts"), when("contacts.labels", "containsNot", pick("inbox"))],
            "inbox can't go on",
        ),
        (
            [run("contacts"), when("contacts.labels", "containsNot", pick("lb_none"))],
            "no label called lb_none",
        ),
        (
            [run("contacts"), when("contacts.labels", "containsNot", "lb_family")],
            "can't be compared",
        ),
        (
            [READ, when("message.subject", "containsNot", pick("hello"))],
            "can't be compared",
        ),
        ([do("setMessage", colour=1)], "no argument colour"),
        ([do("setMessage", read=False)], "read can't be"),
        ([do("setMessage", senderKind="friend")], "senderKind can't be friend"),
        ([do("summariseThread", summariser=pick("clever"))], "no summariser called clever"),
        ([do("summariseThread", summariser="none")], "must be a summariser"),
        ([do("summariseThread", summariser=pick("none"), text="x")], "summariser=text needs text"),
        ([do("summariseThread")], "summariser=text needs text"),
        ([do("summariseThread", summariser=pick("text"))], "summariser=text needs text"),
        ([do("addMessage", type=pick("email"), text="Hi")], "or it sends"),
        ([do("addMessage", type=pick("poem"), text="Hi")], "no type called poem"),
    ],
)
def test_refused(steps, why):
    assert why in wrong_with(steps)


def test_what_these_refuse_is_close_to_what_is_allowed():
    good = [
        *SHOP,
        do("joinThread", thread=ref("order.thread")),
        do("tagThread", value=ref("order.number")),
        do("tagThread", value=ref("order.number"), key="my.x"),
    ]
    assert wrong_with(good) == ""


@pytest.mark.parametrize(
    "steps",
    [
        (
            [
                run("message", "m", message=ref("trigger.message")),
                when("m.from", "is", "a@b.example"),
                do("joinThread", thread=pick("th_backups")),
            ]
        ),
        [
            READ,
            run("contacts", "who", email=ref("message.from")),
            when("who.labels", "contains", pick("lb_orders")),
            do("joinThread", thread=pick("th_backups")),
        ],
        [
            READ,
            run("contacts", email=ref("message.from")),
            when("contacts.labels", "containsNot", pick("lb_family"), pick("lb_orders")),
            when("message.subject", "containsNot", "order"),
            do("notify", phone=False),
        ],
        # Anybody can go where a reply header leads, or start a thread.
        [
            *IF,
            run("findThread", "order", message=ref("trigger.message")),
            do("joinThread", thread=ref("order.thread")),
        ],
        [*IF, do("joinThread", thread=pick("new"))],
        [
            *IF,
            run("bill", message=ref("trigger.message")),
            do("moveThread", place=pick("day"), date=ref("bill.due")),
        ],
        [
            *IF,
            do("moveThread", place=pick("archive")),
            do("labelThread", label=pick("lb_x")),
            do("labelThread", label=pick("lb_y")),
            do("moveThreadLater", place=pick("trash"), hours=720),
            STOP,
        ],
    ],
)
def test_allowed(steps):
    assert wrong_with(steps) == ""


@pytest.mark.parametrize(
    "bad",
    [
        {"steps": [{"when": "x"}]},
        {"steps": ["run message"]},
        {"steps": [{"if": []}]},
        {"steps": [{"if": ["message.from", "near", ["x"]]}]},
        {"steps": [{"stop": False}]},
        {"steps": [{"stop": True, "why": "x"}]},
        {"steps": [{"do": "notify", "args": {"phone": {"a": 1, "b": 2}}}]},
        {"steps": [{"do": "notify", "args": {"phone": None}}]},
        {"steps": []},
        {"steps": [READ] * 21},
        {"steps": [READ, {"if": ["message.from", "is", ["x"] * 21]}]},
        {"extra": 1},
        {"name": ""},
        {"name": "x" * 81},
        {"id": "Has Spaces"},
        {"id": "you"},
        {"id": "core"},
        {"id": "no-thread"},
        {"id": "no-place"},
        {"id": "not-left-in-trash"},
        {"id": "saved-no-thread"},
        {"id": "true"},
        {"id": "false"},
        {"id": "1st"},
        {"id": "a.b"},
        *(
            {"steps": [{"run": "contacts"}, {"if": ["contacts.labels", "contains", [{"id": bad}]]}]}
            for bad in ("true", "false", "1", "1st", "a.b", "a:b", "", None, ["lb_orders"])
        ),
    ],
)
def test_what_doesnt_fit_the_stored_form_is_refused_and_not_an_error(bad):
    good = {"id": "r", "when": "message.arrives", "name": "R", "steps": [READ]}
    assert problems(good, MANIFESTS, IDS) == []
    assert problems(good | bad, MANIFESTS, IDS) != []


def test_what_cant_be_sent_goes_by_a_flag_and_not_a_name(monkeypatch):
    monkeypatch.setitem(TYPES, "email", {"sends": False, "private": True})
    monkeypatch.setitem(TYPES, "next-step", {"sends": True, "private": True})
    monkeypatch.setitem(TYPES, "note", {"sends": False, "private": False})
    assert wrong_with([*IF, do("addMessage", type=pick("email"), text="Hi")]) == ""
    for name in ("next-step", "note"):  # one sends, and others can see the other
        assert "or it sends" in wrong_with([*IF, do("addMessage", type=pick(name), text="Hi")])


def test_a_description_has_a_limit():
    assert wrong_with([STOP], description="x" * 500) == ""
    assert "500" in wrong_with([STOP], description="x" * 501)
    assert "is text" in wrong_with([STOP], description=["x"])


@pytest.mark.parametrize("value", ["subject", "to"])
@pytest.mark.parametrize("op", ["startsWith", "endsWith"])
def test_how_text_starts_or_ends_can_be_asked_of_text_and_of_a_list_of_it(op, value):
    asked = [
        READ,
        when(f"message.{value}", op, "a", ref("message.text")),
        do("notify", phone=True),
    ]
    assert wrong_with(asked) == ""
