"""A build's part in a run: work to a deadline, then say what comes next.

In the spike's account every build is cut at 45 minutes (BUILD_TIMED_OUT),
whatever the project's timeout or the start-build override says; why is not
known. So a run is a Step Functions execution (infra/orchestrator.asl.json)
that starts one build after another. Each build works to a soft deadline,
its limit less a margin. Long loops call `check()` between units of work;
once the deadline passes they finish or roll back the unit, save progress
and raise `Deadline`. The build then ends, telling the state machine what
comes next through the exported variable SPIKE_NEXT (`run`, `report_next`):

  done          the work finished
  continue      the deadline came, with progress saved: start the next build
  wait:<s>      wait this many seconds (a cold probe's idle), then the next build
  stalled       no progress, or a unit that can never finish: stop the run

A build killed at its limit before it says anything (a loop with no check in
it) leaves SPIKE_NEXT at the buildspec's default, `none`; the state machine
treats that as a timeout: another iteration, but two in a row stop the run.
Every checkpoint is a single atomic store write, so a kill loses only the
unit in hand.

Outside CodeBuild (no CODEBUILD_BUILD_ID) there is no deadline and no
state machine: `check()` never raises, `fits()` is always true, and a cold
probe's idle is slept out in the process.

A build that made no progress says `stalled` rather than have the next
build do the same. Progress is checkpointed work, counted as it is saved
(`Work`): a store write that changed what was stored (a new chunk, shard,
cached reply, query set, probe, cursor; any key), a delete of something that
was there, or work saved outside the store (`saved_elsewhere`). That is the
store's content changing, which counts that reset each build can't fake. Not
progress: the progress report (state/progress.json), the chain's own wait
records, and a checkpoint rewritten as it was. An asynchronous wait (an
index building, a field backfilling) saves nothing while it waits, so a wait
cut by the deadline counts as progress while it is within its own limit,
timed from when it first began (`waiting`, `waited`); past that the run
stops.

State, in the spike bucket (removed with it at teardown):
  state/chain/waits/<wait>.json        when a wait that spans builds began
"""

from __future__ import annotations

import math
import time
from collections.abc import Callable, Iterator, Mapping
from contextlib import contextmanager
from dataclasses import dataclass, field
from typing import Any

from . import lineage

DEFAULT_BUILD_LIMIT_MIN = 45  # every build in this account is cut at 45 minutes
DEFAULT_MARGIN_MIN = 8  # install, re-checking finished steps, the final checkpoint

PREFIX = "state/chain/"
WAITS = f"{PREFIX}waits/"
PROGRESS_KEY = "state/progress.json"  # checkpoint.Progress: reporting, not work


class Deadline(BaseException):
    """The build's work budget is spent: progress is saved, the next build carries on.

    A BaseException, so the `except Exception` that records a rejected filter
    (M2) or a failed fetch can't swallow it."""


class ChainError(RuntimeError):
    """The run stops here, loudly: the build says `stalled`."""


@dataclass
class Clock:
    """A soft deadline (epoch seconds) and a whole build's work budget."""

    deadline: float
    budget_s: float
    now: Callable[[], float] = time.time
    sleep: Callable[[float], None] = time.sleep

    def remaining(self) -> float:
        return self.deadline - self.now()

    def passed(self) -> bool:
        return self.now() >= self.deadline

    def fits(self, seconds: float) -> bool:
        return self.now() + seconds <= self.deadline


_clock: Clock | None = None


@contextmanager
def working_to(clock: Clock | None) -> Iterator[Clock | None]:
    """Every check() inside works to this clock's deadline."""
    global _clock
    before, _clock = _clock, clock
    try:
        yield clock
    finally:
        _clock = before


def current() -> Clock | None:
    return _clock


def check(what: str) -> None:
    """Raise Deadline if the deadline has passed; call it before a unit of work."""
    if _clock is not None and _clock.passed():
        raise Deadline(f"deadline reached before {what}")


