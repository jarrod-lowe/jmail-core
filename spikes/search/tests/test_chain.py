"""Chained builds: the deadline, and how a build carries on. No AWS: a fake
CodeBuild client and an in-memory store."""

from pathlib import Path

import pytest

from searchspike import chain
from searchspike.checkpoint import MemoryStore, Progress

PROJECT = "jmail-spike-search"
FIRST = f"{PROJECT}:first-0000"
T0 = 1_800_000_000.0  # the build's start, epoch seconds


class FakeTime:
    def __init__(self, t=T0):
        self.t = t

    def now(self):
        return self.t

    def sleep(self, s):
        self.t += s


ENV = {
    "CODEBUILD_BUILD_ID": FIRST,
    "CODEBUILD_START_TIME": str(int(T0 * 1000)),
    "SPIKE_STEP": "stage1",
    "SPIKE_STAGE": "stage1",
    "VECTORS": "real",
    "SPIKE_LLM": "haiku-4-5",
    "SPIKE_FRESH": "1",
    "SPIKE_CHAIN_ID": "stage1-20261223T101500Z",
    "SPIKE_ITERATION": "1",
}


# --- the deadline ---


def test_deadline_is_45_minutes_from_the_builds_start_less_the_margin():
    clock = chain.build_clock(ENV, now=lambda: T0 + 90)
    assert clock.deadline == T0 + (45 - 8) * 60  # from the start, not from now
    assert clock.budget_s == 37 * 60


def test_the_margin_and_limit_are_configurable():
    clock = chain.build_clock(dict(ENV, SPIKE_DEADLINE_MARGIN_MIN="5"))
    assert clock.deadline == T0 + 40 * 60
    assert chain.build_clock(dict(ENV, SPIKE_BUILD_LIMIT_MIN="120")).budget_s == 112 * 60


def test_without_the_start_time_the_deadline_runs_from_now():
    env = {k: v for k, v in ENV.items() if k != "CODEBUILD_START_TIME"}
    clock = chain.build_clock(env, now=lambda: T0 + 100)
    assert clock.deadline == T0 + 100 + 37 * 60


def test_a_margin_that_leaves_nothing_is_an_error():
    with pytest.raises(chain.ChainError):
        chain.build_clock(dict(ENV, SPIKE_DEADLINE_MARGIN_MIN="45"))
    with pytest.raises(chain.ChainError, match="not a number"):
        chain.build_clock(dict(ENV, SPIKE_BUILD_LIMIT_MIN="soon"))


def test_check_raises_only_once_the_deadline_passes():
    t = FakeTime()
    clock = chain.Clock(deadline=T0 + 60, budget_s=60, now=t.now, sleep=t.sleep)
    chain.check("outside any build")  # no clock: never
    with chain.working_to(clock):
        chain.check("a unit")
        assert chain.fits(60) and not chain.fits(61)
        t.t += 60
        with pytest.raises(chain.Deadline):
            chain.check("a unit")
    assert chain.current() is None


def test_a_deadline_is_not_an_exception_a_broad_except_swallows():
    with pytest.raises(chain.Deadline):
        try:
            raise chain.Deadline("x")
        except Exception:  # noqa: S110 (what M2 does with a rejected filter)
            pass


def test_a_unit_longer_than_a_whole_build_fails_loudly():
    clock = chain.Clock(deadline=T0 + 600, budget_s=600)
    with chain.working_to(clock), pytest.raises(chain.ChainError, match="never finish"):
        chain.require_fits_a_build(601, "a cold probe")
    chain.require_fits_a_build(10**9, "anything, outside a build")


# --- what comes next ---


def clock(t=None):
    t = t or FakeTime()
    return chain.Clock(deadline=T0 + 37 * 60, budget_s=37 * 60, now=t.now, sleep=t.sleep)


def run(work, t=None):
    return chain.run(work, clock(t), echo=lambda s: None)


def deadline_after(work):
    def go():
        work()
        raise chain.Deadline("deadline")

    return go


def saves(store):
    """A checkpoint saved during the build, as a step saves one."""
    return lambda: store.put_bytes(f"vectors/chunk-{len(store.list('vectors/')):03d}.npy", b"v")


def test_work_that_finishes_is_done():
    assert run(lambda: None) == chain.DONE


def test_a_deadline_after_saved_progress_is_continue():
    assert run(deadline_after(saves(MemoryStore()))) == chain.CONTINUE


def test_a_deadline_with_no_progress_is_stalled():
    store = MemoryStore()
    Progress(store).update("embed-jmap", done=500)

    def touched_only():
        Progress(store).update("embed-jmap", done=500)  # the report: not work

    said = []
    assert chain.run(deadline_after(touched_only), clock(), echo=said.append) == chain.STALLED
    assert any("no progress" in s for s in said)


