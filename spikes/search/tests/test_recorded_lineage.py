"""Lineage is recorded, not declared: every producer runs for real in a small
offline world (tests/world.py) whose store logs every read, and each
artifact's stamp must hold every key its producer read. A step never saves an
artifact from another step's incomplete work."""

import copy

import pytest

from searchspike import evaluate, lineage, paths
from tests import world

H55, H45 = world.H55, world.H45
# The filtered steps are stage 2's, with real vectors: tests/test_filtered.py runs them.
FILTERED = ("filtered", "filtered-rerank")
ALL_STEPS = tuple(s for s in lineage.STEPS if s not in FILTERED)


def _both_stages(monkeypatch):
    """Stage 1 (with its review) and stage 2a, start to finish, plus M9."""
    s1 = world.make(monkeypatch)
    world.run(s1, "stage1", ALL_STEPS)
    s2 = world.make(monkeypatch, vectors="synthetic", store=s1.store)
    world.run(s2, "stage2a")
    evaluate.m9(s2, "stage2a")
    return {"stage1": s1, "stage2a": s2}


def _saved(ctxs):
    """(stage, name, key) of every stamped artifact the world saved."""
    out = []
    for stage, ctx in ctxs.items():
        for a in lineage.ARTIFACTS:
            key = evaluate.artifact_key(ctx, stage, a.name)
            owned = a.stamped and key and evaluate._owner(a.name, stage) == stage
            if owned and ctx.store.exists(key):
                out.append((stage, a.name, key))
    return out


@pytest.fixture
def ran(monkeypatch):
    return _both_stages(monkeypatch)


def test_the_world_makes_every_stamped_artifact(ran):
    made = {name for _, name, _ in _saved(ran)}
    assert made == {a.name for a in lineage.ARTIFACTS if a.stamped and a.step not in FILTERED}


def test_every_artifact_records_every_key_its_producer_read(ran):
    store = ran["stage1"].store
    for stage, name, key in _saved(ran):
        inputs = store.get_json(key)[lineage.FIELD]["inputs"]
        read = {k for k, active, why in store.log if key in active and why is None and k != key}
        missing = read - set(inputs)
        assert not missing, (stage, name, sorted(missing))
        # ...and nothing it didn't read.
        assert set(inputs) <= read, (stage, name, sorted(set(inputs) - read))


def test_every_artifact_is_valid_once_its_stage_is_done(ran):
    for stage, name, _ in _saved(ran):
        ctx = ran[stage]
        assert evaluate.stale(ctx, stage, name, evaluate.stage_model(ctx, stage)) is None, name


def test_reads_left_out_of_a_stamp_name_why(ran):
    store = ran["stage1"].store
    reasons = {why for _, active, why in store.log if active and why}
    assert reasons <= set(lineage.NOT_DEPENDENCIES)
    # M1, M2 and the cold probes read stage 1's keyword queries as search load only.
    load = {active[-1] for k, active, why in store.log if why == "search-load" and active}
    for stage in ("stage1", "stage2a"):
        for name in ("m1", "m2", "cold"):
            assert evaluate.artifact_key(ran[stage], stage, name) in load, (stage, name)


def test_the_escape_hatch_needs_a_named_reason():
    with pytest.raises(ValueError), lineage.not_a_dependency("convenient"):
        pass
    with pytest.raises(ValueError):
        lineage.untracked(object(), "convenient")


def test_recording_exposes_dependencies_no_table_listed(ran):
    s1, s2 = ran["stage1"], ran["stage2a"]

    def inputs(ctx, stage, name):
        return ctx.store.get_json(evaluate.artifact_key(ctx, stage, name))[lineage.FIELD]["inputs"]

    # The finding: judged topics depend on M4's runs (the ambiguity checks).
    for ctx, stage in ((s1, "stage1"), (s2, "stage2a")):
        assert evaluate.artifact_key(ctx, stage, "m4-runs") in inputs(ctx, stage, "topics")
    # Stage 2's M8 projects from stage 1's M8.
    assert evaluate.artifact_key(s1, "stage1", "m8") in inputs(s2, "stage2a", "m8")
    # The report reads every measure and the stage's model.
    report = inputs(s2, "stage2a", "report")
    for name in ("m1", "m2", "m3", "m7", "m8", "cold"):
        assert evaluate.artifact_key(s2, "stage2a", name) in report, name
    assert paths.model_key("synthetic", "stage2a") in report


