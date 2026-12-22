"""The chain's watchdog: a build whose work runs past its deadline without a
check (CPU work with no check in it) still carries on, once, before the
build's real limit kills it. Real threads, short real times; no AWS."""

import threading
import time

import pytest

from searchspike import chain
from searchspike.checkpoint import MemoryStore
from tests.test_chain import ENV, FIRST, FakeCodeBuild, progressed


class Exits:
    """os._exit, recorded: the work loop below ends when it is called."""

    def __init__(self):
        self.codes = []
        self.called = threading.Event()

    def __call__(self, code):
        self.codes.append(code)
        self.called.set()


def chained(deadline_in=0.2, killed_in=0.5, store=None, env=ENV):
    """A runner whose deadline and real limit are this close, its watchdog
    acting 0.1 s before the limit."""
    now = time.time()
    clock = chain.Clock(deadline=now + deadline_in, budget_s=deadline_in, killed_at=now + killed_in)
    exits = Exits()
    said = []
    r = chain.Runner(
        store if store is not None else MemoryStore(),
        FakeCodeBuild(),
        chain.Build.from_env(env),
        clock,
        echo=said.append,
        watchdog=lambda r: chain.Watchdog(r, grace_s=0.1, poll_s=0.01, exit=exits),
    )
    return r, exits, said


def a_loop_with_no_check(r, exits, save=True):
    if save:
        progressed(r)
    t0 = time.time()
    while not exits.called.is_set() and time.time() - t0 < 5:
        sum(range(1000))  # CPU work, never calling chain.check
    chain.check("the next unit")  # the main thread gets there in the end


def test_the_watchdog_carries_on_once_when_the_work_runs_past_its_deadline():
    r, exits, said = chained()
    r.run(lambda: a_loop_with_no_check(r, exits))
    assert exits.codes == [0]
    assert len(r.cb.started) == 1  # the main thread's own carry_on started nothing more
    new = r.raw.get_json(chain.depth_key(FIRST, 1))["build"]
    assert new == r.cb.order[0]
    log = "\n".join(said)
    assert "the deadline has passed" in log
    assert "a_loop_with_no_check" in log  # where the main thread was


def test_without_progress_the_watchdog_stops_the_chain_loudly():
    r, exits, said = chained()
    r.run(lambda: a_loop_with_no_check(r, exits, save=False))
    assert exits.codes == [chain.CHAIN_EXIT]
    assert r.cb.started == []
    assert any("made no progress" in s for s in said)


def test_the_stop_marker_holds_for_the_watchdog_too():
    store = MemoryStore()
    store.put_json(chain.STOP_KEY, {"at": 0})
    r, exits, _ = chained(store=store)
    r.run(lambda: a_loop_with_no_check(r, exits))
    assert exits.codes == [0]
    assert r.cb.started == []


def test_work_that_stops_at_its_deadline_is_carried_on_by_the_main_thread_alone():
    r, exits, _ = chained(deadline_in=0.05, killed_in=0.3)

    def checks():
        progressed(r)
        while True:
            chain.check("a unit")
            time.sleep(0.01)

    r.run(checks)
    time.sleep(0.4)  # past the point the watchdog would act
    assert exits.codes == []
    assert len(r.cb.started) == 1


def test_work_that_finishes_leaves_the_watchdog_nothing_to_do():
    r, exits, _ = chained(deadline_in=0.1, killed_in=0.2)
    assert r.run(lambda: None) is None
    time.sleep(0.3)
    assert exits.codes == [] and r.cb.started == []


def test_no_watchdog_without_the_builds_real_limit():
    clock = chain.Clock(deadline=time.time() + 60, budget_s=60)
    made = []
    r = chain.Runner(
        MemoryStore(),
        FakeCodeBuild(),
        chain.Build.from_env(ENV),
        clock,
        echo=lambda s: None,
        watchdog=lambda r: made.append(r),
    )
    r.run(lambda: None)
    assert made == []


@pytest.mark.parametrize("grace", [60, 600])
def test_the_watchdog_acts_a_minute_before_the_kill_but_never_before_the_deadline(grace):
    clock = chain.build_clock(FakeCodeBuild(timeout=45), FIRST, {})
    assert clock.killed_at == clock.deadline + 8 * 60
    r = chain.Runner(MemoryStore(), FakeCodeBuild(), chain.Build.from_env(ENV), clock)
    dog = chain.Watchdog(r, grace_s=grace)
    assert dog.act_at == max(clock.deadline, clock.killed_at - grace)
