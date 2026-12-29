"""What is refused when a rule is saved. The handler relies on none of it to be safe."""

import re

from rulespike.core import (
    BUILT_IN_LABELS,
    FIELDS,
    PLACES,
    is_your_key,
    summary_of,
)
from rulespike.exchange import IDS
from rulespike.types import ARRIVES, MOVED, PRE_SEND, SAVED, TIME, TRIGGERS, can_add

# What each action acts on, its other arguments, and which of those it needs. `at` takes a date too.
ACTIONS = {
    "joinThread": ("message", {"thread": "thread"}, ["thread"]),
    "tagThread": ("thread", {"value": "text", "key": "key"}, ["value"]),
    "labelThread": ("thread", {"label": "label"}, ["label"]),
    "unlabelThread": ("thread", {"label": "label"}, ["label"]),
    "moveThread": ("thread", {"place": "place"}, ["place"]),
    "setTimer": ("thread", {"at": "time", "next": "place"}, ["at"]),
    "addMessage": ("thread", {"type": "type", "text": "text"}, ["type", "text"]),
    "finishMessages": ("thread", {"rule": "rule"}, ["rule"]),
    "summariseThread": ("thread", {"summariser": "summariser", "text": "text"}, ["summariser"]),
    "notify": ("either", {"phone": "yesNo"}, ["phone"]),
    "setMessage": ("message", {name: field["kind"] for name, field in FIELDS.items()}, []),
    "holdMessage": ("message", {"text": "text", "allowSendAnyway": "yesNo"}, ["text"]),
    "deleteForGood": ("either", {}, []),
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
# All that a rule can do when a time comes, or a thread has moved, as those are about a thread.
FOR_A_THREAD = (TIME, MOVED)
TO_A_THREAD = ("labelThread", "unlabelThread", "moveThread", "setTimer", "notify", "deleteForGood")
ONLY_THE_FIRST = ("joinThread", "moveThread", "setTimer", "summariseThread", "notify")
ALSO = {"time": "date"}  # an argument for a moment takes a date, which is when that day starts
LISTS = {"labels": "label", "addresses": "text"}  # what each list holds
LITERALS = {str: "text", bool: "yesNo", int: "number", float: "number"}
ID = re.compile(r"[a-z][a-z0-9_-]{0,39}")
# The stored form. What an ID in a rule is the ID of is checked later.
KEYS = {"id", "when", "name", "enabled", "description", "steps"}
OPS = ("is", "isNot", "contains", "containsNot", "startsWith", "endsWith", "atLeast")
NAME = re.compile(r"[A-Za-z][\w-]*")
REF = re.compile(r"[A-Za-z][\w-]*\.[A-Za-z]\w*")
PICKED = re.compile(r"(?!(true|false)$)[A-Za-z][A-Za-z0-9_-]*")
# A label or a place says that you, core or a rule put it there. The next two aren't IDs in the
# text, and the rest are the rules that are core's own.
GIVEN_BY_CORE = ("trigger", "joinThread")  # so no module can have these names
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
    names, seen_if, verbs, to_day = {"trigger": "trigger"}, False, [], False
    manifests = manifests | {"trigger": {"values": TRIGGERS[when]}}
    manifests |= {"joinThread": {"values": {"thread": "thread"}}}

    def kind(value, wanted=None):
        """An ID is of the kind that is wanted, if there is one of that kind."""
        if not isinstance(value, dict):
            return LITERALS[type(value)]
        ((form, name),) = value.items()
        if form == "id":
            if wanted in IDS and name not in ids.get(wanted, ()):
                found.append(f"there is no {wanted} called {name}")
            return wanted if wanted in IDS else "ID"
        given_by, _, key = name.partition(".")
        module = names.get(given_by)
        declared = manifests[module]["values"] if module in manifests else {}
        if key not in declared and module == "trigger":
            found.append(f"there is no {name} when {when}")
        elif key not in declared:
            found.append(f"{name} has no run above it, or doesn't exist")
        if module == "message" and key in HAS_NOT.get(when, ()):
            found.append(f"there is no message.{key} when {when}")
        return declared.get(key)

    def check_args(args, wanted):
        for name, value in args.items():
            needs = wanted.get(name)
            if not needs:
                found.append(f"there is no argument {name}")
            elif needs == "key":
                if not is_your_key(value):
                    found.append("a key is written in the rule, and starts with my.")
            elif (got := kind(value, needs)) not in (
                None,
                needs,
                LISTS.get(needs),
                ALSO.get(needs),
            ):
                found.append(f"{name} must be a {LISTS.get(needs, needs)}, and this is a {got}")

    for number, step in enumerate(rule["steps"], 1):
        args = step.get("args", {})
        if "stop" in step and number < len(rule["steps"]):
            found.append("there is a step after a stop")
        elif "run" in step:
            name = step.get("as", step["run"])
            if step["run"] not in manifests or {step["run"], name} & {"my", *GIVEN_BY_CORE}:
                found.append(f"there is no module {step['run']}, or its name can't be used")
                continue
            wanted = manifests[step["run"]]["args"]
            check_args(args, {k: arg["kind"] for k, arg in wanted.items()})
            missing = [k for k, arg in wanted.items() if arg.get("needed") and k not in args]
            found += [f"{step['run']} needs {k}" for k in missing]
            names[name] = step["run"]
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
        elif "do" in step and step["do"] not in ACTIONS:
            found.append(f"there is no action {step['do']}")
        elif "do" in step:
            verb, (acts_on, wanted, needed) = step["do"], ACTIONS[step["do"]]
            if (verb == "holdMessage" and when != PRE_SEND) or (
                when in FOR_A_THREAD and verb not in TO_A_THREAD
            ):
                found.append(f"there is no {verb} when {when}")
            aims = ("message", "thread") if acts_on == "either" else (acts_on,)
            check_args(args, wanted | {name: name for name in aims})
            found += wrong_target(verb, args, aims, when)
            if verb == "joinThread":
                names[verb] = verb
            found += [f"{verb} needs {name}" for name in needed if name not in args]
            found += not_allowed(verb, args)
            if verb in ONLY_THE_FIRST and verb in verbs:
                found.append(f"there are two {verb}, and only the first counts")
            if not seen_if:
                found.append("there is an action before its first if")
            verbs.append(verb)
            to_day = to_day or (verb == "moveThread" and args.get("place") == {"id": "day"})
    if to_day and "setTimer" not in verbs:
        found.append("it moves a thread to day, and sets no timer to bring it back")
    return found


def wrong_target(verb, args, aims, when):
    """An action names what it acts on, and that is the trigger's message or this one's thread. If a
    module gave a thread, it can't be told here whether that is the one."""
    named = [name for name in aims if name in args]
    if len(named) != 1:
        yield f"{verb} needs {' or '.join(aims)}, and only one"
    elif named == ["message"] and args["message"] != {"ref": "trigger.message"}:
        yield f"{verb} acts only on trigger.message"
    elif named == ["thread"] and "id" in args["thread"]:
        yield f"{verb} can't act on a thread you picked, only on the one that this is in"
    elif verb == "deleteForGood" and named == ["thread"] and when not in FOR_A_THREAD:
        yield f"{verb} takes the message when {when}"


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
    """It has the keys of a rule and no others, and so has each step."""
    texts = [rule["name"], rule.get("description", "")]
    return (
        set(rule) <= KEYS
        and all(isinstance(t, str) for t in texts)
        and all(map(is_step, rule["steps"]))
    )


def is_step(step):
    match step:
        case {"stop": True}:
            return set(step) == {"stop"}
        case {"if": [str(ref), "exists" | "missing"]}:
            return set(step) == {"if"} and bool(REF.fullmatch(ref))
        case {"if": [str(ref), op, [_, *_] as values]}:
            known = set(step) == {"if"} and op in OPS and len(values) <= 20
            return known and bool(REF.fullmatch(ref)) and all(map(is_value, values))
        case {"run": name}:
            known = set(step) <= {"run", "as", "args"}
        case {"do": name}:
            known = set(step) <= {"do", "args"}
        case _:
            return False
    args = step.get("args", {"none": True})
    names = [name, step.get("as", name), *args]
    named = all(isinstance(n, str) and NAME.fullmatch(n) for n in names)
    return known and bool(args) and named and all(map(is_value, args.values()))


def is_value(value):
    """Text, a number, true or false, a reference, or an ID."""
    match value:
        case {"ref": str(name)}:
            return len(value) == 1 and bool(REF.fullmatch(name))
        case {"id": str(name)}:
            return len(value) == 1 and bool(PICKED.fullmatch(name))
    return isinstance(value, str | int | float)


def not_allowed(verb, args):
    """What is of the right kind, and still can't be used."""

    def picked(name):
        return args[name].get("id") if isinstance(args.get(name), dict) else None

    text = args.get("text", "")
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
    if verb == "setMessage" and not set(args) & set(FIELDS):
        yield "setMessage needs a field"
    if verb == "setMessage":
        for name, given in args.items():
            literal = not isinstance(given, dict)
            if name in FIELDS and literal and given not in FIELDS[name]["allowed"]:
                yield f"{name} can't be {given}"
