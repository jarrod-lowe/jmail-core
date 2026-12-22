"""A small Amazon States Language interpreter, for testing the orchestrator's
state machine as data (tests/test_orchestrator_asl.py).

It covers only what infra/orchestrator.asl.json uses, in the JSONPath query
language: Pass, Task, Choice, Wait, Succeed and Fail states; Parameters,
ResultSelector, ResultPath and Catch; reference paths with `[n]`; the
context object's `$$.Execution.Name`; and the intrinsics States.Format,
States.MathAdd, States.StringSplit, States.ArrayGetItem and
States.StringToJson. Catchers match errors as Step Functions does (see
error_matches). Anything else raises, so the template can't quietly grow
past what the tests understand."""

from __future__ import annotations

import copy
import fnmatch
import json
import re
from collections.abc import Callable
from dataclasses import dataclass, field
from typing import Any

MISSING = object()


class TaskFailed(Exception):
    """A task's error, as Step Functions reports it: an error name and a cause."""

    def __init__(self, error: str, cause: str | None) -> None:
        super().__init__(f"{error}: {cause}")
        self.error = error
        self.cause = cause


class RuntimeFailure(Exception):
    """What Step Functions would fail with as States.Runtime: a bad path, say."""


def error_matches(error: str, names: list[str]) -> bool:
    """Whether a catcher's ErrorEquals matches an error, as Step Functions
    does it: States.ALL matches every error; States.TaskFailed matches every
    error but States.Timeout; any other name matches only itself."""
    if "States.ALL" in names and len(names) > 1:
        raise RuntimeFailure("States.ALL must be alone in its ErrorEquals")
    for name in names:
        if name == "States.ALL" or name == error:
            return True
        if name == "States.TaskFailed" and error != "States.Timeout":
            return True
    return False


def catcher_for(error: str, catchers: list[dict[str, Any]]) -> dict[str, Any] | None:
    """The first catcher, in order, that matches the error."""
    for i, catch in enumerate(catchers):
        if "States.ALL" in catch["ErrorEquals"] and i != len(catchers) - 1:
            raise RuntimeFailure("States.ALL must be in the last catcher")
    return next((c for c in catchers if error_matches(error, c["ErrorEquals"])), None)


def _get(data: Any, path: str, context: dict[str, Any]) -> Any:
    if path.startswith("$$"):
        data, path = context, path[1:]
    if not path.startswith("$"):
        raise RuntimeFailure(f"not a path: {path}")
    for name, index in re.findall(r"\.([A-Za-z_][\w]*)|\[(\d+)\]", path[1:]):
        if name:
            if not isinstance(data, dict) or name not in data:
                return MISSING
            data = data[name]
        else:
            i = int(index)
            if not isinstance(data, list) or i >= len(data):
                return MISSING
            data = data[i]
    return data


def get(data: Any, path: str, context: dict[str, Any]) -> Any:
    value = _get(data, path, context)
    if value is MISSING:
        raise RuntimeFailure(f"{path} is not in the input")
    return value


def _split_args(text: str) -> list[str]:
    out, depth, quote, cur = [], 0, False, ""
    for ch in text:
        if ch == "'" and not cur.endswith("\\"):
            quote = not quote
        elif not quote and ch == "(":
            depth += 1
        elif not quote and ch == ")":
            depth -= 1
        if ch == "," and depth == 0 and not quote:
            out.append(cur.strip())
            cur = ""
        else:
            cur += ch
    if cur.strip():
        out.append(cur.strip())
    return out


def _format(template: str, *args: Any) -> str:
    parts = template.split("{}")
    if len(parts) != len(args) + 1:
        raise RuntimeFailure(f"States.Format: {len(args)} arguments for {template!r}")
    out = parts[0]
    for arg, part in zip(args, parts[1:], strict=True):
        out += (arg if isinstance(arg, str) else json.dumps(arg)) + part
    return out


def _string_to_json(text: str) -> Any:
    try:
        return json.loads(text)
    except ValueError as exc:
        raise RuntimeFailure(f"States.StringToJson: not JSON: {text!r}") from exc


INTRINSICS: dict[str, Callable[..., Any]] = {
    "States.Format": _format,
    "States.MathAdd": lambda a, b: a + b,
    "States.StringSplit": lambda s, sep: [p for p in re.split(f"[{re.escape(sep)}]", s) if p],
    "States.ArrayGetItem": lambda a, i: a[i],
    "States.StringToJson": _string_to_json,
}


def evaluate(expr: str, data: Any, context: dict[str, Any]) -> Any:
    """A `.$` value: a reference path or an intrinsic function call."""
    expr = expr.strip()
    m = re.fullmatch(r"(States\.\w+)\((.*)\)", expr, re.S)
    if m:
        fn = INTRINSICS.get(m.group(1))
        if fn is None:
            raise NotImplementedError(f"intrinsic {m.group(1)}")
        return fn(*[_arg(a, data, context) for a in _split_args(m.group(2))])
    return get(data, expr, context)


def _arg(arg: str, data: Any, context: dict[str, Any]) -> Any:
    if arg.startswith("'"):
        return arg[1:-1].replace("\\'", "'")
    if arg.startswith("$") or arg.startswith("States."):
        return evaluate(arg, data, context)
    return json.loads(arg)


