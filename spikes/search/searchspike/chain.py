"""Chained builds: carry a run on across CodeBuild's build limit.

In the spike's account every build is cut at 45 minutes (BUILD_TIMED_OUT),
whatever the project's timeout or the start-build override says; why is not
known. So a build works to a soft deadline, the build's real limit less a
margin, read from the build itself at start. Long loops call `check()`
between units of work; once the deadline passes they finish or roll back the
unit, save progress and raise `Deadline`. The runner then starts the next
build of the same project with the same overrides (`Runner.carry_on`), records
it in the spike bucket under the chain's ID, and exits 0.

A loop that runs past the deadline without calling `check()` (CPU work with
no check in it) would be killed at the build's real limit with no successor,
ending the chain. `Watchdog` is the backstop: a thread that, at the deadline,
logs where the main thread is and, if the work still hasn't stopped a minute
before the real limit, carries the chain on itself (`Runner.carry_on`, under
the same rules: progress saved, no stop marker, under the depth cap) and ends
the process. Exactly one successor starts: `carry_on` runs once per build,
whichever thread calls it first. Ending the process part way through the work
is what the build's kill would do a minute later anyway; every checkpoint is
a single atomic store write, so what was saved stays whole.

Outside CodeBuild (no CODEBUILD_BUILD_ID) there is no deadline and no chain:
`check()` never raises and `fits()` is always true.

A build that made no progress stops the chain rather than start a successor
that would do the same. Progress is checkpointed work, counted as it is saved
(`Work`): a store write that changed what was stored (a new chunk, shard,
cached reply, query set, probe, cursor; any key), a delete of something that
was there, or work saved outside the store (`saved_elsewhere`). That is the
store's content changing, which counts that resets each build can't fake. Not
progress: the progress report (state/progress.json), the chain's own records,
and a checkpoint rewritten as it was. An asynchronous wait (an index building,
a field backfilling, a cold probe's idle) saves nothing while it waits, so a
wait cut by the deadline counts as progress while it is within its own limit,
timed from when it first began (`waiting`, `waited`); past that the chain stops.

State, in the spike bucket (removed with it at teardown):
  state/chain/<chain>/depth-NNN.json   the build started to carry on at depth NNN
  state/chain/stop.json                `make spike-stop`: start no more successors
  state/chain/waits/<wait>.json        when a wait that spans builds began
"""

from __future__ import annotations

import os
import sys
import threading
import time
import traceback
from collections.abc import Callable, Iterator, Mapping
from contextlib import contextmanager
from dataclasses import dataclass, field
from typing import Any

from . import lineage

DEFAULT_BUILD_LIMIT_MIN = 45  # used when the build's own limit can't be read
DEFAULT_MARGIN_MIN = 8  # install, the final checkpoint, starting the successor
DEFAULT_MAX_DEPTH = 40  # successors in one chain: 41 builds, about 30 hours
WATCHDOG_GRACE_S = 60  # the watchdog acts this long before the build's real limit
CHAIN_EXIT = 4  # the chain stopped with an error: no successor was started

PREFIX = "state/chain/"
STOP_KEY = f"{PREFIX}stop.json"
WAITS = f"{PREFIX}waits/"
PROGRESS_KEY = "state/progress.json"  # checkpoint.Progress: reporting, not work

# Passed on to each successor as they are. SPIKE_FRESH among them: a rebuild cut
# by the deadline leaves the stale work in place until its replacement is saved,
# so the successor needs the same authorisation to carry on rebuilding it. Work
# already rebuilt is current under its lineage stamp and is never made again.
PASS_ON = (
    "SPIKE_STEP",
    "SPIKE_STAGE",
    "VECTORS",
    "SPIKE_LLM",
    "SPIKE_FRESH",
    "SPIKE_DEADLINE_MARGIN_MIN",
    "SPIKE_BUILD_LIMIT_MIN",
    "SPIKE_MAX_CHAIN_DEPTH",
)


