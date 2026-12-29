"""How core talks to a module. A module gets JSON, answers in JSON, and never reaches core.

It replies {"questions": [...]} or {"result": {...}}. Core answers the questions and calls it
again, with all the answers so far. A module keeps nothing between calls.
"""

import json
from datetime import date, datetime

ROUNDS = 2
# What every plugin may ask, about a tag named after itself and one of its values. None is approved.
QUESTIONS = ("thread", "tags")
# The parts that a plugin may want of a message or a thread that a rule gives it.
PARTS = {
    "message": (
        *("type", "from", "domain", "claimedFrom", "claimedDomain", "subject", "text"),
        *("hasFile", "arrived", "to", "toCount"),
    ),
    "thread": ("id", "isNew", "place", "timer", "next", "labels", "hasUnread", "hasOpen"),
}
# What an ID can be the ID of. It is written {"id": "th_1"} whatever it is, so what holds it says
# which: an argument or a value, by its kind in the manifest, and a part of an answer, by this.
IDS = ("message", "thread", "label", "place", "type", "rule", "summariser")
ANSWERS = {
    "thread": {"thread": "thread"},
    "contact": {"labels": "label"},
    "soFar": {"thread": "thread", "wantedThread": "thread"},
}
# And the same for the parts of a message or a thread.
KINDS = {
    "message": {"type": "type"},
    "thread": {"place": "place", "next": "place", "labels": "label"},
}


class Refused(Exception):
    """A module broke the rules of the exchange, so nothing it said is used."""


def wire(value):
    """What crosses is a copy, as it would be over a network. A module can't change ours."""
    return json.loads(json.dumps(value))


def exchange(module, args, ask):
    """Run one module, and return its values. It is sent its arguments, and nothing else. Of a
    message or a thread, those are the parts it wants. `ask` answers one question."""
    manifest, answers = module["manifest"], []
    kinds = {name: arg["kind"] for name, arg in manifest["args"].items()}
    was_given = given(args, {name: kind for name, kind in kinds.items() if kind not in PARTS})
    args = dict(args)
    for name, value in args.items():
        if (kind := kinds[name]) in PARTS:
            wants = manifest["args"][name]["reads"]
            parts = ask({"find": "parts", "by": kind, "is": value["id"], "reads": wants})
            was_given |= given(parts, KINDS[kind])
            was_given |= {(kind, value["id"])} if "id" in wants else set()
            args[name] = parts
    for round_number in range(ROUNDS + 1):
        reply = wire(module["run"](wire(args), wire(answers)))
        if "result" in reply:
            return checked(manifest, reply["result"], was_given)
        if round_number == ROUNDS:
            raise Refused("too many rounds of questions")
        for question in reply["questions"]:
            if question["find"] == "tags" and ("thread", question["is"]) not in was_given:
                raise Refused("may not ask about a thread it wasn't given")
            if module["plugin"] and not allowed(manifest, question):
                raise Refused(f"may not ask for {question['find']} by {question['by']}")
            answers.append(question | {"answer": ask(question)})
        for answer in answers:
            was_given |= given(answer["answer"], ANSWERS.get(answer["find"], {}))


def allowed(manifest, question):
    name, _, key = question["by"].partition(".")
    return question["find"] in QUESTIONS and name == manifest["name"] and key in manifest["values"]


def given(values, kinds):
    """Every ID in what a module was given, each with its kind."""
    held = [(kind, values[name]) for name, kind in kinds.items() if name in values]
    each = [(kind, v) for kind, value in held for v in (value if is_list(value) else [value])]
    return {(kind, value["id"]) for kind, value in each if is_id(value)}


def is_id(value):
    return isinstance(value, dict) and list(value) == ["id"] and is_text(value["id"])


def is_list(value):
    return isinstance(value, list)


def is_text(value):
    return isinstance(value, str)


def checked(manifest, result, was_given):
    for name, value in result.items():
        kind = manifest["values"].get(name)
        if kind == "labels":
            fits = is_list(value) and all(
                is_id(v) and ("label", v["id"]) in was_given for v in value
            )
        elif kind in IDS:
            fits = is_id(value) and (kind, value["id"]) in was_given
        else:
            fits = kind in FITS and FITS[kind](value)
        if not fits:
            raise Refused(f"{name} isn't declared, isn't a {kind}, or was never given to it")
    return result


def is_date(value):
    try:
        return bool(date.fromisoformat(value))
    except (TypeError, ValueError):
        return False


def is_time(value):
    try:
        return "T" in value and bool(datetime.fromisoformat(value))
    except (TypeError, ValueError):
        return False


FITS = {
    "text": is_text,
    "addresses": lambda value: is_list(value) and all(map(is_text, value)),
    "yesNo": lambda value: isinstance(value, bool),
    "number": lambda value: isinstance(value, int | float) and not isinstance(value, bool),
    "date": is_date,
    "time": is_time,
}