def test_an_idle_wait_ends_the_build_with_the_seconds_rounded_up():
    def idle():
        raise chain.IdleWait(2099.2, "cold probe 1/5 needs 2099 s more idle")

    assert run(idle) == "wait:2100"
    assert chain.wait_signal(-3) == "wait:0"


def test_an_idle_wait_needs_no_saved_progress():
    def idle():
        raise chain.IdleWait(60, "idle")

    assert run(idle).startswith(chain.WAIT)


def test_a_run_that_must_stop_is_stalled():
    def too_long():
        chain.require_fits_a_build(10**6, "a unit")

    assert run(too_long) == chain.STALLED


def test_other_errors_are_not_signals_they_fail_the_build():
    def boom():
        raise RuntimeError("a real failure")

    with pytest.raises(RuntimeError):
        run(boom)


def test_signals_are_not_exceptions_a_broad_except_swallows():
    for signal in (chain.Deadline("x"), chain.IdleWait(1, "x")):
        with pytest.raises(BaseException) as exc:
            try:
                raise signal
            except Exception:  # noqa: S110 (what M2 does with a rejected filter)
                pass
        assert exc.value is signal


def test_the_build_reports_what_comes_next_where_the_buildspec_reads_it(tmp_path):
    path = tmp_path / "spike-next.txt"
    chain.report_next("wait:2100", {chain.NEXT_FILE_ENV: str(path)}, echo=lambda s: None)
    assert path.read_text().strip() == "wait:2100"
    with pytest.raises(chain.ChainError):
        chain.report_next("done", {}, echo=lambda s: None)


def test_no_build_can_start_another():
    text = Path(chain.__file__).read_text()
    for gone in ("start_build", "batch_get_builds", "Watchdog", "successor", "STOP_KEY"):
        assert gone not in text, gone
    assert not hasattr(chain, "Runner") and not hasattr(chain, "Build")


# --- what counts as progress ---


def test_progress_is_a_changed_checkpoint_not_the_progress_report():
    store = MemoryStore()
    store.put_json("state/cursor-jmap-items.json", {"page": 3})

    def report_only():
        # Counts that reset each build look the same build after build: not work.
        Progress(store).update("load-stage1", done=1000)
        store.put_json("state/cursor-jmap-items.json", {"page": 3})  # rewritten as it was
        store.put_json(chain.wait_key("index i ACTIVE"), {"since": 1})  # a wait record

    assert run(deadline_after(report_only)) == chain.STALLED


def test_two_builds_saving_the_same_amount_both_progress():
    store = MemoryStore()

    def save_two(n):
        def work():
            for i in range(n, n + 2):
                store.put_json(f"state/vectors/loaded-{i}.json", {"count": 500})
            Progress(store).update("load-stage1", done=1000)  # the same each build

        return work

    assert run(deadline_after(save_two(0))) == chain.CONTINUE
    assert run(deadline_after(save_two(2))) == chain.CONTINUE


def test_a_changed_or_deleted_checkpoint_is_progress():
    store = MemoryStore()
    store.put_json("state/cursor-jmap-items.json", {"page": 3})
    change = deadline_after(lambda: store.put_json("state/cursor-jmap-items.json", {"page": 4}))
    assert run(change) == chain.CONTINUE
    store.put_json("results/stale.json", {})
    assert run(deadline_after(lambda: store.delete("results/stale.json"))) == chain.CONTINUE


def test_work_saved_outside_the_store_is_progress():
    assert run(deadline_after(lambda: chain.saved_elsewhere("the Enron archive"))) == "continue"


def test_a_wait_cut_by_the_deadline_is_progress_until_its_limit():
    t = FakeTime()
    store = MemoryStore()

    def wait():
        with chain.waiting(store, "index i ACTIVE", limit_s=3600):
            t.t += 600
            raise chain.Deadline("deadline")

    assert run(wait, t=t) == chain.CONTINUE  # 10 minutes of a 60-minute wait: progress
    t.t += 3600  # the next build starts an hour after the wait began
    assert run(wait, t=t) == chain.STALLED


def test_a_finished_or_failed_wait_starts_afresh_next_time():
    t = FakeTime()
    store = MemoryStore()
    with chain.working_to(chain.Clock(T0 + 10**6, 10**6, now=t.now)):
        with chain.waiting(store, "w", limit_s=60) as since:
            assert since == T0
        t.t += 100
        with pytest.raises(RuntimeError), chain.waiting(store, "w", limit_s=60) as since:
            assert since == T0 + 100
            raise RuntimeError("the request failed")
        t.t += 100
        with chain.waiting(store, "w", limit_s=60) as since:
            assert since == T0 + 200
    assert not store.list(chain.PREFIX)
