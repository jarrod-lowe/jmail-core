"""Short ways to write a rule's JSON in Python, for the tests and walk-throughs."""

from copy import deepcopy

from rulespike.types import ARRIVES, MOVED, TIME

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
    """What an action acts on is filled in where it isn't said: the trigger's message, and the
    thread that this is in. The rule is then written out in full, as any stored one is."""
    head = {"id": rule_id, "when": ARRIVES, "name": name or rule_id.capitalize()}
    return head | more | {"steps": aimed(steps)}


def aimed(steps):
    done, thread = [], "message.thread"
    for step in steps:
        verb = step.get("do") if isinstance(step, dict) else None
        args = step.get("args", {}) if verb else {}
        if verb in ON_THREAD and "thread" not in args:
            if thread == "message.thread" and READ not in done:
                done.append(READ)
            step = {"do": verb, "args": {"thread": ref(thread)} | args}
        elif "message" not in args and (
            verb == "joinThread" or (verb in ON_MESSAGE and "thread" not in args)
        ):
            step = {"do": verb, "args": {"message": ref("trigger.message")} | args}
        thread = "joinThread.thread" if verb == "joinThread" else thread
        done.append(step)
    return done


def on(trigger, *rules):
    """The same rules, for another trigger. Each is a copy, so a test can change it. Where that is
    about a thread, there is no message."""
    rules = [deepcopy(rule) | {"when": trigger} for rule in rules]
    if trigger in (TIME, MOVED):
        rules = without(rules, READ)
        for step in (step for rule in rules for step in rule["steps"] if isinstance(step, dict)):
            if step.get("do") in ON_MESSAGE and "message" in step["args"]:
                step["args"] = {"thread": ref("trigger.thread")} | step["args"]
                del step["args"]["message"]
        rules = changed(rules, ref("message.thread"), ref("trigger.thread"))
    return rules


ON_THREAD = ("tagThread", "labelThread", "unlabelThread", "moveThread", "setTimer")
ON_THREAD += ("addMessage", "finishMessages", "summariseThread")
ON_MESSAGE = ("setMessage", "holdMessage", "sendMessage", "notify", "deleteForGood")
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


def put_off(at):
    """The two steps that put a thread off until a date or a moment."""
    return [do("moveThread", place=pick("day")), do("setTimer", at=at, next=pick("now"))]


def later(place, hours):
    """The two steps that move a thread some hours from now."""
    from_now = run("dates", from_=ref("trigger.now"), plusHours=hours)
    return [from_now, do("setTimer", at=ref("dates.time"), next=pick(place))]
