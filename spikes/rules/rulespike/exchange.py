"""How core talks to a module. A module gets JSON, answers in JSON, and never reaches core.

It replies {"questions": [...]} or {"result": {...}}. Core answers the questions and calls it
again, with all the answers so far. A module keeps nothing between calls.
"""

import json
from datetime import date

ROUNDS = 2
# All that a plugin may read of a message, if its manifest says so.
READS = ("type", "from", "domain", "claimedFrom", "claimedDomain", "subject", "text")
READS += ("hasFile", "arrived")
REFERENCES = ("thread", "label", "place", "type", "group")  # {"thread": "th_1"}, and so on


class Refused(Exception):
    """A module broke the rules of the exchange, so nothing it said is used."""


def wire(value):
    """What crosses is a copy, as it would be over a network. A module can't change ours."""
    return json.loads(json.dumps(value))


def exchange(module, message, args, ask):
    """Run one module, and return its values. `ask` answers one question."""
    manifest, answers = module["manifest"], []
    if module["plugin"]:
        message = {name: message[name] for name in manifest["reads"] if name in message}
    for round_number in range(ROUNDS + 1):
        reply = wire(module["run"](wire(message), wire(args), wire(answers)))
        if "result" in reply:
            return checked(manifest, reply["result"], given(args) + given(answers))
        if round_number == ROUNDS:
            raise Refused("too many rounds of questions")
        for question in reply["questions"]:
            if question["find"] == "tags" and {"thread": question["is"]} not in given(args) + given(
                answers
            ):
                raise Refused("may not ask about a thread it wasn't given")
            if not allowed(manifest, question):
                raise Refused(f"may not ask for {question['find']} by {question['by']}")
            answers.append(question | {"answer": ask(question)})


def allowed(manifest, question):
    asked = f"{question['find']} by {question['by']}"
    users_own = question["by"].startswith("my.") and "thread by my.*" in manifest["questions"]
    return asked in manifest["questions"] or users_own


def given(value):
    """Every reference in what a module was given."""
    if isinstance(value, list):
        return [ref for item in value for ref in given(item)]
    if not isinstance(value, dict):
        return []
    if is_reference(value):
        return [value]
    return given(list(value.values()))


def is_reference(value):
    return len(value) == 1 and next(iter(value)) in REFERENCES and is_text(*value.values())


def is_text(value):
    return isinstance(value, str)


def checked(manifest, result, was_given):
    for name, value in result.items():
        kind = manifest["values"].get(name)
        if kind in REFERENCES or kind == "groups":
            values = value if kind == "groups" else [value]
            wanted = "group" if kind == "groups" else kind
            fits = all(list(v) == [wanted] and v in was_given for v in values)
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
    "yesNo": lambda value: isinstance(value, bool),
    "number": lambda value: isinstance(value, int | float) and not isinstance(value, bool),
    "date": is_date,
}
