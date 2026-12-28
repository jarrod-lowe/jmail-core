"""The rule handler. It knows four verbs, and nothing about mail.

`call(module, args, actions)` runs a module and returns its values. `actions` is what has been
collected so far: the handler passes it on without looking inside. A rule that raises an error
ends there, keeping what it had collected, and `on_error(rule, error)` is told.
"""


def run_groups(groups, call, on_error):
    """Run each group's rules from the top, and return the actions asked for, in order."""
    actions = []
    for group in groups:
        for rule in group["rules"]:
            try:
                stopped = run_rule(rule, group["name"], call, actions)
            except Exception as error:
                on_error(rule, error)
                continue
            if stopped:
                if group["stopEndsEverything"]:
                    return actions
                break
    return actions


def run_rule(rule, group, call, actions):
    """Run one rule. True means that it reached a `stop`."""
    names = {}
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
            if all(f["value"] is not None for f in filled.values()):
                action = {"do": step["do"], "args": filled, "rule": rule["id"], "group": group}
                actions.append(action)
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
        return op == "contains" and wanted in found
    if isinstance(found, str) and isinstance(wanted, str):
        found, wanted = found.casefold(), wanted.casefold()
    if op == "contains":
        return isinstance(found, str) and isinstance(wanted, str) and wanted in found
    if op == "atLeast":
        return (
            isinstance(found, int | float) and isinstance(wanted, int | float) and found >= wanted
        )
    return found == wanted
