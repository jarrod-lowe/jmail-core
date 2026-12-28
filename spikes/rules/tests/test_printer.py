"""The text form of a rule. It is only printed: a rule is JSON, and nothing reads the text."""

from rulespike.build import READ, STOP, do, on, pick, ref, rule, run, when
from rulespike.printer import show
from rulespike.types import PRE_SEND


def test_each_kind_of_step_and_value():
    rules = [
        rule(
            "a",
            READ,
            run("contacts", "who", email=ref("message.from")),
            when("message.subject", "contains", "sale", 'the "end"'),
            when("message.toCount", "atLeast", 10),
            when("message.thread", "exists"),
            when("message.read", "is", False),
            do("notify", phone=True),
            STOP,
            description="Why.\nAnd more.",
        ),
        rule("b", do("labelThread", label=pick("lb_x")), name="Second", enabled=False),
    ]
    assert show(rules).strip().split("\n") == [
        'rule a "A"',
        "  | Why.",
        "  | And more.",
        "  run message message=trigger.message",
        "  run contacts as who email=message.from",
        '  if message.subject contains ["sale", "the \\"end\\""]',
        "  if message.toCount atLeast 10",
        "  if message.thread exists",
        "  if message.read is false",
        "  notify message=trigger.message phone=true",
        "  stop",
        "",
        'rule b "Second" off',
        "  run message message=trigger.message",
        "  labelThread thread=message.thread label=lb_x",
    ]


def test_several_ids_are_a_list_too():
    text = show([rule("a", when("thread.place", "is", pick("trash"), pick("spam")))])
    assert text.endswith('  if thread.place is ["trash", "spam"]')


def test_the_trigger_is_said_once_and_not_for_mail_that_arrives():
    text = show([rule("a"), *on(PRE_SEND, rule("b"), rule("c"))])
    assert [line for line in text.split("\n") if line] == [
        'rule a "A"',
        "when message.preSend",
        'rule b "B"',
        'rule c "C"',
    ]