class Deadline(BaseException):
    """The build's work budget is spent: progress is saved, a successor carries on.

    A BaseException, so the `except Exception` that records a rejected filter
    (M2) or a failed fetch can't swallow it."""


class ChainError(RuntimeError):
    """The chain stops here, loudly: no successor is started."""


@dataclass
class Clock:
    """A soft deadline (epoch seconds) and a whole build's work budget."""

    deadline: float
    budget_s: float
    now: Callable[[], float] = time.time
    sleep: Callable[[float], None] = time.sleep
    killed_at: float | None = None  # the build's real limit, if known: the watchdog's cue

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
    """Whether a write to `key` can be progress: anything but the report and the chain."""
    return key != PROGRESS_KEY and not key.startswith(PREFIX)


@dataclass
class Work:
    """What one build saved that its successor won't redo."""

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
    """A wait cut by the deadline: progress within its limit, else the chain stops."""
    if elapsed_s > limit_s:
        raise ChainError(
            f"waited {elapsed_s / 60:.0f} minutes for {what}, past its limit of "
            f"{limit_s / 60:.0f}: no successor started. Check it by hand, then start again."
        )
    if _work is not None:
        _work.waits[what] = elapsed_s


def wait_key(name: str) -> str:
    return f"{WAITS}{chain_slug(name).replace(' ', '-')}.json"


@contextmanager
def waiting(store: Any, name: str, limit_s: float) -> Iterator[float]:
    """An asynchronous wait that may span builds. Yields when it first began
    (kept in the store). Cut by the deadline, it is this build's progress while
    within `limit_s` of that start (`waited`); entered past it, the chain stops.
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
    """A unit longer than a whole build's budget would chain forever: stop."""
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


def build_clock(
    codebuild: Any, build_id: str, env: Mapping[str, str], now: Callable[[], float] = time.time
) -> Clock:
    """The deadline: the build's start plus its real limit, less the margin.

    The limit and start come from BatchGetBuilds on the build's own ID. If
    that fails, the limit is SPIKE_BUILD_LIMIT_MIN (45) from now. When
    SPIKE_BUILD_LIMIT_MIN is set it also caps a longer reported limit."""
    margin = _number(env, "SPIKE_DEADLINE_MARGIN_MIN", DEFAULT_MARGIN_MIN)
    cap = _number(env, "SPIKE_BUILD_LIMIT_MIN", None)
    try:
        build = codebuild.batch_get_builds(ids=[build_id])["builds"][0]
        limit = float(build["timeoutInMinutes"])
        start = build["startTime"]
        start = start.timestamp() if hasattr(start, "timestamp") else float(start)
        source = "the build"
    except Exception as exc:  # read failed: assume the limit seen in this account
        print(f"chain: could not read this build's limit ({type(exc).__name__}: {exc})")
        limit, start, source = cap or DEFAULT_BUILD_LIMIT_MIN, now(), "the fallback"
    if cap is not None:
        limit = min(limit, cap)
    budget = (limit - (margin or 0)) * 60
    if budget <= 0:
        raise ChainError(
            f"a {limit:.0f}-minute build leaves no time after a {margin}-minute margin"
        )
    deadline = start + budget
    print(
        f"chain: build limit {limit:.0f} min (from {source}), margin {margin:.0f} min: "
        f"work stops at {time.strftime('%H:%M:%S', time.gmtime(deadline))} UTC",
        flush=True,
    )
    return Clock(deadline=deadline, budget_s=budget, now=now, killed_at=start + limit * 60)


# --- the runner's side ---


def chain_slug(chain_id: str) -> str:
    """A chain ID (a build ID, `project:uuid`) as a store key part."""
    return chain_id.replace(":", "-").replace("/", "-")


def depth_key(chain_id: str, depth: int) -> str:
    return f"{PREFIX}{chain_slug(chain_id)}/depth-{depth:03d}.json"


