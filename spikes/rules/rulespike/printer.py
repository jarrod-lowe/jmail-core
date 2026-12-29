"""This only prints rules, for people to read. A rule is JSON, and nothing may ever read this text.

It has no grammar, and can change whenever another way is clearer. So text and an ID can look the
same here, and only the JSON tells them apart.
"""

import json

from rulespike.types import ARRIVES


def show(rules):
    blocks, when = [], ARRIVES
    for rule in rules:
        if rule["when"] != when:
            when = rule["when"]
            blocks.append(f"when {when}")
        blocks.append("\n".join(show_rule(rule)))
    return "\n\n".join(blocks)


def show_rule(rule):
    about = rule["description"].split("\n") if "description" in rule else []
    off = " off" if rule.get("enabled") is False else ""
    head = f"rule {rule['id']} {quote(rule['name'])}{off}"
    return [head, *(f"  | {line}" for line in about), *map(show_step, rule["steps"])]


def show_step(step):
    if "stop" in step:
        words = ["stop"]
    elif "if" in step:
        ref, op, *rest = step["if"]
        words = ["if", ref, op, *map(show_values, rest)]
    else:
        words = ["run", step["run"]] if "run" in step else [step["do"]]
        words += ["as", step["as"]] if "as" in step else []
        words += [f"{name}={show_value(value)}" for name, value in step.get("args", {}).items()]
    return "  " + " ".join(words)


def show_values(values):
    """One value by itself, and several as the list that they are."""
    if len(values) == 1:
        return show_value(values[0])
    return quote([show_value(value) if isinstance(value, dict) else value for value in values])


def show_value(value):
    if not isinstance(value, dict):
        return quote(value)
    ((_, name),) = value.items()  # {"ref": …} or {"id": …}
    return name


def quote(value):
    return json.dumps(value, ensure_ascii=False)
