"""The types of message a rule can name. Core goes by the flags, and names no type itself. And the
triggers: what a rule's `when` can be, each with a list of its own."""

ARRIVES, PRE_SEND, SAVED = ("message.arrives", "message.preSend", "message.saved")
TIME = "time.comes"  # for a thread. The others are for a message
TRIGGERS = (ARRIVES, PRE_SEND, SAVED, TIME)

TYPES = {
    "email": {"sends": True, "private": False, "untilDone": False},
    "next-step": {"sends": False, "private": True, "untilDone": True},
    "note": {"sends": False, "private": True, "untilDone": False},
}


def can_add(message_type):
    """A rule adds only what nobody else sees, and never sends anything. An unknown type is no."""
    flags = TYPES.get(message_type, {"sends": True, "private": False})
    return flags["private"] and not flags["sends"]