# --- the finding: judge before bench finishes ---


def _interrupt_m4(ctx, monkeypatch, after):
    """Stop the build `after` searches into M4: some of its runs are saved."""
    real = evaluate.m4_known_item

    def stopped(ctx, stage, search):
        search.calls_left = after
        try:
            return real(ctx, stage, search)
        finally:
            search.calls_left = None

    monkeypatch.setattr(evaluate, "m4_known_item", stopped)
    with pytest.raises(world.Interrupted):
        evaluate.bench(ctx, "stage1")
    monkeypatch.setattr(evaluate, "m4_known_item", real)


@pytest.mark.parametrize("fresh", [False, True])
def test_judge_before_bench_finishes_saves_nothing_then_judges_once_it_has(monkeypatch, fresh):
    ctx = world.make(monkeypatch, fresh=fresh)
    evaluate.gen_queries(ctx, "stage1")
    _interrupt_m4(ctx, monkeypatch, after=len(evaluate.MODES) + 1)
    runs = ctx.store.get_json(evaluate.artifact_key(ctx, "stage1", "m4-runs"))
    assert 0 < len(runs) < len(evaluate.known_items(ctx, "stage1", H55))  # partial

    topics = evaluate.artifact_key(ctx, "stage1", "topics")
    with pytest.raises(evaluate.Incomplete) as exc:
        evaluate.judge(ctx, "stage1")
    assert "make spike-run STEP=bench STAGE=stage1" in str(exc.value)
    assert not ctx.store.exists(topics)

    evaluate.bench(ctx, "stage1")  # bench completes
    evaluate.judge(ctx, "stage1")
    got = ctx.store.get_json(topics)
    m4_runs = evaluate.artifact_key(ctx, "stage1", "m4-runs")
    assert m4_runs in got[lineage.FIELD]["inputs"]
    assert got["ambiguity"]["checked"] == len(evaluate.ambiguity_cases(_runs(ctx)))
    assert evaluate.read(ctx, "stage1", "topics", H55) is not None


def _runs(ctx):
    return evaluate.m4_runs(ctx, "stage1", evaluate.known_items(ctx, "stage1", H55))


def test_topics_judged_on_runs_that_change_are_never_consumed(monkeypatch):
    ctx = world.make(monkeypatch)
    world.run(ctx, "stage1", ("gen-queries", "bench", "judge"))
    key = evaluate.artifact_key(ctx, "stage1", "m4-runs")
    runs = ctx.store.get_json(key)
    runs["another"] = next(iter(runs.values()))  # bench ran again and added a run
    ctx.store.put_json(key, runs)
    assert key in evaluate.stale(ctx, "stage1", "topics", H55)
    assert evaluate.summary(ctx, "stage1").get("m4") is None  # M4 itself no longer matches
    with pytest.raises(evaluate.Stale):
        evaluate.judge(ctx, "stage1")
    fresh = world.make(monkeypatch, fresh=True, store=ctx.store)
    with pytest.raises(evaluate.Stale):
        evaluate.judge(fresh, "stage1")  # M4 is bench's to rebuild, not judge's
    evaluate.bench(fresh, "stage1")
    evaluate.judge(fresh, "stage1")
    assert evaluate.read(ctx, "stage1", "topics", H55) is not None


