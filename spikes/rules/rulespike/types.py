"""The types of message a rule can name. Core goes by the flags, and names no type itself. And the
triggers: what a rule's `when` can be, each with a list of its own."""

ARRIVES, PRE_SEND, SAVED = ("message.arrives", "message.preSend", "message.saved")
TIME = "time.comes"  # for a thread. The others are for a message
# What each gives its rules to start from, with its kind. All else comes from a `run`.
MESSAGE = {"message": "message", "today": "date"}
TRIGGERS = {ARRIVES: MESSAGE, PRE_SEND: MESSAGE, SAVED: MESSAGE}
TRIGGERS |= {TIME: {"thread": "thread", "today": "date"}}

TYPES = {
    "email": {"sends": True, "private": False, "untilDone": False},
    "next-step": {"sends": False, "private": True, "untilDone": True},
    "note": {"sends": False, "private": True, "untilDone": False},
}


def can_add(message_type):
    """A rule adds only what nobody else sees, and never sends anything. An unknown type is no."""
    flags = TYPES.get(message_type, {"sends": True, "private": False})
    return flags["private"] and not flags["sends"]
