"""The modules, built in and plugins. Each is a function of what it is given, and nothing else.

The reading of mail here is as crude as it can be, as the spike isn't about that.
"""

import re
from datetime import date, timedelta

from rulespike.exchange import OF_MESSAGE, OF_THREAD


def module(run, values, args=(), plugin=False, version=1, reads=()):
    manifest = {
        "name": run.__name__,
        "version": version,
        "args": dict(args),
        "values": values,
        "reads": list(reads),
    }
    return {"manifest": manifest, "run": run, "plugin": plugin}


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
WORDS = ("message.subject", "message.text")
MORE = ("automatic", "suspect", "sendAnyway", "canSummarise")  # that only core's own may read

# --- built in ---


def message(message, args, answers):
    """What it is, and what the rules have done so far: `thread`, once one has joined it,
    and `held`, once one has held a draft. `wantedThread` is the one you wrote it in, if it is still
    there."""
    if not answers:
        return {"questions": [ask("soFar", "message", message["id"])]}
    values = {"canSummarise": True} | {k: v for k, v in message.items() if k != "id"}
    return result(**values, **answers[0]["answer"])


def email(message, args, answers):
    return result(list=message.get("list")) if message["type"] == {"id": "email"} else result()


def contacts(message, args, answers):
    if "email" not in args:
        return result(count=0, labels=[])
    if not answers:
        return {"questions": [ask("contact", "email", args["email"])]}
    return result(**answers[0]["answer"])


def findThread(message, args, answers):
    """Where the newest message that it answers is. An older one can be in another thread."""
    if not answers:
        ids = [*reversed(message["references"]), message["id"]]
        return {"questions": [ask("thread", "message.id", i) for i in ids]}
    thread = thread_from(answers)
    if answers[-1]["find"] == "thread":
        return {"questions": [ask("youWrote", "thread", thread["id"])]}
    return result(thread=thread, youWrote=answers[-1]["answer"])


def taggedThread(message, args, answers):
    """The thread that a rule tagged with this key and value. Only the user's own keys."""
    if "key" not in args or "value" not in args:
        return result()
    if not answers:
        return {"questions": [ask("thread", args["key"], args["value"])]}
    return result(thread=thread_from(answers))


def currentThread(message, args, answers, thread):
    """The thread as decided so far. For a new one, `place` is missing until a rule has chosen.
    `next` is where it goes when its time comes, and a move or a new time clears that."""
    return result(**thread)


def dates(message, args, answers, today):
    """The day to use, or nothing if it is missing, already past or too far away. And `today`, for
    a rule to count from."""
    if "from" not in args:
        return result(today=today)
    now, move = date.fromisoformat(today), args.get("daysAfter", 0) - args.get("daysBefore", 0)
    day = date.fromisoformat(args["from"]) + timedelta(days=move)
    usable = now < day <= now + timedelta(days=args.get("within", 60))
    return result(today=today, day=day.isoformat() if usable else None)


# --- plugins ---


def order(message, args, answers):
    """Reads shops' and couriers' mail. A number is only unique for whoever issued it, so that is
    part of the value. Tracking numbers are the same for everybody."""
    number, tracking = find(r"\border (\d+)", message), find(r"\b(TRK-\w+)", message)
    issuer = args.get("issuer")
    number = f"{issuer}/{number}" if number and issuer else None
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


def courier(message, args, answers):
    """Knows nothing of orders, or of the `order` plugin."""
    done = "has been delivered" in words(message).lower()
    return result(tracking=find(r"\b(TRK-\w+)", message), status="delivered" if done else "moving")


def build(message, args, answers):
    status, branch = find(r"build (passed|failed)", message), find(r" on (\S+)", message)
    if not status or not branch:
        return result()
    branch = f"{message.get('domain')}/{branch}"
    if not answers:
        return {"questions": [ask("thread", "build.branch", branch)]}
    return result(result=status.lower(), branch=branch, thread=thread_from(answers))


def bill(message, args, answers):
    due = find(r"due (\d{4}-\d\d-\d\d)", message)
    return result(isBill="amount due" in words(message).lower(), due=due)


def spam(message, args, answers):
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
        reads=[f"message.{name}" for name in ("id", *OF_MESSAGE, *MORE)],
    ),
    module(email, {"list": TEXT}, reads=["message.type", "message.list"]),
    module(
        contacts,
        {"id": TEXT, "count": "number", "labels": "labels"},
        {"email": "addresses"},
    ),
    module(
        findThread,
        {"thread": "thread", "youWrote": YES_NO},
        reads=["message.id", "message.references"],
    ),
    module(taggedThread, {"thread": "thread"}, {"key": "key", "value": TEXT}),
    module(
        currentThread,
        {"isNew": YES_NO, "place": "place", "next": "place", "labels": "labels"},
        reads=[f"thread.{name}" for name in OF_THREAD],
    ),
    module(
        dates,
        {"day": "date", "today": "date"},
        {"from": "date", **dict.fromkeys(("daysBefore", "daysAfter", "within"), "number")},
        reads=["today"],
    ),
]
PLUGINS = [
    module(
        order,
        {
            **{"isOrder": YES_NO, "number": TEXT, "tracking": TEXT, "status": TEXT},
            **{"deliveredTracking": TEXT, "allDelivered": YES_NO, "thread": "thread"},
        },
        {"issuer": TEXT},
        plugin=True,
        reads=WORDS,
    ),
    module(courier, {"tracking": TEXT, "status": TEXT}, plugin=True, reads=WORDS),
    module(
        build,
        {"result": TEXT, "branch": TEXT, "thread": "thread"},
        plugin=True,
        reads=["message.domain", *WORDS],
    ),
    module(bill, {"isBill": YES_NO, "due": "date"}, plugin=True, reads=WORDS),
    module(spam, {"score": "number"}, plugin=True, reads=WORDS),
]