@dataclass
class Build:
    """This CodeBuild build's place in its chain, from its environment."""

    build_id: str
    depth: int
    chain_id: str
    env: dict[str, str] = field(default_factory=dict)

    @property
    def project(self) -> str:
        return self.build_id.split(":", 1)[0]

    @classmethod
    def from_env(cls, env: Mapping[str, str]) -> Build | None:
        build_id = env.get("CODEBUILD_BUILD_ID")
        if not build_id:
            return None
        try:
            depth = int(env.get("SPIKE_CHAIN_DEPTH") or 0)
        except ValueError as exc:
            raise ChainError(
                f"SPIKE_CHAIN_DEPTH is not a number: {env['SPIKE_CHAIN_DEPTH']}"
            ) from exc
        return cls(build_id, depth, env.get("SPIKE_CHAIN_ID") or build_id, dict(env))

    def max_depth(self) -> int:
        value = _number(self.env, "SPIKE_MAX_CHAIN_DEPTH", DEFAULT_MAX_DEPTH)
        return int(value or 0)

    def successor_overrides(self) -> list[dict[str, str]]:
        """The successor's environment overrides: this build's (FRESH included), depth + 1."""
        out = {k: self.env[k] for k in PASS_ON if self.env.get(k)}
        out.update(
            SPIKE_CHAIN_DEPTH=str(self.depth + 1),
            SPIKE_CHAIN_ID=self.chain_id,
        )
        return [{"name": k, "value": v, "type": "PLAINTEXT"} for k, v in out.items()]


class Runner:
    """Begins a build of a chain and, at the deadline, carries it on."""

    def __init__(
        self,
        store: Any,
        codebuild: Any,
        build: Build,
        clock: Clock,
        echo: Callable[[str], None] = print,
        watchdog: Callable[[Runner], Watchdog] | None = None,
    ) -> None:
        self.store = lineage.untracked(store, "progress")
        self.watchdog = watchdog or Watchdog  # used when the clock knows the real limit
        self.raw = store
        self.cb = codebuild
        self.build = build
        self.clock = clock
        self.echo = echo
        self.started = clock.now()
        self.work = Work()
        self._chaining = threading.Lock()
        self._carried = False

    def _say(self, text: str) -> None:
        self.echo(f"chain: {text}")

    def stopped(self) -> bool:
        return self.store.exists(STOP_KEY)

    def begin(self) -> bool:
        """False: exit at once, doing nothing (stopped, or another successor runs)."""
        b = self.build
        self._say(f"build {b.build_id}, depth {b.depth} of chain {b.chain_id}")
        if b.depth > 0:
            if self.stopped():
                self._say("stopped by make spike-stop: exiting without doing anything")
                return False
            key = depth_key(b.chain_id, b.depth)
            if self.store.exists(key):
                owner = self.store.get_json(key).get("build")
                if owner != b.build_id:
                    self._say(f"build {owner} already carries on depth {b.depth}: exiting")
                    return False
            else:  # started, but its predecessor stopped before recording it: claim it
                self.raw.put_json(key, {"build": b.build_id, "depth": b.depth, "claimed": True})
        return True

    def run(self, work: Callable[[], None]) -> str | None:
        """Begin, do `work` to the deadline counting what it saves, and at the
        deadline carry on. Returns the successor's build ID, if one started."""
        if not self.begin():
            return None
        dog = self.watchdog(self) if self.clock.killed_at is not None else None
        with working_to(self.clock), counting(self.work):
            if dog:
                dog.start()
            try:
                work()
            except Deadline as exc:
                return self.carry_on(exc)  # after the loop's own final checkpoint
            finally:
                if dog:
                    dog.stop()
        return None

    def carry_on(self, reason: BaseException) -> str | None:
        """At the deadline, after the final checkpoint: start one successor.

        Runs once per build: the main thread at its deadline or the watchdog,
        whichever comes first; a second call returns None.

        Returns its build ID, or None if none was started (stopped, or already
        started). Raises ChainError when the chain must stop with an error."""
        with self._chaining:
            if self._carried:
                return None
            self._carried = True
            return self._carry_on(reason)

    def _carry_on(self, reason: BaseException) -> str | None:
        b = self.build
        minutes = (self.clock.now() - self.started) / 60
        self._say(f"{reason} after {minutes:.0f} minutes of work: {self.work.describe()}")
        if not self.work.advanced:
            raise ChainError(
                f"build {b.build_id} made no progress in a whole build (depth {b.depth}): "
                "it saved no checkpoint and no wait advanced, so no successor started. A "
                "single unit of work may not fit in one build; see the log for the step it "
                "was on."
            )
        if self.stopped():
            self._say("stopped by make spike-stop: no successor started")
            return None
        nxt = b.depth + 1
        if nxt > b.max_depth():
            raise ChainError(
                f"chain {b.chain_id} reached its depth cap of {b.max_depth()} builds "
                "(SPIKE_MAX_CHAIN_DEPTH): no successor started. Check progress, then "
                "start again with make if it should go on."
            )
        key = depth_key(b.chain_id, nxt)
        if self.store.exists(key):
            owner = self.store.get_json(key).get("build")
            self._say(f"successor {owner} already started for depth {nxt}")
            return None
        resp = self.cb.start_build(
            projectName=b.project, environmentVariablesOverride=b.successor_overrides()
        )
        new_id = resp["build"]["id"]
        self.raw.put_json(
            key,
            {
                "build": new_id,
                "depth": nxt,
                "chain": b.chain_id,
                "from": b.build_id,
                "from_minutes": round(minutes, 1),
                "at": int(time.time()),
            },
        )
        self._say(f"started successor {new_id} (depth {nxt})")
        return new_id


