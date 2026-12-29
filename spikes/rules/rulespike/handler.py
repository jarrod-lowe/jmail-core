"""The rule handler. It knows four verbs, and nothing about mail.

`trigger` has the values that are there without a `run`.
`call(module, args, actions)` runs a module and returns its values. `actions` is what has been
collected so far: the handler passes it on without looking inside. A rule that raises an error
ends there, keeping what it had collected, and `on_error(rule, error)` is told. An action is
collected even if a value for it is missing, as None. `gives(verb, actions)` is what an action gives
the steps below it.
"""


def run_rules(rules, call, on_error, trigger=None, gives=lambda verb, actions: {}):
    """Run the rules from the top, until one stops, and return the actions asked for, in order."""
    actions = []
    for rule in rules:
        try:
            if run_rule(rule, call, actions, trigger or {}, gives):
                break
        except Exception as error:
            on_error(rule, error)
    return actions


def run_rule(rule, call, actions, trigger, gives):
    """Run one rule. True means that it reached a `stop`."""
    names = {"trigger": ("trigger", trigger)}
    for step in rule["steps"]:
        if "run" in step:
            given = {k: fill(v, names) for k, v in step.get("args", {}).items()}
            given = {k: v for k, v in given.items() if v["value"] is not None}
            values = call(step["run"], given, actions)
            names[step.get("as", step["run"])] = (step["run"], values)
        elif "if" in step:
            if not holds(step["if"], names):
                return False
        elif "do" in step:
            filled = {k: fill(v, names) for k, v in step.get("args", {}).items()}
            actions.append({"do": step["do"], "args": filled, "rule": rule["id"]})
            if values := gives(step["do"], actions):
                names[step["do"]] = (step["do"], values)
        elif "stop" in step:
            return True
        else:
            raise ValueError("not a step")
    return False


def fill(value, names):
    """A value, and the full name of where it came from. A missing one is None."""
    if not (isinstance(value, dict) and "ref" in value):
        return {"value": value, "source": None}
    name, _, key = value["ref"].partition(".")
    module, values = names.get(name, (name, {}))
    return {"value": values.get(key), "source": f"{module}.{key}"}


def holds(condition, names):
    ref, op, *rest = condition
    found = fill({"ref": ref}, names)["value"]
    if found is None:
        return op in ("isNot", "missing")
    if op in ("exists", "missing"):
        return op == "exists"
    wanted = [fill(value, names)["value"] for value in rest[0]]
    if op == "containsNot":
        # An exception that can't be read isn't ruled out, so then the rule does nothing.
        known = isinstance(found, str | list) and None not in wanted
        return known and not any(compare("contains", found, value) for value in wanted)
    matches = any(compare(op, found, value) for value in wanted if value is not None)
    return not matches if op == "isNot" else matches


def compare(op, found, wanted):
    if isinstance(found, list):
        # `contains` is about a whole item, and the other two about how one starts or ends.
        each = {"contains": "is", "startsWith": op, "endsWith": op}.get(op)
        return bool(each) and any(compare(each, one, wanted) for one in found)
    if isinstance(found, str) and isinstance(wanted, str):
        found, wanted = found.casefold(), wanted.casefold()
    if op == "contains":
        return isinstance(found, str) and isinstance(wanted, str) and wanted in found
    if op in ("startsWith", "endsWith"):
        if not (isinstance(found, str) and isinstance(wanted, str) and wanted.strip()):
            return False
        found, wanted = found.strip(), wanted.strip()
        return found.startswith(wanted) if op == "startsWith" else found.endswith(wanted)
    if op == "atLeast":
        return (
            isinstance(found, int | float) and isinstance(wanted, int | float) and found >= wanted
        )
    return found == wanted
