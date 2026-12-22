"""Chained builds: the deadline, and how a build carries on. No AWS: a fake
CodeBuild client and an in-memory store."""

import datetime as dt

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


class FakeCodeBuild:
    """Builds by ID; start_build hands out new IDs in order."""

    def __init__(self, timeout=45, start=T0, fail_get=False):
        self.builds = {
            FIRST: {
                "id": FIRST,
                "timeoutInMinutes": timeout,
                "startTime": dt.datetime.fromtimestamp(start, dt.UTC),
                "buildStatus": "IN_PROGRESS",
                "currentPhase": "BUILD",
                "environment": {"environmentVariables": []},
            }
        }
        self.order = [FIRST]
        self.fail_get = fail_get
        self.started = []
        self.stopped = []

    def batch_get_builds(self, ids):
        if self.fail_get:
            raise RuntimeError("AccessDenied")
        return {"builds": [self.builds[i] for i in ids if i in self.builds]}

    def start_build(self, projectName, environmentVariablesOverride):
        new = f"{projectName}:next-{len(self.started) + 1:04d}"
        self.started.append((projectName, environmentVariablesOverride))
        self.builds[new] = {
            "id": new,
            "buildStatus": "IN_PROGRESS",
            "currentPhase": "QUEUED",
            "environment": {"environmentVariables": environmentVariablesOverride},
        }
        self.order.insert(0, new)
        return {"build": {"id": new}}

    def list_builds_for_project(self, projectName, sortOrder):
        return {"ids": list(self.order)}

    def stop_build(self, id):
        self.stopped.append(id)
        self.builds[id]["buildStatus"] = "STOPPED"


ENV = {
    "CODEBUILD_BUILD_ID": FIRST,
    "SPIKE_STEP": "stage1",
    "SPIKE_STAGE": "stage1",
    "VECTORS": "real",
    "SPIKE_LLM": "haiku-4-5",
    "SPIKE_FRESH": "1",
}


# --- the deadline ---


def test_deadline_is_the_builds_own_limit_less_the_margin():
    clock = chain.build_clock(FakeCodeBuild(timeout=45), FIRST, {})
    assert clock.deadline == T0 + (45 - 8) * 60
    assert clock.budget_s == 37 * 60


def test_the_margin_is_configurable():
    clock = chain.build_clock(FakeCodeBuild(), FIRST, {"SPIKE_DEADLINE_MARGIN_MIN": "5"})
    assert clock.deadline == T0 + 40 * 60


def test_a_longer_reported_limit_is_used_unless_capped():
    assert chain.build_clock(FakeCodeBuild(timeout=120), FIRST, {}).budget_s == 112 * 60
    capped = chain.build_clock(FakeCodeBuild(timeout=2160), FIRST, {"SPIKE_BUILD_LIMIT_MIN": "45"})
    assert capped.budget_s == 37 * 60


def test_the_limit_falls_back_to_45_minutes_from_now_if_it_cant_be_read():
    clock = chain.build_clock(FakeCodeBuild(fail_get=True), FIRST, {}, now=lambda: T0 + 100)
    assert clock.deadline == T0 + 100 + 37 * 60


def test_a_margin_that_leaves_nothing_is_an_error():
    with pytest.raises(chain.ChainError):
        chain.build_clock(FakeCodeBuild(timeout=45), FIRST, {"SPIKE_DEADLINE_MARGIN_MIN": "45"})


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


# --- carrying on ---


def runner(env=ENV, store=None, cb=None, t=None):
    store = store if store is not None else MemoryStore()
    cb = cb or FakeCodeBuild()
    t = t or FakeTime()
    clock = chain.Clock(deadline=T0 + 37 * 60, budget_s=37 * 60, now=t.now)
    return chain.Runner(store, cb, chain.Build.from_env(env), clock, echo=lambda s: None)


def progressed(r):
    """A checkpoint saved during the build, as a step saves one."""
    with chain.counting(r.work):
        r.raw.put_bytes(f"vectors/chunk-{len(r.raw.list('vectors/')):03d}.npy", b"vectors")


def test_no_chain_outside_codebuild():
    assert chain.Build.from_env({"SPIKE_STEP": "stage1"}) is None


