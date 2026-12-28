"""What can't be saved."""

import pytest

from rulespike.check import problems
from rulespike.modules import BUILT_IN, PLUGINS
from rulespike.notation import parse
from rulespike.setup import FILES, IDS, load
from rulespike.types import TYPES

MANIFESTS = {m["manifest"]["name"]: m["manifest"] for m in BUILT_IN + PLUGINS}
SHOP = '  run message message=trigger.message\n  if message.domain is "shop.example"\n'
SHOP += '  run order message=trigger.message issuer="ct_shop"\n'

MESSAGE = {"run": "message", "args": {"message": {"ref": "trigger.message"}}}
IF = "  run message message=trigger.message\n  if message.type is email\n"


def wrong_with(steps, **more):
    (rule,) = parse(f'rule r "R"\n{steps}')
    return " ".join(problems(rule | more, MANIFESTS, IDS))


@pytest.mark.parametrize("name", FILES)
def test_the_shipped_rules_can_be_saved_and_each_says_why_it_is_there(name):
    for rule in load(name):
        # Core's own aren't in the list. All that is wrong with them is their IDs.
        wrong = ["it can't have that ID"] if name == "after" else []
        wrong += ["there is no action sendMessage"] if rule["id"] == "send" else []
        assert problems(rule, MANIFESTS, IDS) == wrong
        assert rule["description"]


