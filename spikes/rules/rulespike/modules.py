"""The modules, built in and plugins. Each is a function of what it is given, and nothing else.

The reading of mail here is as crude as it can be, as the spike isn't about that.
"""

import re
from datetime import datetime, timedelta

from rulespike.exchange import PARTS


def module(run, values, args=(), plugin=False, version=1):
    """`args` has the kind of each argument, or what `needed` or `parts` says of it."""
    args = {k: {"kind": v} if isinstance(v, str) else v for k, v in dict(args).items()}
    manifest = {"name": run.__name__, "version": version, "args": args, "values": values}
    return {"manifest": manifest, "run": run, "plugin": plugin}


def needed(kind):
    """The module isn't called without it."""
    return {"kind": kind, "needed": True}


def parts(kind, *reads):
    """A message or a thread. Only these parts of it are sent."""
    return needed(kind) | {"reads": list(reads)}


def ask(find, by, value):
    return {"find": find, "by": by, "is": value}


def result(**values):
    """Leave out what isn't there: a missing value is not the same as an empty one."""
    return {"result": {k: v for k, v in values.items() if v is not None}}


def words(message):
    return f"{message['subject']}\n{message['text']}"


def find(pattern, message):
    match = re.search(pattern, words(message), re.IGNORECASE)
    return match and match[1]


def thread_from(answers):
    """The first thread that exists. If none does, the new one offered for the first question."""
    found = [a["answer"] for a in answers if a["find"] == "thread"]
    return next((a for a in found if not a["isNew"]), found[0])["thread"] if found else None


TEXT, YES_NO = "text", "yesNo"
WORDS = {"message": parts("message", "subject", "text")}
MORE = ("id", "automatic", "suspect", "sendAnyway", "canSummarise")  # only for core's own

# --- built in ---


def message(args, answers):
    """What it is, and what the rules have done so far: `thread`, once one has joined it,
    and `held`, once one has held a draft. `wantedThread` is the one you wrote it in, if it is still
    there."""
    message = args["message"]
    if not answers:
        return {"questions": [ask("soFar", "message", message["id"])]}
    values = {"canSummarise": True} | {k: v for k, v in message.items() if k != "id"}
    return result(**values, **answers[0]["answer"])


def email(args, answers):
    message = args["message"]
    return result(list=message.get("list")) if message["type"] == {"id": "email"} else result()


def contacts(args, answers):
    if not answers:
        return {"questions": [ask("contact", "email", args["email"])]}
    return result(**answers[0]["answer"])


def findThread(args, answers):
    """Where the newest message that it answers is. An older one can be in another thread."""
    message = args["message"]
    if not answers:
        ids = [*reversed(message.get("references", ())), message["id"]]
        return {"questions": [ask("thread", "message.id", i) for i in ids]}
    thread = thread_from(answers)
    if answers[-1]["find"] == "thread":
        return {"questions": [ask("youWrote", "thread", thread["id"])]}
    return result(thread=thread, youWrote=answers[-1]["answer"])


def taggedThread(args, answers):
    """The thread that a rule tagged with this key and value. Only the user's own keys."""
    if not answers:
        return {"questions": [ask("thread", args["key"], args["value"])]}
    return result(thread=thread_from(answers))


def thread(args, answers):
    """Any thread. The one that the message is in is as the rules above have left it. For a new one,
    `place` is missing until a rule has chosen. `timer` is when its time comes, and `next` where it
    goes then. A MOVE CANCELS BOTH, even one by a rule above, unless a timer is set too.
    `hasUnread` and `hasOpen` leave out this message."""
    return result(**args["thread"])


def dates(args, answers):
    """A time some days or hours from another. From a date, there is only a `day`. Given `now`, it
    says nothing unless that is ahead, and not too far."""
    at = datetime.fromisoformat(args["from"])
    at += timedelta(days=args.get("plusDays", 0) - args.get("daysBefore", 0))
    at += timedelta(hours=args.get("plusHours", 0))
    day, has_time = at.date().isoformat(), "T" in args["from"]
    if "now" in args:
        now = datetime.fromisoformat(args["now"] if has_time else args["now"][:10])
        if not now < at <= now + timedelta(days=args.get("within", 60)):
            return result()
    return result(day=day, time=at.isoformat(timespec="minutes") if has_time else None)


# --- plugins ---


