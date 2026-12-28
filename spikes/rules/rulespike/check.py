"""What is refused when a rule is saved. The handler relies on none of it to be safe."""

import re

from rulespike.core import FIELDS, PLACES, can_add, is_your_key, summary_of
from rulespike.notation import parse, show

# Each action's arguments, and which of them it needs.
ACTIONS = {
    "joinThread": ({"to": "thread"}, ["to"]),
    "tagThread": ({"with": "text", "key": "tag"}, ["with"]),
    "labelThread": ({"with": "label"}, ["with"]),
    "unlabelThread": ({"with": "label"}, ["with"]),
    "moveThread": ({"to": "place", "day": "date", "wholeThread": "yesNo"}, ["to"]),
    "moveThreadLater": ({"to": "place", "hours": "number"}, ["to", "hours"]),
    "addMessage": ({"with": "type", "text": "text"}, ["with", "text"]),
    "finishNextSteps": ({"with": "rule"}, ["with"]),
    "summariseThread": ({"with": "summariser", "text": "text"}, ["with"]),
    "notify": ({"phone": "yesNo"}, ["phone"]),
    "setMessage": ({name: field["kind"] for name, field in FIELDS.items()}, []),
}
ONLY_THE_FIRST = ("joinThread", "moveThread", "moveThreadLater", "summariseThread", "notify")
LITERALS = {str: "text", bool: "yesNo", int: "number", float: "number"}
ID = re.compile(r"[a-z0-9][a-z0-9_-]{0,39}")
TAKEN_IDS = ("you", "core")  # a label or a place says one of these, or a rule, put it there


def problems(rule, manifests, yours=True):
    """Everything wrong with a rule, as text. An empty list means that it can be saved."""
    found = list(outside_the_steps(rule))
    if not fits(rule):
        return [*found, "it doesn't fit the stored form"]
    names, about_sender, sender_checked, seen_if, verbs = {}, set(), False, False, []

    def real_name(ref):
        name, _, key = ref.partition(".")
        return f"{names.get(name)}.{key}"

    def kind(value):
        if not isinstance(value, dict):
            return LITERALS[type(value)]
        ((kind_, name),) = value.items()
        if kind_ != "ref":
            return kind_
        module, key = real_name(name).split(".")
        declared = manifests[module]["values"] if module in manifests else {}
        if key not in declared:
            found.append(f"{name} has no run above it, or doesn't exist")
        return declared.get(key)

    def check_args(args, wanted):
        for name, value in args.items():
            needs = wanted.get(name)
            if not needs:
                found.append(f"there is no argument {name}")
            elif (got := kind(value)) and got != needs:
                found.append(f"{name} must be a {needs}, and this is a {got}")

    for number, step in enumerate(rule["steps"], 1):
        args = step.get("args", {})
        if "stop" in step and number < len(rule["steps"]):
            found.append("there is a step after a stop")
        elif "run" in step:
            name = step.get("as", step["run"])
            if step["run"] not in manifests or name == "my":
                found.append(f"there is no module {step['run']}, or its name can't be used")
                continue
            check_args(args, manifests[step["run"]]["args"])
            names[name] = step["run"]
            asked = args.get("email")
            by_sender = (
                isinstance(asked, dict) and real_name(asked.get("ref", "")) == "message.from"
            )
            (about_sender.add if by_sender else about_sender.discard)(name)
        elif "if" in step:
            ref, op, *values = step["if"]
            seen_if = True
            kinds = [kind(value) for value in (values[0] if values else [])]
            left = kind({"ref": ref})
            if left == "groups" and op not in ("contains", "exists", "missing"):
                found.append("a list needs contains, exists or missing")
            if op == "atLeast" and {left, *kinds} != {"number"}:
                found.append("atLeast needs a number")
            if op == "is" and real_name(ref) in ("message.from", "message.domain"):
                sender_checked = True
            # Whose groups? Only the sender's say anything about who sent it.
            name, _, key = ref.partition(".")
            sender_checked |= (op, key) == ("contains", "groups") and name in about_sender
        elif "do" in step and step["do"] not in ACTIONS:
            found.append(f"there is no action {step['do']}")
        elif "do" in step:
            verb, (wanted, needed) = step["do"], ACTIONS[step["do"]]
            check_args(args, wanted)
            found += [f"{verb} needs {name}" for name in needed if name not in args]
            found += not_allowed(verb, args)
            if verb in ONLY_THE_FIRST and verb in verbs:
                found.append(f"there are two {verb}, and only the first counts")
            if yours and not seen_if:
                found.append("there is an action before its first if")
            if verb == "joinThread" and yours and not sender_checked:
                found.append("joinThread needs a check of who sent it, above it")
            verbs.append(verb)
    return found


def outside_the_steps(rule):
    if not ID.fullmatch(rule["id"]) or rule["id"] in TAKEN_IDS:
        yield "it can't have that ID"
    if not 1 <= len(rule["name"]) <= 80:
        yield "a name has 1 to 80 characters"
    about = rule.get("description", "")
    if not isinstance(about, str) or len(about) > 500:
        yield "a description is text, of 500 characters at most"
    if not 1 <= len(rule["steps"]) <= 20:
        yield "a rule has 1 to 20 steps"


def fits(rule):
    """The notation says exactly what the JSON says. So whatever isn't the same after going there
    and back isn't a rule."""
    try:
        same = parse(show([rule])) == [rule]
        return same and all(
            len(s["if"][-1]) <= 20 for s in rule["steps"] if len(s.get("if", "")) > 2
        )
    except Exception:
        return False


def not_allowed(verb, args):
    """What is of the right kind, and still can't be used."""
    main = args.get("to", args.get("with"))
    picked = main if isinstance(main, dict) else {}
    place, text = picked.get("place"), args.get("text", "")
    if place and place not in PLACES:
        yield f"there is no place {place}"
    if verb == "moveThread" and ("day" in args) != (place == "day"):
        yield "place:day needs a day, and no other place takes one"
    if verb == "moveThread" and "wholeThread" in args and place != "archive":
        yield "wholeThread is only for place:archive"
    if verb == "moveThreadLater" and place not in ("archive", "trash"):
        yield "moveThreadLater goes only to archive or trash"
    if verb == "moveThreadLater" and args.get("hours") not in range(1, 721):
        yield "hours must be whole hours, from 1 to 720"
    if verb == "tagThread" and "ref" not in picked:
        yield "a tag's value must be a module's value"
    if verb == "tagThread" and "key" in args and not is_your_key(args["key"]):
        yield "a key of your own starts with my."
    if verb == "addMessage" and "type" in picked and not can_add(picked["type"]):
        yield f"a rule can't add {picked['type']}: it is unknown, or it sends"
    if verb == "summariseThread" and (
        not summary_of(args) or ("text" in args and picked != {"summariser": "text"})
    ):
        yield "summariser:text needs text, and no other takes it"
    if not isinstance(text, str) or set(text) & set("{}"):
        yield "text must be written in the rule, with no { or }"
    elif len(text) > (longest := 200 if verb == "summariseThread" else 500):
        yield f"text has at most {longest} characters"
    if verb == "setMessage" and not args:
        yield "setMessage needs a field"
    if verb == "setMessage":
        for name, given in args.items():
            literal = not isinstance(given, dict)
            if name in FIELDS and literal and given not in FIELDS[name]["allowed"]:
                yield f"{name} can't be {given}"