def test_successor_gets_the_same_overrides_fresh_included_and_depth_plus_one():
    r = runner()
    assert r.begin()
    progressed(r)
    new = r.carry_on(chain.Deadline("deadline"))
    ((project, overrides),) = r.cb.started
    assert project == PROJECT
    env = {o["name"]: o["value"] for o in overrides}
    assert env == {
        "SPIKE_STEP": "stage1",
        "SPIKE_STAGE": "stage1",
        "VECTORS": "real",
        "SPIKE_LLM": "haiku-4-5",
        "SPIKE_FRESH": "1",
        "SPIKE_CHAIN_DEPTH": "1",
        "SPIKE_CHAIN_ID": FIRST,
    }
    assert {o["type"] for o in overrides} == {"PLAINTEXT"}
    # Recorded under the chain, after it started.
    assert r.raw.get_json(chain.depth_key(FIRST, 1))["build"] == new


def test_a_later_build_keeps_the_first_builds_chain_id():
    env = dict(ENV, CODEBUILD_BUILD_ID=f"{PROJECT}:third", SPIKE_CHAIN_DEPTH="2")
    env["SPIKE_CHAIN_ID"] = FIRST
    store = MemoryStore()
    store.put_json(chain.depth_key(FIRST, 2), {"build": f"{PROJECT}:third"})
    r = runner(env, store)
    assert r.begin()
    progressed(r)
    r.carry_on(chain.Deadline("deadline"))
    env2 = {o["name"]: o["value"] for o in r.cb.started[0][1]}
    assert (env2["SPIKE_CHAIN_ID"], env2["SPIKE_CHAIN_DEPTH"]) == (FIRST, "3")


def test_only_one_successor_per_depth():
    r = runner()
    r.begin()
    progressed(r)
    first = r.carry_on(chain.Deadline("deadline"))
    assert r.carry_on(chain.Deadline("deadline")) is None  # a second try starts nothing
    assert len(r.cb.started) == 1
    # A second successor for the same depth (started twice) exits at once.
    other = dict(ENV, CODEBUILD_BUILD_ID=f"{PROJECT}:dup", SPIKE_CHAIN_DEPTH="1")
    other["SPIKE_CHAIN_ID"] = FIRST
    assert not runner(other, r.raw).begin()
    mine = dict(other, CODEBUILD_BUILD_ID=first)
    assert runner(mine, r.raw).begin()


def test_an_unrecorded_successor_claims_its_depth():
    env = dict(ENV, CODEBUILD_BUILD_ID=f"{PROJECT}:orphan", SPIKE_CHAIN_DEPTH="1")
    env["SPIKE_CHAIN_ID"] = FIRST
    r = runner(env)
    assert r.begin()
    assert r.raw.get_json(chain.depth_key(FIRST, 1))["build"] == f"{PROJECT}:orphan"


def test_the_depth_cap_stops_the_chain():
    env = dict(ENV, CODEBUILD_BUILD_ID=f"{PROJECT}:last", SPIKE_CHAIN_DEPTH="40")
    env["SPIKE_CHAIN_ID"] = FIRST
    r = runner(env)
    r.begin()
    progressed(r)
    with pytest.raises(chain.ChainError, match="depth cap of 40"):
        r.carry_on(chain.Deadline("deadline"))
    assert not r.cb.started
    small = dict(ENV, SPIKE_MAX_CHAIN_DEPTH="0")
    r2 = runner(small)
    r2.begin()
    progressed(r2)
    with pytest.raises(chain.ChainError):
        r2.carry_on(chain.Deadline("deadline"))


def test_the_cap_is_passed_on():
    r = runner(dict(ENV, SPIKE_MAX_CHAIN_DEPTH="5", SPIKE_DEADLINE_MARGIN_MIN="6"))
    r.begin()
    progressed(r)
    r.carry_on(chain.Deadline("deadline"))
    env = {o["name"]: o["value"] for o in r.cb.started[0][1]}
    assert (env["SPIKE_MAX_CHAIN_DEPTH"], env["SPIKE_DEADLINE_MARGIN_MIN"]) == ("5", "6")


def test_a_build_that_made_no_progress_stops_the_chain():
    store = MemoryStore()
    Progress(store).update("embed-jmap", done=500)
    r = runner(store=store)
    r.begin()
    Progress(store).update("embed-jmap", done=500)  # touched, but nothing new
    with pytest.raises(chain.ChainError, match="no progress"):
        r.carry_on(chain.Deadline("deadline"))
    assert not r.cb.started


# --- what counts as progress ---


def deadline_after(work):
    def run():
        work()
        raise chain.Deadline("deadline")

    return run