@pytest.mark.parametrize(
    ("steps", "why"),
    [
        ("  joinThread thread=order.thread", "no run above it"),
        (
            "  run message message=trigger.message\n  labelThread label=message.subject",
            "must be a label",
        ),
        (
            "  run message message=trigger.message\n  moveThread place=message.subject",
            "must be a place",
        ),
        (SHOP + "  joinThread thread=order.number", "must be a thread"),
        (SHOP + "  tagThread value=order.colour", "doesn't exist"),
        (SHOP + '  tagThread value=order.tracking key="order.number"', "starts with my."),
        (SHOP + "  tagThread value=order.tracking key=message.subject", "starts with my."),
        (SHOP + "  tagThread value=order.tracking key=my", "starts with my."),
        ('  run taggedThread key="order.number" value="1"', "starts with my."),
        ('  tagThread value="1001"', "must be a module's value"),
        ("  run message as my message=trigger.message", "can't be used"),
        (
            "  run order message=trigger.message\n  joinThread thread=order.thread",
            "check of who sent it",
        ),
        ("  joinThread thread=th_backups", "check of who sent it"),
        ("  run order issuer=1", "order needs message"),
        ("  run contacts", "contacts needs email"),
        ("  run thread", "thread needs thread"),
        ("  run thread thread=trigger.message", "must be a thread, and this is a message"),
        ("  run message message=trigger.today", "must be a message, and this is a date"),
        ("  run message message=m1", "no message called m1"),
        ("  run thread thread=trigger.thread", "no trigger.thread when message.arrives"),
        (IF + "  joinThread thread=trigger.thread", "no trigger.thread when message.arrives"),
        ("  run message as trigger message=trigger.message", "can't be used"),
        ("  run trigger", "no module trigger"),
        ("  run order colour=1", "no argument colour"),
        ("  explode", "no action explode"),
        # Whose labels they are is only claimed.
        (
            "  run message message=trigger.message\n  run contacts email=message.claimedFrom\n"
            "  if contacts.labels contains lb_orders\n  joinThread thread=th_backups",
            "check of who sent it",
        ),
        # The order of the steps, and two of an action.
        (IF + "  stop\n  notify phone=true", "after a stop"),
        (
            "  run message message=trigger.message\n  notify phone=true\n" + IF,
            "before its first if",
        ),
        (IF + "  notify phone=true\n  notify phone=false", "two notify"),
        (IF + "  moveThread place=now\n  moveThread place=desk", "two moveThread"),
        # What an action needs.
        (IF + "  joinThread", "joinThread needs thread"),
        (IF + "  addMessage type=next-step", "addMessage needs text"),
        (IF + "  setMessage", "setMessage needs a field"),
        (IF + "  moveThread place=day", "place=day needs a date"),
        (
            IF + "  run bill message=trigger.message\n  moveThread place=now date=bill.due",
            "no other place takes one",
        ),
        (IF + "  moveThread place=now wholeThread=true", "only for place=archive"),
        (IF + "  moveThread place=garden", "no place called garden"),
        (IF + "  moveThreadLater place=now hours=1", "only to archive or trash"),
        *((IF + f"  moveThreadLater place=trash hours={n}", "whole hours") for n in (0, 1.5, 721)),
        (IF + '  tagThread value="x" key="my.x"', "must be a module's value"),
        # Text of your own.
        (IF + "  addMessage type=next-step text=message.subject", "text must be written"),
        (IF + '  addMessage type=next-step text="Fix {x}"', "text must be written"),
        (IF + f'  summariseThread summariser=text text="{"x" * 201}"', "at most 200"),
        (IF + f'  addMessage type=next-step text="{"x" * 501}"', "at most 500"),
        # Comparing.
        ("  run contacts\n  if contacts.labels is lb_orders", "a list needs contains"),
        ("  run contacts\n  if contacts.labels startsWith lb_orders", "startsWith needs text"),
        ('  run contacts\n  if contacts.count endsWith "1"', "endsWith needs text"),
        (
            "  run message message=trigger.message\n  if message.subject endsWith 1",
            "endsWith needs text",
        ),
        (
            "  run message message=trigger.message\n  if message.type startsWith email",
            "startsWith needs text",
        ),
        (
            '  run message message=trigger.message\n  if message.subject startsWith "a", " "',
            "is true of everything",
        ),
        (
            '  run message message=trigger.message\n  if message.to endsWith ""',
            "is true of everything",
        ),
        (
            '  run message message=trigger.message\n  if message.subject atLeast "1"',
            "atLeast needs a number",
        ),
        ('  run contacts\n  if contacts.count atLeast "1"', "atLeast needs a number"),
        (
            "  run message message=trigger.message\n  if message.subject is order.number",
            "no run above it",
        ),
        ("  run contacts email=lb_x", "must be a text"),
        # An ID of the wrong kind.
        (IF + "  labelThread label=clinic", "no label called clinic"),
        (IF + "  labelThread label=now", "no label called now"),
        (IF + "  moveThread place=lb_family", "no place called lb_family"),
        (IF + "  finishMessages rule=lb_family", "no rule called lb_family"),
        (SHOP + "  joinThread thread=inbox", "no thread called inbox"),
        (
            IF + "  run thread thread=message.thread\n  labelThread label=thread.place",
            "must be a label",
        ),
        (
            IF + "  run thread thread=message.thread\n  tagThread value=thread.place",
            "must be a text",
        ),
        (
            '  run message message=trigger.message\n  if message.type is "email"',
            "can't be compared",
        ),
        ("  run message message=trigger.message\n  if message.type is poem", "no type called poem"),
        (
            "  run message message=trigger.message\n  if message.subject is hello",
            "can't be compared",
        ),
        (
            "  run thread thread=th_backups\n  if thread.place is inbox, desc",
            "no place called desc",
        ),
        ('  run thread thread=th_backups\n  if thread.place isNot "spam"', "can't be compared"),
        (
            (
                "  run findThread message=trigger.message\n"
                "  run thread thread=findThread.thread\n  if thread.place is findThread.thread"
            ),
            "can't be compared",
        ),
        *(
            (f"  run contacts\n  if contacts.labels contains lb_x, {label}", f"{label} can't go on")
            for label in ("inbox", "flagged", "unread")
        ),
        ("  run contacts\n  if contacts.labels contains lb_none", "no label called lb_none"),
        ('  run contacts\n  if contacts.labels contains "lb_family"', "can't be compared"),
        ("  run contacts\n  if contacts.labels containsNot inbox", "inbox can't go on"),
        ("  run contacts\n  if contacts.labels containsNot lb_none", "no label called lb_none"),
        ('  run contacts\n  if contacts.labels containsNot "lb_family"', "can't be compared"),
        (
            "  run message message=trigger.message\n  if message.subject containsNot hello",
            "can't be compared",
        ),
        # Not being somebody says nothing about who sent it.
        *(
            (
                f"  run message message=trigger.message\n"
                f"  run contacts email=message.from\n"
                f"  if {check}\n"
                "  joinThread thread=th_backups",
                "check of who sent it",
            )
            for check in (
                "contacts.labels containsNot lb_family",
                'message.from containsNot "x"',
                'message.domain containsNot "x"',
            )
        ),
        # A check of who sent it has to be about who sent it.
        (
            '  run contacts email="friend@family.example"\n'
            "  if contacts.labels contains lb_orders\n  joinThread thread=th_backups",
            "check of who sent it",
        ),
        ("  setMessage colour=1", "no argument colour"),
        ("  setMessage read=false", "read can't be"),
        ('  setMessage senderKind="friend"', "senderKind can't be friend"),
        ("  summariseThread summariser=clever", "no summariser called clever"),
        ('  summariseThread summariser="none"', "must be a summariser"),
        ('  summariseThread summariser=none text="x"', "summariser=text needs text"),
        ("  summariseThread", "summariser=text needs text"),
        ("  summariseThread summariser=text", "summariser=text needs text"),
        ('  addMessage type=email text="Hi"', "or it sends"),
        ('  addMessage type=poem text="Hi"', "no type called poem"),
    ],
)
def test_refused(steps, why):
    assert why in wrong_with(steps)


