"""What is refused when a rule is saved. The handler relies on none of it to be safe."""

ACTIONS = {
    "joinThread": {"value": "thread"},
    "tagThread": {"value": "text", "my.*": "text"},
    "addLabel": {"value": "label"},
    "moveTo": {"value": "place", "day": "date", "wholeThread": "yesNo"},
    "moveLater": {"value": "place", "hours": "number"},
    "addMessage": {"value": "type", "text": "text"},
    "finish": {"value": "rule"},
    "markRead": {},
    "summary": {"value": "text", "text": "text"},
    "notify": {"value": "yesNo"},
    "senderKind": {"value": "text"},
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
            needs = wanted.get("my.*" if name.startswith("my.") else name)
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
            check_args(step.get("with", {}), manifests[step["run"]]["args"])
            names[step.get("as", step["run"])] = step["run"]
        elif "if" in step:
            ref, op, *_ = step["if"]
            kind({"ref": ref})
            checks_sender = [("message.from", "is"), ("message.domain", "is")]
            sender_checked |= (ref, op) in [*checks_sender, ("contacts.groups", "contains")]
        elif "do" in step and step["do"] not in ACTIONS:
            found.append(f"there is no action {step['do']}")
        elif "do" in step:
            args, wanted = step.get("with", {}), ACTIONS[step["do"]]
            if step["do"] == "tagThread" and not isinstance(args.get("value", {}), dict):
                found.append("a tag with no name of its own must be a module's value")
            check_args(args, wanted)
            if step["do"] == "joinThread" and yours and not sender_checked:
                found.append("joinThread needs a check of who sent it, above it")
    return found
