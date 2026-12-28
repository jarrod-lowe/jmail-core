"""Short ways to write a rule's JSON in Python, for the tests and walk-throughs."""

from copy import deepcopy

from rulespike.types import ARRIVES

STOP = {"stop": True}


def ref(name):
    """A value that a `run` or the trigger gave."""
    return {"ref": name}


def pick(name):
    """The ID of something that the user picked."""
    return {"id": name}


def run(module, as_=None, **args):
    """`from` and `with` are words of Python's own, so those arguments are `from_` and `with_`."""
    name = {"as": as_} if as_ else {}
    args = {arg.rstrip("_"): value for arg, value in args.items()}
    return {"run": module} | name | ({"args": args} if args else {})


def when(name, op, *values):
    return {"if": [name, op, *([list(values)] if values else [])]}


def do(verb, **args):
    return {"do": verb} | ({"args": args} if args else {})


def rule(rule_id, *steps, name=None, **more):
    head = {"id": rule_id, "when": ARRIVES, "name": name or rule_id.capitalize()}
    return head | more | {"steps": list(steps)}


def on(trigger, *rules):
    """The same rules, for another trigger. Each is a copy, so a test can change it."""
    return [deepcopy(rule) | {"when": trigger} for rule in rules]


READ = run("message", message=ref("trigger.message"))  # nearly every rule starts with this


def changed(value, old, new):
    """The same JSON, with `new` wherever it had `old`."""
    if value == old:
        return deepcopy(new)
    if isinstance(value, dict):
        return {k: changed(v, old, new) for k, v in value.items()}
    return [changed(v, old, new) for v in value] if isinstance(value, list) else value


def without(rules, *steps):
    """The same rules, with these steps taken out."""
    return [rule | {"steps": [s for s in rule["steps"] if s not in steps]} for rule in rules]