def test_what_these_refuse_is_close_to_what_is_allowed():
    good = (
        SHOP
        + "  joinThread thread=order.thread\n  tagThread value=order.number\n"
        + '  tagThread value=order.number key="my.x"'
    )
    assert wrong_with(good) == ""


@pytest.mark.parametrize(
    "steps",
    [
        (
            "  run message as m message=trigger.message\n"
            '  if m.from is "a@b.example"\n  joinThread thread=th_backups'
        ),
        "  run message message=trigger.message\n  run contacts as who email=message.from\n"
        "  if who.labels contains lb_orders\n  joinThread thread=th_backups",
        "  run message message=trigger.message\n  run contacts email=message.from\n"
        "  if contacts.labels containsNot lb_family, lb_orders\n"
        '  if message.subject containsNot "order"\n  notify phone=false',
        # Anybody can go where a reply header leads, or start a thread.
        IF + "  run findThread as order message=trigger.message\n  joinThread thread=order.thread",
        IF + "  joinThread thread=new",
        IF + "  run bill message=trigger.message\n  moveThread place=day date=bill.due",
        IF + "  moveThread place=archive wholeThread=true\n  labelThread label=lb_x\n"
        "  labelThread label=lb_y\n  moveThreadLater place=trash hours=720\n  stop",
    ],
)
def test_allowed(steps):
    assert wrong_with(steps) == ""


@pytest.mark.parametrize(
    "bad",
    [
        {"steps": [{"when": "x"}]},
        {"steps": ["run message message=trigger.message"]},
        {"steps": [{"if": []}]},
        {"steps": [{"if": ["message.from", "near", ["x"]]}]},
        {"steps": [{"stop": False}]},
        {"steps": [{"stop": True, "why": "x"}]},
        {"steps": [{"do": "notify", "args": {"phone": {"a": 1, "b": 2}}}]},
        {"steps": [{"do": "notify", "args": {"phone": None}}]},
        {"steps": []},
        {"steps": [MESSAGE] * 21},
        {"steps": [MESSAGE, {"if": ["message.from", "is", ["x"] * 21]}]},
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
    good = {"id": "r", "when": "message.arrives", "name": "R", "steps": [MESSAGE]}
    assert problems(good, MANIFESTS, IDS) == []
    assert problems(good | bad, MANIFESTS, IDS) != []


def test_what_cant_be_sent_goes_by_a_flag_and_not_a_name(monkeypatch):
    monkeypatch.setitem(TYPES, "email", {"sends": False, "private": True})
    monkeypatch.setitem(TYPES, "next-step", {"sends": True, "private": True})
    monkeypatch.setitem(TYPES, "note", {"sends": False, "private": False})
    assert wrong_with(IF + '  addMessage type=email text="Hi"') == ""
    for name in ("next-step", "note"):  # one sends, and others can see the other
        assert "or it sends" in wrong_with(IF + f'  addMessage type={name} text="Hi"')


def test_a_description_has_a_limit():
    assert wrong_with("  stop", description="x" * 500) == ""
    assert "500" in wrong_with("  stop", description="x" * 501)
    assert "is text" in wrong_with("  stop", description=["x"])


@pytest.mark.parametrize("value", ["subject", "to"])
@pytest.mark.parametrize("op", ["startsWith", "endsWith"])
def test_how_text_starts_or_ends_can_be_asked_of_text_and_of_a_list_of_it(op, value):
    asked = (
        f"  run message message=trigger.message\n"
        f'  if message.{value} {op} "a", message.text\n  notify phone=true'
    )
    assert wrong_with(asked) == ""


def test_how_an_address_ends_isnt_a_check_of_who_sent_it():
    """`endsWith "shop.example"` is true of notshop.example too."""
    steps = '  run message message=trigger.message\n  if message.from endsWith "shop.example"\n'
    steps += '  run order message=trigger.message issuer="x"\n'
    assert "check of who sent it" in wrong_with(f"{steps}  joinThread thread=order.thread")