def test_progress_is_a_changed_checkpoint_not_the_progress_report():
    store = MemoryStore()
    store.put_json("state/cursor-jmap-items.json", {"page": 3})
    r = runner(store=store)

    def report_only():
        # Counts that reset each build look the same build after build: not work.
        Progress(store).update("load-stage1", done=1000)
        store.put_json("state/cursor-jmap-items.json", {"page": 3})  # rewritten as it was
        store.put_json(chain.depth_key(FIRST, 7), {"build": "x"})  # the chain's own records

    with pytest.raises(chain.ChainError, match="no progress"):
        r.run(deadline_after(report_only))
    assert not r.cb.started


def test_two_builds_saving_the_same_amount_both_progress():
    store = MemoryStore()

    def save_two(n):
        def work():
            for i in range(n, n + 2):
                store.put_json(f"state/vectors/loaded-{i}.json", {"count": 500})
            Progress(store).update("load-stage1", done=1000)  # the same each build

        return work

    first = runner(store=store)
    new = first.run(deadline_after(save_two(0)))
    assert new is not None
    env = dict(ENV, CODEBUILD_BUILD_ID=new, SPIKE_CHAIN_DEPTH="1", SPIKE_CHAIN_ID=FIRST)
    second = runner(env, store, first.cb)
    assert second.run(deadline_after(save_two(2))) is not None
    assert len(first.cb.started) == 2


def test_a_changed_or_deleted_checkpoint_is_progress():
    store = MemoryStore()
    store.put_json("state/cursor-jmap-items.json", {"page": 3})
    r = runner(store=store)
    r.run(deadline_after(lambda: store.put_json("state/cursor-jmap-items.json", {"page": 4})))
    assert r.cb.started
    store = MemoryStore()
    store.put_json("results/stale.json", {})
    r2 = runner(store=store)
    r2.run(deadline_after(lambda: store.delete("results/stale.json")))
    assert r2.cb.started


def test_work_saved_outside_the_store_is_progress():
    r = runner()
    r.run(deadline_after(lambda: chain.saved_elsewhere("the Enron archive")))
    assert r.cb.started


def test_a_wait_cut_by_the_deadline_is_progress_until_its_limit():
    t = FakeTime()
    store = MemoryStore()
    r = runner(store=store, t=t)

    def wait():
        with chain.waiting(store, "index i ACTIVE", limit_s=3600):
            t.t += 600
            raise chain.Deadline("deadline")

    new = r.run(wait)
    assert new is not None  # 10 minutes of a 60-minute wait: progress
    t.t += 3600  # the next build starts an hour after the wait began
    env = dict(ENV, CODEBUILD_BUILD_ID=new, SPIKE_CHAIN_DEPTH="1", SPIKE_CHAIN_ID=FIRST)
    r2 = runner(env, store, r.cb, t)
    with pytest.raises(chain.ChainError, match="limit"):
        r2.run(wait)
    assert len(r.cb.started) == 1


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


def test_the_stop_marker_prevents_a_successor_and_stops_a_queued_one():
    r = runner()
    r.begin()
    progressed(r)
    r.raw.put_json(chain.STOP_KEY, {"at": 1})
    assert r.carry_on(chain.Deadline("deadline")) is None
    assert not r.cb.started
    queued = dict(ENV, CODEBUILD_BUILD_ID=f"{PROJECT}:q", SPIKE_CHAIN_DEPTH="1")
    queued["SPIKE_CHAIN_ID"] = FIRST
    assert not runner(queued, r.raw).begin()
    # A build started by hand (depth 0) is not stopped by an old marker.
    assert runner(store=r.raw).begin()


def test_stop_writes_the_marker_then_stops_running_and_queued_builds():
    cb = FakeCodeBuild()
    cb.start_build(PROJECT, [])  # queued successor
    store = MemoryStore()
    lines = []
    n = chain.stop(cb, store, PROJECT, echo=lines.append)
    assert n == 2 and set(cb.stopped) == {FIRST, f"{PROJECT}:next-0001"}
    assert store.exists(chain.STOP_KEY)
    assert "stop marker" in lines[0]
    chain.clear_stop(store)
    assert not store.exists(chain.STOP_KEY)


def test_status_shows_the_latest_build_its_depth_and_chain():
    store = MemoryStore()
    r = runner(store=store)
    r.begin()
    progressed(r)
    new = r.carry_on(chain.Deadline("deadline"))
    text = "\n".join(chain.status(r.cb, store, PROJECT))
    assert f"latest build: {new}" in text
    assert f"chain: {FIRST}, depth 1" in text
    assert "successors recorded: 1" in text
    store.put_json(chain.STOP_KEY, {})
    assert "STOPPED" in "\n".join(chain.status(r.cb, store, PROJECT))
