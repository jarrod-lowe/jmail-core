"""What is refused when a rule is saved. The handler relies on none of it to be safe."""

import re

from rulespike.core import (
    BUILT_IN_LABELS,
    BY_REPLY,
    FIELDS,
    PLACES,
    is_your_key,
    summary_of,
)
from rulespike.exchange import IDS
from rulespike.notation import parse, show
from rulespike.types import ARRIVES, PRE_SEND, SAVED, TIME, TRIGGERS, can_add

# Each action's arguments, and which of them it needs.
ACTIONS = {
    "joinThread": ({"thread": "thread"}, ["thread"]),
    "tagThread": ({"value": "text", "key": "key"}, ["value"]),
    "labelThread": ({"label": "label"}, ["label"]),
    "unlabelThread": ({"label": "label"}, ["label"]),
    "moveThread": ({"place": "place", "date": "date", "wholeThread": "yesNo"}, ["place"]),
    "moveThreadLater": ({"place": "place", "hours": "number"}, ["place", "hours"]),
    "addMessage": ({"type": "type", "text": "text"}, ["type", "text"]),
    "finishMessages": ({"rule": "rule"}, ["rule"]),
    "summariseThread": ({"summariser": "summariser", "text": "text"}, ["summariser"]),
    "notify": ({"phone": "yesNo"}, ["phone"]),
    "setMessage": ({name: field["kind"] for name, field in FIELDS.items()}, []),
    "holdMessage": ({"text": "text", "allowSendAnyway": "yesNo"}, ["text"]),
    "deleteForGood": ({}, []),
}
# What a trigger's rules can't ask of `message`. What you write has no sender, and mail that arrives
# asks for no thread.
SENDER = {"from", "domain", "claimedFrom", "claimedDomain", "suspect", "automatic"}
OF_A_DRAFT = {"sendAnyway", "held"}
HAS_NOT = {
    ARRIVES: OF_A_DRAFT | {"wantedThread"},
    PRE_SEND: SENDER,
    SAVED: SENDER | OF_A_DRAFT,
}
# All that a rule can do when a time comes, as that is about a thread.
TO_A_THREAD = ("labelThread", "unlabelThread", "moveThread", "moveThreadLater", "notify")
TO_A_THREAD += ("deleteForGood",)
ONLY_THE_FIRST = ("joinThread", "moveThread", "moveThreadLater", "summariseThread", "notify")
LISTS = {"labels": "label", "addresses": "text"}  # what each list holds
LITERALS = {str: "text", bool: "yesNo", int: "number", float: "number"}
ID = re.compile(r"[a-z][a-z0-9_-]{0,39}")
# A label or a place says that you, core or a rule put it there. The next two aren't IDs in the
# text, and the rest are the rules that are core's own.
TAKEN_IDS = ("you", "core", "true", "false", "send")
TAKEN_IDS += ("no-thread", "no-place", "not-left-in-trash")
TAKEN_IDS += ("saved-no-thread", "saved-no-place", "saved-not-left-in-trash")