def order(args, answers):
    """Reads shops' and couriers' mail. A number is only unique for whoever issued it, so that is
    part of the value. Tracking numbers are the same for everybody."""
    message = args["message"]
    number, tracking = find(r"\border (\d+)", message), find(r"\b(TRK-\w+)", message)
    number = f"{args['issuer']}/{number}" if number else None
    if not number and not tracking:
        return result(isOrder=False)

    if not answers:
        asks = [("order.number", number), ("order.tracking", tracking)]
        return {"questions": [ask("thread", key, value) for key, value in asks if value]}
    thread = thread_from(answers)
    tags = {a["by"]: set(a["answer"]) for a in answers if a["find"] == "tags"}
    if not tags:
        keys = ("order.tracking", "order.deliveredTracking")
        return {"questions": [ask("tags", key, thread["id"]) for key in keys]}

    signs = {"delivered": "has been delivered", "dispatched": "is on its way", "placed": "thank"}
    status = next((s for s, sign in signs.items() if sign in words(message).lower()), None)
    # This message's own tags aren't stored yet, so they are added here.
    ours = {tracking} if tracking else set()
    parcels = tags["order.tracking"] | ours
    delivered = tags["order.deliveredTracking"] | (ours if status == "delivered" else set())
    # With no tracking number, "delivered" is about the whole order.
    everything = status == "delivered" and not tracking
    return result(
        isOrder=True,
        number=number,
        tracking=tracking,
        deliveredTracking=tracking if status == "delivered" else None,
        allDelivered=everything or (bool(parcels) and parcels <= delivered),
        status=status,
        thread=thread,
    )


def courier(args, answers):
    """Knows nothing of orders, or of the `order` plugin."""
    message = args["message"]
    done = "has been delivered" in words(message).lower()
    return result(tracking=find(r"\b(TRK-\w+)", message), status="delivered" if done else "moving")


def build(args, answers):
    message = args["message"]
    status, branch = find(r"build (passed|failed)", message), find(r" on (\S+)", message)
    if not status or not branch:
        return result()
    branch = f"{message.get('domain')}/{branch}"
    if not answers:
        return {"questions": [ask("thread", "build.branch", branch)]}
    return result(result=status.lower(), branch=branch, thread=thread_from(answers))


def bill(args, answers):
    message = args["message"]
    due = find(r"due (\d{4}-\d\d-\d\d)", message)
    return result(isBill="amount due" in words(message).lower(), due=due)


def spam(args, answers):
    message = args["message"]
    signs = ("winner", "act now", "free money")
    return result(score=min(99, 46 * sum(sign in words(message).lower() for sign in signs)))


BUILT_IN = [
    module(
        message,
        {
            **dict.fromkeys(("from", "domain", "claimedFrom", "claimedDomain"), TEXT),
            **{
                "subject": TEXT,
                "text": TEXT,
                "arrived": "date",
                "type": "type",
                **dict.fromkeys(("thread", "wantedThread"), "thread"),
            },
            **dict.fromkeys(("hasFile", "automatic", "suspect", "canSummarise"), YES_NO),
            **dict.fromkeys(("sendAnyway", "held"), YES_NO),
            **{"to": "addresses", "toCount": "number"},
        },
        {"message": parts("message", *PARTS["message"], *MORE)},
    ),
    module(email, {"list": TEXT}, {"message": parts("message", "type", "list")}),
    module(
        contacts,
        {"id": TEXT, "count": "number", "labels": "labels"},
        {"email": needed("addresses")},
    ),
    module(
        findThread,
        {"thread": "thread", "youWrote": YES_NO},
        {"message": parts("message", "id", "references")},
    ),
    module(taggedThread, {"thread": "thread"}, {"key": needed("key"), "value": needed(TEXT)}),
    module(
        thread,
        {
            **dict.fromkeys(("isNew", "hasUnread", "hasOpen"), YES_NO),
            "timer": "time",
            **dict.fromkeys(("place", "next"), "place"),
            "labels": "labels",
        },
        {"thread": parts("thread", *PARTS["thread"][1:])},
    ),
    module(
        dates,
        {"day": "date", "time": "time"},
        {
            "from": needed("time"),
            "now": "time",
            **dict.fromkeys(("plusDays", "plusHours", "daysBefore", "within"), "number"),
        },
    ),
]
PLUGINS = [
    module(
        order,
        {
            **{"isOrder": YES_NO, "number": TEXT, "tracking": TEXT, "status": TEXT},
            **{"deliveredTracking": TEXT, "allDelivered": YES_NO, "thread": "thread"},
        },
        WORDS | {"issuer": needed(TEXT)},
        plugin=True,
    ),
    module(courier, {"tracking": TEXT, "status": TEXT}, WORDS, plugin=True),
    module(
        build,
        {"result": TEXT, "branch": TEXT, "thread": "thread"},
        {"message": parts("message", "domain", "subject", "text")},
        plugin=True,
    ),
    module(bill, {"isBill": YES_NO, "due": "date"}, WORDS, plugin=True),
    module(spam, {"score": "number"}, WORDS, plugin=True),
]