class Watchdog:
    """A thread watching the main one: at the deadline it logs the main
    thread's stack (a loop with no `check()` in it shows where); `grace_s`
    before the build's real limit, if the work is still running, it carries
    the chain on and ends the process (`exit`; os._exit, since the main
    thread can't be stopped safely from outside: an exception thrown into it
    could land anywhere)."""

    def __init__(
        self,
        runner: Runner,
        grace_s: float = WATCHDOG_GRACE_S,
        poll_s: float = 5.0,
        exit: Callable[[int], None] = os._exit,
        main: int | None = None,
    ) -> None:
        clock = runner.clock
        assert clock.killed_at is not None
        self.runner = runner
        self.clock = clock
        self.act_at = max(clock.deadline, clock.killed_at - grace_s)
        self.poll_s = poll_s
        self.exit = exit
        self.main = main if main is not None else threading.main_thread().ident
        self._stop = threading.Event()
        self._thread = threading.Thread(target=self._watch, name="chain-watchdog", daemon=True)

    def start(self) -> None:
        self._thread.start()

    def stop(self) -> None:
        self._stop.set()
        if self._thread is not threading.current_thread():
            self._thread.join(timeout=5)

    def _say(self, text: str) -> None:
        self.runner.echo(f"chain: watchdog: {text}")
        sys.stdout.flush()

    def _where(self) -> str:
        frame = sys._current_frames().get(self.main)
        return "".join(traceback.format_stack(frame)) if frame else "(main thread gone)\n"

    def _watch(self) -> None:
        logged = False
        while not self._stop.wait(self.poll_s):
            now = self.clock.now()
            if now >= self.clock.deadline and not logged:
                logged = True
                self._say(f"the deadline has passed and the work runs on, at:\n{self._where()}")
            if now >= self.act_at:
                self._act()
                return

    def _act(self) -> None:
        if self._stop.is_set() or self.runner._carried:
            return  # the main thread stopped, or is carrying on, as it should
        left = (self.clock.killed_at or 0) - self.clock.now()
        self._say(
            f"the work did not stop at its deadline and the build is killed in {left:.0f} s; "
            f"carrying on from here. The main thread was at:\n{self._where()}"
        )
        reason = Deadline("the watchdog, the work having run past its deadline")
        code = 0
        try:
            self.runner.carry_on(reason)
        except ChainError as exc:
            self._say(f"chain stopped: {exc}")
            code = CHAIN_EXIT
        except Exception as exc:  # the successor may not have started: say so, end anyway
            self._say(f"carrying on failed: {type(exc).__name__}: {exc}")
            code = CHAIN_EXIT
        sys.stdout.flush()
        sys.stderr.flush()
        self.exit(code)


