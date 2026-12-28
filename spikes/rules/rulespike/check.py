"""What is refused when a rule is saved. The handler relies on none of it to be safe."""

from rulespike.core import FIELDS, can_add, is_your_key, summary_of

ACTIONS = {
    "joinThread": {"to": "thread"},
    "tagThread": {"with": "text", "key": "tag"},
    "labelThread": {"with": "label"},
    "unlabelThread": {"with": "label"},
    "moveThread": {"to": "place", "day": "date", "wholeThread": "yesNo"},
    "moveThreadLater": {"to": "place", "hours": "number"},
    "addMessage": {"with": "type", "text": "text"},
    "finishNextSteps": {"with": "rule"},
    "summariseThread": {"with": "summariser", "text": "text"},
    "notify": {"phone": "yesNo"},
    "setMessage": {name: field["kind"] for name, field in FIELDS.items()},
}
LONGEST = 500  # characters in a description
LITERALS = {str: "text", bool: "yesNo", int: "number", float: "number"}


def problems(rule, manifests, yours=True):
    """Everything wrong with a rule, as text. An empty list means that it can be saved."""
    found, names, sender_checked = [], {}, False

    def kind(value):
        if not isinstance(value, dict):
            return LITERALS[type(value)]
        ((kind_, name),) = value.items()
        if kind_ != "ref":
            return kind_
        module, _, key = name.partition(".")
        declared = manifests[names[module]]["values"] if module in names else {}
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

    about = rule.get("description", "")
    if not isinstance(about, str) or len(about) > LONGEST:
        found.append(f"a description is text, of {LONGEST} characters at most")
    for step in rule["steps"]:
        if "run" in step:
            if step["run"] not in manifests or step.get("as") == "my":
                found.append(f"there is no module {step['run']}, or its name can't be used")
                continue
            check_args(step.get("args", {}), manifests[step["run"]]["args"])
            names[step.get("as", step["run"])] = step["run"]
        elif "if" in step:
            ref, op, *_ = step["if"]
            kind({"ref": ref})
            checks_sender = [("message.from", "is"), ("message.domain", "is")]
            sender_checked |= (ref, op) in [*checks_sender, ("contacts.groups", "contains")]
        elif "do" in step and step["do"] not in ACTIONS:
            found.append(f"there is no action {step['do']}")
        elif "do" in step:
            args, wanted = step.get("args", {}), ACTIONS[step["do"]]
            check_args(args, wanted)
            found.extend(not_allowed(step["do"], args))
            if step["do"] == "joinThread" and yours and not sender_checked:
                found.append("joinThread needs a check of who sent it, above it")
    return found


def not_allowed(verb, args):
    """Constants of the right kind that still can't be used."""
    main = args.get("with")
    kind = main if isinstance(main, dict) else {}
    if verb == "tagThread" and "key" not in args and "ref" not in kind:
        yield "a tag with no key of its own must be a module's value"
    if verb == "tagThread" and "key" in args and not is_your_key(args["key"]):
        yield "a key of your own starts with my."
    if verb == "addMessage" and "type" in kind and not can_add(kind["type"]):
        yield f"a rule can't add {kind['type']}: it is unknown, or it sends"
    if verb == "summariseThread" and (
        not summary_of(args) or ("text" in args and kind != {"summariser": "text"})
    ):
        yield "summariser:text needs text, and no other takes it"
    if verb == "setMessage":
        for name, given in args.items():
            literal = not isinstance(given, dict)
            if name in FIELDS and literal and given not in FIELDS[name]["allowed"]:
                yield f"{name} can't be {given}"
