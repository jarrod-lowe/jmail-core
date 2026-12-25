"""Nothing the agent runs may show mail, summaries or replies.

Commands print with `say`, whose text is made of fixed words, counts, model names
and opaque IDs. While a command runs, everything else that would reach the terminal
(print, warnings, logging, library chatter) goes nowhere, and an exception is shown
as its type, its AWS error code and our line number: never its message, which may
quote mail.
"""

from __future__ import annotations

import io
import logging
import re
import sys
import traceback
import warnings
from collections.abc import Callable
from pathlib import Path

_out = None  # the real stdout while everything else is silenced
_HERE = Path(__file__).resolve().parent


class SafeError(RuntimeError):
    """An error whose message is safe to print. Never put mail or a reply in one."""


class _Nowhere(io.TextIOBase):
    def write(self, s: str) -> int:
        return len(s)


def say(text: str) -> None:
    print(text, file=_out or sys.stdout, flush=True)


def describe(exc: BaseException) -> str:
    """An exception without its message."""
    code = ""
    response = getattr(exc, "response", None)
    if isinstance(response, dict):
        found = str(response.get("Error", {}).get("Code", ""))
        code = f" ({found})" if re.fullmatch(r"[A-Za-z0-9.]{1,60}", found) else ""
    where = ""
    for frame in traceback.extract_tb(exc.__traceback__):
        path = Path(frame.filename)
        if path.parent == _HERE:
            where = f" at {path.name}:{frame.lineno}"
    return f"{type(exc).__name__}{code}{where}"


def run(fn: Callable[[], object], silence: bool = True) -> int:
    """Run a command and return its exit code. Only `say` is heard if `silence`."""
    global _out
    saved = sys.stdout, sys.stderr, logging.root.manager.disable
    if silence:
        _out = sys.stdout
        sys.stdout = sys.stderr = _Nowhere()
        logging.disable(logging.CRITICAL)
    try:
        with warnings.catch_warnings():
            warnings.simplefilter("ignore")
            fn()
        return 0
    except SafeError as exc:
        say(f"Stopped: {exc}")
        return 2
    except (KeyboardInterrupt, EOFError):
        say("Stopped. What was finished is saved: run the same command to go on.")
        return 130
    except BaseException as exc:
        say(f"Failed: {describe(exc)}. The message is hidden, as it may quote mail.")
        return 1
    finally:
        sys.stdout, sys.stderr = saved[:2]
        logging.disable(saved[2])
        _out = None