def problems(rule, manifests, ids):
    """Everything wrong with a rule, as text. An empty list means that it can be saved. `ids` has
    the IDs there are of each kind, as an ID in a rule doesn't say what it is the ID of."""
    found = list(outside_the_steps(rule))
    if rule.get("when") not in TRIGGERS or not fits(rule):
        return [*found, "it doesn't fit the stored form"]
    when = rule["when"]
    names, about_sender = {"trigger": "trigger"}, set()
    sender_checked, seen_if, verbs = False, False, []
    manifests = manifests | {"trigger": {"values": TRIGGERS[when]}}

    def real_name(ref):
        name, _, key = ref.partition(".")
        return f"{names.get(name)}.{key}"

    def kind(value, wanted=None):
        """An ID is of the kind that is wanted, if there is one of that kind."""
        if not isinstance(value, dict):
            return LITERALS[type(value)]
        ((form, name),) = value.items()
        if form == "id":
            if wanted in IDS and name not in ids.get(wanted, ()):
                found.append(f"there is no {wanted} called {name}")
            return wanted if wanted in IDS else "ID"
        module, key = real_name(name).split(".")
        declared = manifests[module]["values"] if module in manifests else {}
        if key not in declared and module == "trigger":
            found.append(f"there is no {name} when {when}")
        elif key not in declared:
            found.append(f"{name} has no run above it, or doesn't exist")
        if module == "message" and key in HAS_NOT.get(when, ()):
            found.append(f"there is no message.{key} when {when}")
        return declared.get(key)

    def harmless(thread):
        """Where a reply header leads, or a new thread. Nobody forges their way in with those."""
        ref = thread.get("ref", "") if isinstance(thread, dict) else ""
        return thread == {"id": "new"} or real_name(ref) == BY_REPLY

    def check_args(args, wanted):
        for name, value in args.items():
            needs = wanted.get(name)
            if not needs:
                found.append(f"there is no argument {name}")
            elif needs == "key":
                if not is_your_key(value):
                    found.append("a key is written in the rule, and starts with my.")
            elif (got := kind(value, needs)) not in (None, needs, LISTS.get(needs)):
                found.append(f"{name} must be a {LISTS.get(needs, needs)}, and this is a {got}")

    for number, step in enumerate(rule["steps"], 1):
        args = step.get("args", {})
        if "stop" in step and number < len(rule["steps"]):
            found.append("there is a step after a stop")
        elif "run" in step:
            name = step.get("as", step["run"])
            if step["run"] not in manifests or {step["run"], name} & {"my", "trigger"}:
                found.append(f"there is no module {step['run']}, or its name can't be used")
                continue
            wanted = manifests[step["run"]]["args"]
            check_args(args, {k: arg["kind"] for k, arg in wanted.items()})
            missing = [k for k, arg in wanted.items() if arg.get("needed") and k not in args]
            found += [f"{step['run']} needs {k}" for k in missing]
            names[name] = step["run"]
            asked = args.get("email")
            by_sender = (
                isinstance(asked, dict) and real_name(asked.get("ref", "")) == "message.from"
            )
            (about_sender.add if by_sender else about_sender.discard)(name)
        elif "if" in step:
            ref, op, *values = step["if"]
            seen_if = True
            left = kind({"ref": ref})
            wanted = LISTS.get(left, left)
            kinds = [kind(value, wanted) for value in (values[0] if values else [])]
            if any(left and k and k != wanted and {k, wanted} & {*IDS, "ID"} for k in kinds):
                found.append(f"{ref} is a {left}, and can't be compared with one of these")
            if op in ("startsWith", "endsWith"):
                if {wanted, *kinds} != {"text"}:
                    found.append(f"{op} needs text")
                if any(isinstance(value, str) and not value.strip() for value in values[0]):
                    found.append(f"{op} with empty text is true of everything")
            elif left in LISTS and op not in ("contains", "containsNot", "exists", "missing"):
                found.append("a list needs contains, containsNot, exists or missing")
            for value in values[0] if left == "labels" and values else []:
                if isinstance(value, dict) and value.get("id") in (*PLACES, *BUILT_IN_LABELS):
                    found.append(f"{value['id']} can't go on a person: it isn't your own label")
            if op == "atLeast" and {left, *kinds} != {"number"}:
                found.append("atLeast needs a number")
            if op == "is" and real_name(ref) in ("message.from", "message.domain"):
                sender_checked = True
            # Whose labels? Only the sender's say anything about who sent it.
            name, _, key = ref.partition(".")
            sender_checked |= (op, key) == ("contains", "labels") and name in about_sender
        elif "do" in step and step["do"] not in ACTIONS:
            found.append(f"there is no action {step['do']}")
        elif "do" in step:
            verb, (wanted, needed) = step["do"], ACTIONS[step["do"]]
            if (verb == "holdMessage" and when != PRE_SEND) or (
                when == TIME and verb not in TO_A_THREAD
            ):
                found.append(f"there is no {verb} when {when}")
            check_args(args, wanted)
            found += [f"{verb} needs {name}" for name in needed if name not in args]
            found += not_allowed(verb, args)
            if verb in ONLY_THE_FIRST and verb in verbs:
                found.append(f"there are two {verb}, and only the first counts")
            if not seen_if:
                found.append("there is an action before its first if")
            if when != ARRIVES:
                sender_checked = True  # it is you
            if verb == "joinThread" and not sender_checked and not harmless(args.get("thread")):
                found.append("joinThread needs a check of who sent it, above it")
            verbs.append(verb)
    return found


def outside_the_steps(rule):
    if not ID.fullmatch(rule["id"]) or rule["id"] in TAKEN_IDS:
        yield "it can't have that ID"
    if rule.get("when") not in TRIGGERS:
        yield "there is no trigger of that name"
    if not 1 <= len(rule["name"]) <= 80:
        yield "a name has 1 to 80 characters"
    about = rule.get("description", "")
    if not isinstance(about, str) or len(about) > 500:
        yield "a description is text, of 500 characters at most"
    if not isinstance(rule.get("enabled", True), bool):
        yield "enabled is true or false"
    if not 1 <= len(rule["steps"]) <= 20:
        yield "a rule has 1 to 20 steps"


def fits(rule):
    """The notation says exactly what the JSON says. So whatever isn't the same after going there
    and back isn't a rule."""
    try:
        # Being on is the usual, so the notation doesn't say it.
        plain = {k: v for k, v in rule.items() if k != "enabled" or v is not True}
        same = parse(show([rule])) == [plain]
        return same and all(
            len(s["if"][-1]) <= 20 for s in rule["steps"] if len(s.get("if", "")) > 2
        )
    except Exception:
        return False


def not_allowed(verb, args):
    """What is of the right kind, and still can't be used."""

    def picked(name):
        return args[name].get("id") if isinstance(args.get(name), dict) else None

    place, text = picked("place"), args.get("text", "")
    if verb == "moveThread" and ("date" in args) != (place == "day"):
        yield "place=day needs a date, and no other place takes one"
    if verb == "moveThread" and "wholeThread" in args and place != "archive":
        yield "wholeThread is only for place=archive"
    if verb == "moveThreadLater" and place not in ("archive", "trash"):
        yield "moveThreadLater goes only to archive or trash"
    if verb == "moveThreadLater" and args.get("hours") not in range(1, 721):
        yield "hours must be whole hours, from 1 to 720"
    if verb == "tagThread" and not (isinstance(args.get("value"), dict) and "ref" in args["value"]):
        yield "a tag's value must be a module's value"
    if verb == "addMessage" and not can_add(picked("type")):
        yield f"a rule can't add {picked('type')}: it is unknown, others can see it, or it sends"
    if verb == "summariseThread" and (
        not summary_of(args) or ("text" in args and picked("summariser") != "text")
    ):
        yield "summariser=text needs text, and no other takes it"
    if not isinstance(text, str) or set(text) & set("{}"):
        yield "text must be written in the rule, with no { or }"
    elif len(text) > (longest := 200 if verb in ("summariseThread", "holdMessage") else 500):
        yield f"text has at most {longest} characters"
    if verb == "setMessage" and not args:
        yield "setMessage needs a field"
    if verb == "setMessage":
        for name, given in args.items():
            literal = not isinstance(given, dict)
            if name in FIELDS and literal and given not in FIELDS[name]["allowed"]:
                yield f"{name} can't be {given}"