def template(spec: Any, data: Any, context: dict[str, Any]) -> Any:
    """Parameters or ResultSelector: keys ending `.$` are evaluated."""
    if isinstance(spec, dict):
        out = {}
        for k, v in spec.items():
            if k.endswith(".$"):
                out[k[:-2]] = evaluate(v, data, context)
            else:
                out[k] = template(v, data, context)
        return out
    if isinstance(spec, list):
        return [template(v, data, context) for v in spec]
    return spec


def put(data: Any, result_path: str | None, result: Any) -> Any:
    if result_path is None:
        return data
    if result_path == "$":
        return result
    names = re.fullmatch(r"\$((?:\.[A-Za-z_]\w*)+)", result_path)
    if not names:
        raise NotImplementedError(f"ResultPath {result_path}")
    out = copy.deepcopy(data)
    node = out
    keys = names.group(1).split(".")[1:]
    for k in keys[:-1]:
        node = node.setdefault(k, {})
    node[keys[-1]] = result
    return out


COMPARISONS = {
    "StringEquals": lambda v, x: isinstance(v, str) and v == x,
    "StringMatches": lambda v, x: isinstance(v, str) and fnmatch.fnmatchcase(v, x),
    "NumericEquals": lambda v, x: isinstance(v, int | float) and v == x,
    "NumericGreaterThan": lambda v, x: isinstance(v, int | float) and v > x,
    "NumericGreaterThanEquals": lambda v, x: isinstance(v, int | float) and v >= x,
}


def rule_holds(rule: dict[str, Any], data: Any, context: dict[str, Any]) -> bool:
    if "And" in rule:
        return all(rule_holds(r, data, context) for r in rule["And"])  # left to right
    if "Or" in rule:
        return any(rule_holds(r, data, context) for r in rule["Or"])
    if "Not" in rule:
        return not rule_holds(rule["Not"], data, context)
    path = rule["Variable"]
    if "IsPresent" in rule:
        return (_get(data, path, context) is not MISSING) == rule["IsPresent"]
    (op,) = [k for k in rule if k in COMPARISONS]
    return COMPARISONS[op](get(data, path, context), rule[op])


@dataclass
class Execution:
    status: str = "RUNNING"
    error: str | None = None
    cause: str | None = None
    path: list[str] = field(default_factory=list)  # every state entered, in order
    waits: list[int] = field(default_factory=list)  # each Wait state's seconds
    tasks: list[dict[str, Any]] = field(default_factory=list)  # each task's parameters
    output: Any = None


def run(
    definition: dict[str, Any],
    data: Any,
    tasks: dict[str, Callable[[dict[str, Any]], Any]],
    name: str = "stage1-20261223-000000",
    max_steps: int = 10_000,
) -> Execution:
    """Run to a Succeed or Fail state. `tasks` maps a Task's Resource to a
    function taking its parameters, returning its result or raising
    TaskFailed."""
    context = {"Execution": {"Name": name}}
    ex = Execution()
    state_name = definition["StartAt"]
    for _ in range(max_steps):
        state = definition["States"][state_name]
        ex.path.append(state_name)
        kind = state["Type"]
        nxt = state.get("Next")
        if kind == "Pass":
            result = template(state["Parameters"], data, context) if "Parameters" in state else data
            data = put(data, state.get("ResultPath", "$"), result)
        elif kind == "Task":
            params = template(state.get("Parameters", {}), data, context)
            ex.tasks.append(params)
            try:
                result = tasks[state["Resource"]](params)
            except TaskFailed as exc:
                catch = catcher_for(exc.error, state.get("Catch", []))
                if catch is None:
                    ex.status, ex.error, ex.cause = "FAILED", exc.error, exc.cause
                    return ex
                # Step Functions leaves Cause out when the task gave none.
                err = {"Error": exc.error}
                if exc.cause is not None:
                    err["Cause"] = exc.cause
                data = put(data, catch.get("ResultPath", "$"), err)
                nxt = catch["Next"]
            else:
                if "ResultSelector" in state:
                    result = template(state["ResultSelector"], result, context)
                data = put(data, state.get("ResultPath", "$"), result)
        elif kind == "Choice":
            nxt = next(
                (c["Next"] for c in state["Choices"] if rule_holds(c, data, context)),
                state.get("Default"),
            )
            if nxt is None:
                raise RuntimeFailure(f"{state_name}: no choice matched and no Default")
        elif kind == "Wait":
            seconds = get(data, state["SecondsPath"], context)
            if not isinstance(seconds, int) or seconds < 0:
                raise RuntimeFailure(f"{state_name}: SecondsPath gave {seconds!r}")
            ex.waits.append(seconds)
        elif kind == "Succeed":
            ex.status, ex.output = "SUCCEEDED", data
            return ex
        elif kind == "Fail":
            ex.status = "FAILED"
            ex.error = state.get("Error")
            ex.cause = (
                evaluate(state["CausePath"], data, context)
                if "CausePath" in state
                else state.get("Cause")
            )
            return ex
        else:
            raise NotImplementedError(kind)
        if nxt is None:
            raise RuntimeFailure(f"{state_name} has no Next")
        state_name = nxt
    raise RuntimeFailure(f"no end after {max_steps} states")
