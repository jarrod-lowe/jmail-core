"""Rules as text, one step a line, and back. Each line is one JSON step, and nothing is lost.

    rule power-bill "Power bill"
      | Why the rule is here. As many lines as you like, above the steps.
      run dates as pay from=bill.due daysBefore=3
      if message.from is "a@shop.example", "b@shop.example"
      moveTo place:day day=pay.day
      stop

- A line that starts with `|` is the description. No step can start with one.
- A reference has a dot: `bill.due`.
- A constant the user picked has a colon, with its kind first: `place:day`.
- Text is in quotes. Numbers, `true` and `false` are bare.
- An argument with no name is called `value` in the JSON.
"""

import json
import re

TOKEN = re.compile(r'\s*("(?:[^"\\]|\\.)*"|[,=]|[^\s,="]+)')
NAME = re.compile(r"[A-Za-z][\w-]*")
REF = re.compile(r"[A-Za-z][\w-]*\.[A-Za-z]\w*")
CONSTANT = re.compile(r"([A-Za-z]+):([\w-]+)")
NUMBER = re.compile(r"-?\d+(\.\d+)?")
OPS = ("is", "isNot", "contains", "atLeast", "exists")


def parse(text):
    rules = []
    for number, line in enumerate(text.split("\n"), 1):
        if not line.strip() or line.strip().startswith("#"):
            continue
        try:
            if line.lstrip().startswith("|"):
                describe(rules[-1], line.lstrip()[1:].removeprefix(" "))
                continue
            words = split(line)
            if words[0] == "rule":
                _, rule_id, name = words
                rules.append({"id": rule_id, "name": json.loads(name), "steps": []})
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
        if not REF.fullmatch(ref) or op not in OPS or (op == "exists") == bool(values):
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
    return step | ({"with": args} if args else {})


def parse_args(words):
    args = {}
    while words:
        name = "value"
        if words[1:2] == ["="]:
            name, words = words[0], words[2:]
            if name == "value":
                raise ValueError("value is the argument with no name")
        if name in args or not words:
            raise ValueError(f"{name} is given twice, or has no value")
        args[name] = parse_value(words[0])
        words = words[1:]
    return args


def parse_value(word):
    if word.startswith('"') or NUMBER.fullmatch(word) or word in ("true", "false"):
        return json.loads(word)
    if match := CONSTANT.fullmatch(word):
        return {match[1]: match[2]}
    if REF.fullmatch(word):
        return {"ref": word}
    raise ValueError(f"{word} is not a value: text needs quotes")


def show(rules):
    return "\n\n".join("\n".join(show_rule(rule)) for rule in rules)


def show_rule(rule):
    about = rule["description"].split("\n") if "description" in rule else []
    head = f"rule {rule['id']} {quote(rule['name'])}"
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
        # The unnamed argument goes first.
        args = sorted(step.get("with", {}).items(), key=lambda item: item[0] != "value")
        words += [("" if k == "value" else f"{k}=") + show_value(v) for k, v in args]
    return "  " + " ".join(words)


def show_value(value):
    if not isinstance(value, dict):
        return quote(value)
    ((kind, name),) = value.items()
    return name if kind == "ref" else f"{kind}:{name}"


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
