"""Rules as text, one step a line, and back. Each line is one JSON step, and nothing is lost.

    rule power-bill "Power bill"
      | Why the rule is here. As many lines as you like, above the steps.
      run dates as pay from=bill.due daysBefore=3
      if message.from is "a@shop.example", "b@shop.example"
      moveThread place=day date=pay.day
      stop

- `when message.preSend` is the trigger of every rule below it. Above it, that is message.arrives.
- `off` after the name is for a rule that is turned off.
- A line that starts with `|` is the description. No step can start with one.
- A reference has a dot: `bill.due`.
- A bare word is the ID of something the user picked: `day`. What it is beside says of what kind.
- Text is in quotes. Numbers, `true` and `false` are bare.
- Every argument is `name=value`, and there are no other ways to write a value.
"""

import json
import re

from rulespike.types import ARRIVES

TOKEN = re.compile(r'\s*("(?:[^"\\]|\\.)*"|[,=]|[^\s,="]+)')
NAME = re.compile(r"[A-Za-z][\w-]*")
REF = re.compile(r"[A-Za-z][\w-]*\.[A-Za-z]\w*")
ID = re.compile(r"[A-Za-z][A-Za-z0-9_-]*")
NUMBER = re.compile(r"-?\d+(\.\d+)?")
OPS = ("is", "isNot", "contains", "containsNot", "startsWith", "endsWith", "atLeast")
OPS += ("exists", "missing")
ALONE = ("exists", "missing")  # these take no values


def parse(text):
    rules, when = [], ARRIVES
    for number, line in enumerate(text.split("\n"), 1):
        if not line.strip() or line.strip().startswith("#"):
            continue
        try:
            if line.lstrip().startswith("|"):
                describe(rules[-1], line.lstrip()[1:].removeprefix(" "))
                continue
            words = split(line)
            if words[0] == "when":
                (_, when) = words
                if not REF.fullmatch(when):
                    raise ValueError("expected: when, and a trigger")
            elif words[0] == "rule":
                _, rule_id, name, *off = words
                if off not in ([], ["off"]):
                    raise ValueError("only off can follow the name")
                enabled = {"enabled": False} if off else {}
                head = {"id": rule_id, "when": when, "name": json.loads(name)}
                rules.append(head | enabled | {"steps": []})
            else:
                rules[-1]["steps"].append(parse_step(words))
        except (ValueError, IndexError) as error:
            raise ValueError(f"line {number}: {line.strip()}: {error}") from error
    return rules


def describe(rule, line):
    if rule["steps"]:
        raise ValueError("a description goes above the steps")
    rule["description"] = f"{rule['description']}\n{line}" if "description" in rule else line


def split(line):
    words, at, line = [], 0, line.rstrip()
    while at < len(line):
        match = TOKEN.match(line, at)
        if not match:
            raise ValueError("a quote isn't closed")
        words.append(match[1])
        at = match.end()
    return words


def parse_step(words):
    verb, *rest = words
    if verb == "stop":
        if rest:
            raise ValueError("stop takes nothing")
        return {"stop": True}
    if verb == "if":
        ref, op, *values = rest
        if not REF.fullmatch(ref) or op not in OPS or (op in ALONE) == bool(values):
            raise ValueError("expected: if name.value operator values")
        if values and (len(values) % 2 == 0 or any(comma != "," for comma in values[1::2])):
            raise ValueError("values need commas between them")
        return {"if": [ref, op] + ([[parse_value(v) for v in values[::2]]] if values else [])}
    if not NAME.fullmatch(verb):
        raise ValueError("not a verb")
    if verb != "run":
        step = {"do": verb}
    else:
        step = {"run": rest.pop(0)}
        if rest[:1] == ["as"]:
            step["as"] = rest[1]
            rest = rest[2:]
        if not all(NAME.fullmatch(name) for name in step.values()):
            raise ValueError("not a name")
    args = parse_args(rest)
    return step | ({"args": args} if args else {})


def parse_args(words):
    names, equals, values = words[::3], words[1::3], words[2::3]
    if len(names) != len(values) or set(equals) - {"="} or not all(map(NAME.fullmatch, names)):
        raise ValueError("expected: name=value")
    if len(set(names)) != len(names):
        raise ValueError("an argument is given twice")
    return dict(zip(names, map(parse_value, values), strict=True))


def parse_value(word):
    if word.startswith('"') or NUMBER.fullmatch(word) or word in ("true", "false"):
        return json.loads(word)
    if ID.fullmatch(word):
        return {"id": word}
    if REF.fullmatch(word):
        return {"ref": word}
    raise ValueError(f"{word} is not a value: text needs quotes")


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
    head = (
        f"rule {rule['id']} {quote(rule['name'])}{' off' if rule.get('enabled') is False else ''}"
    )
    return [head, *(f"  | {line}" for line in about), *map(show_step, rule["steps"])]


def show_step(step):
    if "stop" in step:
        words = ["stop"]
    elif "if" in step:
        ref, op, *rest = step["if"]
        words = ["if", ref, op] + [", ".join(map(show_value, values)) for values in rest]
    else:
        words = ["run", step["run"]] if "run" in step else [step["do"]]
        words += ["as", step["as"]] if "as" in step else []
        words += [f"{name}={show_value(value)}" for name, value in step.get("args", {}).items()]
    return "  " + " ".join(words)


def show_value(value):
    if not isinstance(value, dict):
        return quote(value)
    ((_, name),) = value.items()  # {"ref": …} or {"id": …}, told apart by the dot
    return name


def quote(value):
    return json.dumps(value, ensure_ascii=False)


def to_json(rules):
    """The stored form, with a step on each line so that it can be read beside the text."""
    out = []
    for rule in rules:
        steps = ",\n".join(f"    {quote(step)}" for step in rule["steps"])
        head = quote({k: v for k, v in rule.items() if k != "steps"})[1:-1]
        out.append(f'  {{{head}, "steps": [\n{steps}\n  ]}}')
    return "[\n" + ",\n".join(out) + "\n]\n"