def fits(seconds: float) -> bool:
    """Whether `seconds` of work would finish before the deadline."""
    return _clock is None or _clock.fits(seconds)


def now() -> float:
    return _clock.now() if _clock is not None else time.time()


def sleep(seconds: float) -> None:
    if seconds > 0:
        (_clock.sleep if _clock is not None else time.sleep)(seconds)


def remaining() -> float | None:
    return _clock.remaining() if _clock is not None else None


# --- progress: the work a build saved ---


def is_work(key: str) -> bool:
    """Whether a write to `key` can be progress: anything but the report and wait records."""
    return key != PROGRESS_KEY and not key.startswith(PREFIX)


@dataclass
class Work:
    """What one build saved that the next build won't redo."""

    saved: int = 0  # checkpoint writes since the first that changed the store
    first: str | None = None  # the first of them
    waits: dict[str, float] = field(default_factory=dict)  # wait -> seconds so far

    @property
    def advanced(self) -> bool:
        return bool(self.saved or self.waits)

    def describe(self) -> str:
        parts = []
        if self.saved:
            parts.append(f"{self.saved} checkpoint(s) saved, the first {self.first}")
        parts += [f"waited {s / 60:.0f} min so far for {w}" for w, s in self.waits.items()]
        return "; ".join(parts) or "nothing saved"


_work: Work | None = None


@contextmanager
def counting(work: Work | None) -> Iterator[Work | None]:
    """Every store write inside is counted in `work`."""
    global _work
    before, _work = _work, work
    try:
        yield work
    finally:
        _work = before


def watching(key: str) -> bool:
    """Whether a write to `key` must be compared with what is stored: only
    until the build's first change, so a build pays one read, not one a write."""
    return _work is not None and not _work.saved and is_work(key)


def saved(key: str, changed: bool = True) -> None:
    """A store write (or delete) of `key`; `changed`: it changed what was stored."""
    if _work is not None and changed and is_work(key):
        _work.saved += 1
        _work.first = _work.first or key


def saved_elsewhere(what: str) -> None:
    """Work saved outside the store (an upload straight to S3)."""
    saved(what)


def waited(what: str, elapsed_s: float, limit_s: float) -> None:
    """A wait cut by the deadline: progress within its limit, else the run stops."""
    if elapsed_s > limit_s:
        raise ChainError(
            f"waited {elapsed_s / 60:.0f} minutes for {what}, past its limit of "
            f"{limit_s / 60:.0f}. Check it by hand, then start again."
        )
    if _work is not None:
        _work.waits[what] = elapsed_s


def wait_key(name: str) -> str:
    slug = name.replace(":", "-").replace("/", "-").replace(" ", "-")
    return f"{WAITS}{slug}.json"


@contextmanager
def waiting(store: Any, name: str, limit_s: float) -> Iterator[float]:
    """An asynchronous wait that may span builds. Yields when it first began
    (kept in the store). Cut by the deadline, it is this build's progress while
    within `limit_s` of that start (`waited`); entered past it, the run stops.
    Once it ends, or fails, the start is cleared: the next attempt starts anew."""
    plain = lineage.untracked(store, "chain")
    key = wait_key(name)
    if plain.exists(key):
        since = float(plain.get_json(key)["since"])
        waited(name, now() - since, limit_s)
    else:
        since = now()
        plain.put_json(key, {"wait": name, "since": since, "limit_s": limit_s})
    try:
        yield since
    except Deadline:
        waited(name, now() - since, limit_s)
        raise
    except BaseException:
        plain.delete(key)
        raise
    plain.delete(key)


def require_fits_a_build(seconds: float, what: str) -> None:
    """A unit longer than a whole build's budget would loop forever: stop."""
    if _clock is not None and seconds > _clock.budget_s:
        raise ChainError(
            f"{what} needs {seconds / 60:.0f} minutes, more than one build's work budget "
            f"of {_clock.budget_s / 60:.0f} minutes: it can never finish. Shorten it "
            "(or lower SPIKE_DEADLINE_MARGIN_MIN) and start again."
        )