def test_ambiguity_refuses_a_query_without_its_run(monkeypatch):
    ctx = world.make(monkeypatch)
    world.run(ctx, "stage1", ("gen-queries", "bench"))
    key = evaluate.artifact_key(ctx, "stage1", "m4-runs")
    runs = ctx.store.get_json(key)
    runs.pop(next(iter(runs)))
    ctx.store.put_json(key, runs)
    with pytest.raises(evaluate.Incomplete):
        evaluate.ambiguity_checks(ctx, "stage1", None)


# --- incomplete prerequisites never produce a cached artifact ---


def _readers_of_incomplete_inputs(ctxs):
    """(stage, name, input key, marker stage, marker name) for every saved
    artifact that read an input another step completes."""
    out = []
    named = evaluate._named(ctxs["stage2a"]) | evaluate._named(ctxs["stage1"])
    store = ctxs["stage1"].store
    for stage, name, key in _saved(ctxs):
        a = lineage.BY_NAME[name]
        if a.step == "report":
            continue  # rewritten every run; it reports incomplete work, it never caches it
        for k in store.get_json(key)[lineage.FIELD]["inputs"]:
            if k not in named:
                continue
            iname, owner = named[k]
            marker = lineage.BY_NAME[iname].completed_by
            if marker and (owner, lineage.BY_NAME[marker].step) != (stage, a.step):
                out.append((stage, name, k, owner, marker))
    return out


def _unmake(ctxs, stage, name):
    """The store as if `name` had never been made: it, and everything made from
    it or from the inputs it completes."""
    store = ctxs["stage1"].store
    named = evaluate._named(ctxs["stage2a"]) | evaluate._named(ctxs["stage1"])
    gone = {evaluate.artifact_key(ctxs[stage], stage, name)}
    changed = True
    while changed:
        changed = False
        covered = {
            k
            for k, (n, owner) in named.items()
            if owner in ctxs
            and (m := lineage.BY_NAME[n].completed_by)
            and evaluate.artifact_key(ctxs[owner], owner, m) in gone
        }
        for _, _, key in _saved(ctxs):
            inputs = set(store.get_json(key)[lineage.FIELD]["inputs"])
            if key not in gone and inputs & (gone | covered):
                gone.add(key)
                changed = True
    for key in gone:
        store.delete(key)


def test_incomplete_prerequisites_never_produce_a_cached_artifact(monkeypatch):
    cases = _readers_of_incomplete_inputs(_both_stages(monkeypatch))
    # At least: judging and reviewing need stage 1's top-ups and M4's runs;
    # stage 2 needs stage 1's top-ups.
    assert {(s, n, m) for s, n, _, _, m in cases} >= {
        ("stage1", "topics", "topup-done"),
        ("stage1", "topics", "m4"),
        ("stage1", "review", "topup-done"),
        ("stage2a", "m4", "topup-done"),
        ("stage2a", "topics", "m4"),
    }
    for stage, name, incomplete, owner, marker in cases:
        ctxs = _both_stages(monkeypatch)
        _unmake(ctxs, owner, marker)
        before = copy.deepcopy(ctxs[stage].store.data)
        key = evaluate.artifact_key(ctxs[stage], stage, name)
        if (name, marker) == ("grade-top", "deep"):
            # With no deep step there is no rerank result, and grade-top runs without
            # one: it must leave the reranked lists, and the unfinished work, unread.
            world.STEPS[name](ctxs[stage], stage)
            made = ctxs[stage].store.get_json(key)
            assert not made["reranked"] and incomplete not in made[lineage.FIELD]["inputs"]
            continue
        with pytest.raises(evaluate.Stale) as exc:  # Incomplete, or stale for the same reason
            world.STEPS[lineage.BY_NAME[name].step](ctxs[stage], stage)
        assert not ctxs[stage].store.exists(key), (stage, name, marker)
        made = {k for k in ctxs[stage].store.data if k not in before}
        assert not any(k.startswith(("results/", "queries/")) for k in made), made
        assert "make spike-" in str(exc.value)