# --- the operator's side: status and stop ---


def _env_of(build: dict[str, Any]) -> dict[str, str]:
    env = (build.get("environment") or {}).get("environmentVariables") or []
    return {v["name"]: v.get("value", "") for v in env}


def latest_build(codebuild: Any, project: str) -> dict[str, Any] | None:
    ids = codebuild.list_builds_for_project(projectName=project, sortOrder="DESCENDING").get(
        "ids", []
    )
    if not ids:
        return None
    return codebuild.batch_get_builds(ids=ids[:1])["builds"][0]


def status(codebuild: Any, store: Any, project: str) -> list[str]:
    """The latest build, its depth and chain, and the chain's builds so far."""
    b = latest_build(codebuild, project)
    if b is None:
        return ["no builds"]
    env = _env_of(b)
    chain_id = env.get("SPIKE_CHAIN_ID") or b["id"]
    depth = int(env.get("SPIKE_CHAIN_DEPTH") or 0)
    lines = [
        f"latest build: {b['id']}",
        f"status: {b.get('buildStatus')} (phase {b.get('currentPhase')})",
        f"started: {b.get('startTime')}  ended: {b.get('endTime') or '-'}",
        f"step: {env.get('SPIKE_STEP')} stage: {env.get('SPIKE_STAGE')} "
        f"llm: {env.get('SPIKE_LLM')} vectors: {env.get('VECTORS')}",
        f"chain: {chain_id}, depth {depth} "
        f"(cap {env.get('SPIKE_MAX_CHAIN_DEPTH') or DEFAULT_MAX_DEPTH})",
    ]
    records = [k for k in store.list(f"{PREFIX}{chain_slug(chain_id)}/") if k.endswith(".json")]
    minutes = sum(store.get_json(k).get("from_minutes") or 0 for k in records)
    lines.append(f"successors recorded: {len(records)}, {minutes:.0f} build minutes before them")
    if store.exists(STOP_KEY):
        lines.append("STOPPED: make spike-stop was run; no successor will start")
    return lines


def stop(codebuild: Any, store: Any, project: str, echo: Callable[[str], None] = print) -> int:
    """Write the stop marker first (so no successor starts), then stop every
    queued or running build. Returns how many were stopped.

    A successor queued by a build that was chaining as the marker was written
    exits at once when it starts (it checks the marker); the second look stops
    it sooner."""
    store.put_json(STOP_KEY, {"at": int(time.time())})
    echo("stop marker written: no successor will start")
    done: set[str] = set()
    for _ in range(2):
        for build_id in running_builds(codebuild, project):
            if build_id not in done:
                codebuild.stop_build(id=build_id)
                echo(f"stopped {build_id}")
                done.add(build_id)
    if not done:
        echo("no build was running")
    return len(done)


def running_builds(codebuild: Any, project: str, look: int = 20) -> list[str]:
    ids = codebuild.list_builds_for_project(projectName=project, sortOrder="DESCENDING").get(
        "ids", []
    )[:look]
    if not ids:
        return []
    builds = codebuild.batch_get_builds(ids=ids)["builds"]
    # A queued build is IN_PROGRESS, in its QUEUED phase.
    return [b["id"] for b in builds if b.get("buildStatus") == "IN_PROGRESS"]


def clear_stop(store: Any) -> None:
    """A new chain started by hand: successors may start again."""
    if store.exists(STOP_KEY):
        store.delete(STOP_KEY)