# --- the build's limit ---


def _number(env: Mapping[str, str], name: str, default: float | None) -> float | None:
    value = env.get(name)
    if value in (None, ""):
        return default
    try:
        return float(value)
    except ValueError as exc:
        raise ChainError(f"{name}: {value!r} is not a number of minutes") from exc


def build_clock(env: Mapping[str, str], now: Callable[[], float] = time.time) -> Clock:
    """The deadline: the build's start plus its limit, less the margin.

    The start is CODEBUILD_START_TIME (epoch milliseconds, set by CodeBuild),
    or now if it is missing. The limit is SPIKE_BUILD_LIMIT_MIN, 45 by default:
    what every build in this account gets. The build can't read its own limit:
    its role may not call CodeBuild."""
    margin = _number(env, "SPIKE_DEADLINE_MARGIN_MIN", DEFAULT_MARGIN_MIN) or 0
    limit = _number(env, "SPIKE_BUILD_LIMIT_MIN", DEFAULT_BUILD_LIMIT_MIN) or 0
    started = _number(env, "CODEBUILD_START_TIME", None)
    start = started / 1000 if started else now()
    budget = (limit - margin) * 60
    if budget <= 0:
        raise ChainError(
            f"a {limit:.0f}-minute build leaves no time after a {margin:.0f}-minute margin"
        )
    deadline = start + budget
    print(
        f"chain: build limit {limit:.0f} min, margin {margin:.0f} min: "
        f"work stops at {time.strftime('%H:%M:%S', time.gmtime(deadline))} UTC",
        flush=True,
    )
    return Clock(deadline=deadline, budget_s=budget, now=now)


# --- what comes next ---


DONE = "done"
CONTINUE = "continue"
STALLED = "stalled"
WAIT = "wait:"
NEXT_FILE_ENV = "SPIKE_NEXT_FILE"  # where the buildspec reads SPIKE_NEXT from


class IdleWait(BaseException):
    """The work needs the index left alone for `seconds`: end the build, and
    let the state machine wait (a cold probe's idle). A BaseException, so a
    broad `except Exception` can't swallow it."""

    def __init__(self, seconds: float, why: str) -> None:
        super().__init__(why)
        self.seconds = seconds


def wait_signal(seconds: float) -> str:
    """wait:<whole seconds>, rounded up, so the idle is never cut short."""
    return f"{WAIT}{max(0, math.ceil(seconds))}"


def run(work: Callable[[], None], clock: Clock, echo: Callable[[str], None] = print) -> str:
    """Do `work` to the clock's deadline, counting what it saves, and return
    what comes next: done, continue, wait:<seconds> or stalled."""
    counted = Work()
    started = clock.now()

    def say(text: str) -> None:
        echo(f"chain: {text}")

    with working_to(clock), counting(counted):
        try:
            work()
        except Deadline as exc:
            minutes = (clock.now() - started) / 60
            say(f"{exc} after {minutes:.0f} minutes of work: {counted.describe()}")
            if not counted.advanced:
                say(
                    "no progress in a whole build: it saved no checkpoint and no wait "
                    "advanced. A single unit of work may not fit in one build; the last "
                    "== <step> line above names the step."
                )
                return STALLED
            return CONTINUE
        except IdleWait as exc:
            say(f"{exc}: ending the build; the state machine waits {exc.seconds:.0f} s")
            return wait_signal(exc.seconds)
        except ChainError as exc:
            say(f"the run must stop: {exc}")
            return STALLED
    return DONE


def report_next(signal: str, env: Mapping[str, str], echo: Callable[[str], None] = print) -> None:
    """Write `signal` where the buildspec exports it from as SPIKE_NEXT."""
    path = env.get(NEXT_FILE_ENV)
    if not path:
        raise ChainError(f"{NEXT_FILE_ENV} is not set: the buildspec sets it")
    with open(path, "w") as f:
        f.write(signal + "\n")
    echo(f"chain: next: {signal}")
