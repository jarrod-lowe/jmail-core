"""How core talks to a module. A module gets JSON, answers in JSON, and never reaches core.

It replies {"questions": [...]} or {"result": {...}}. Core answers the questions and calls it
again, with all the answers so far. A module keeps nothing between calls.
"""

import json
from datetime import date

ROUNDS = 2
# What every plugin may ask, about a tag named after itself and one of its values. None is approved.
QUESTIONS = ("thread", "tags")
# All that a plugin may read, if its manifest says so: parts of a message and a thread, and `today`.
OF_MESSAGE = ("type", "from", "domain", "claimedFrom", "claimedDomain", "subject", "text")
OF_MESSAGE += ("hasFile", "arrived", "to", "toCount")
OF_THREAD = ("isNew", "place", "next", "labels")
READS = (*(f"message.{name}" for name in OF_MESSAGE), *(f"thread.{name}" for name in OF_THREAD))
READS += ("today",)
# What an ID can be the ID of. It is written {"id": "th_1"} whatever it is, so what holds it says
# which: an argument or a value, by its kind in the manifest, and a part of an answer, by this.
IDS = ("thread", "label", "place", "type", "rule", "summariser")
ANSWERS = {
    "thread": {"thread": "thread"},
    "contact": {"labels": "label"},
    "soFar": {"thread": "thread", "wantedThread": "thread"},
    "decided": {"place": "place", "next": "place", "labels": "label"},
}


class Refused(Exception):
    """A module broke the rules of the exchange, so nothing it said is used."""


def wire(value):
    """What crosses is a copy, as it would be over a network. A module can't change ours."""
    return json.loads(json.dumps(value))


def exchange(module, message, args, ask):
    """Run one module, and return its values. `ask` answers one question, and says what the thread
    is now, and the date. It is sent only what it reads, and one that reads nothing gets only its
    arguments."""
    manifest, answers = module["manifest"], []
    was_given = given(args, manifest["args"])
    message = {k: v for k, v in message.items() if f"message.{k}" in manifest["reads"]}
    was_given |= given(message, {"type": "type"})
    more, names = {}, [k for k in OF_THREAD if f"thread.{k}" in manifest["reads"]]
    if names:
        more = {"thread": ask({"find": "decided", "by": "thread", "is": names})}
        was_given |= given(more["thread"], ANSWERS["decided"])
    if "today" in manifest["reads"]:
        more["today"] = ask({"find": "today", "by": "account", "is": "now"})
    for round_number in range(ROUNDS + 1):
        reply = wire(module["run"](wire(message), wire(args), wire(answers), **wire(more)))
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


FITS = {
    "text": is_text,
    "addresses": lambda value: is_list(value) and all(map(is_text, value)),
    "yesNo": lambda value: isinstance(value, bool),
    "number": lambda value: isinstance(value, int | float) and not isinstance(value, bool),
    "date": is_date,
}
