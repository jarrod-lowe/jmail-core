"""FRESH=1 rebuilds stale work, but only the work the step makes: a step that
would read stale work it doesn't make stops before touching anything, naming
the whole-stage command. Nothing is deleted or archived: stale work is simply
never consumed, and is overwritten when rebuilt."""

import pytest

from searchspike import chain, cli, evaluate, lineage, paths
from searchspike.llm import Llm
from tests import world
from tests.test_evaluate import _ctx, save

H55, H45 = "haiku-5-5", "haiku-4-5"


def q(name, mode="real", stage="stage1"):
    return paths.queries_key(mode, stage, name)


def r(name, mode="real", stage="stage1"):
    return paths.results_key(mode, stage, name)


def _query(text="old words"):
    return {
        "set": "jmap",
        "target": "jmap:1",
        "style": "keyword",
        "query": text,
        "hits": ["jmap:1"],
    }


def _stage1_complete(ctx, model):
    """Stage 1 run to the end, review included, by `model` (tests/world.py)."""
    ctx.store.data = world.done(model, stages=("stage1",))


# --- a single step with FRESH=1 ---


@pytest.mark.parametrize("step", ["judge", "bench"])
def test_a_step_that_reads_another_models_work_is_refused_even_with_fresh(step):
    ctx = _ctx(llm=H45, fresh=True)
    _stage1_complete(ctx, H55)
    before = dict(ctx.store.data)
    with pytest.raises(evaluate.Stale) as exc:
        evaluate.prepare(ctx, "stage1", step)
    assert ctx.store.data == before  # nothing rebuilt, deleted or stamped
    msg = str(exc.value)
    assert "make spike-stage1 LLM=haiku-4-5 FRESH=1" in msg
    assert q("known-item.json") in msg and H55 in msg


@pytest.mark.parametrize(
    ("stage", "vectors", "command"),
    [
        ("stage1", "real", "make spike-stage1 LLM=haiku-4-5 FRESH=1"),
        ("stage2a", "synthetic", "make spike-stage2a LLM=haiku-4-5 FRESH=1 VECTORS=synthetic"),
        ("stage2b", "real", "make spike-stage2b LLM=haiku-4-5 FRESH=1 VECTORS=real"),
        ("confirm-b", "real", "make spike-confirm STEP=b LLM=haiku-4-5 FRESH=1"),
    ],
)
def test_the_refusal_names_the_whole_stage_command(stage, vectors, command):
    ctx = _ctx(vectors, llm=H45)
    mode = ctx.mode(stage)
    ctx.store.put_json(paths.model_key(mode, stage), {"llm": H55})
    save(ctx, stage, "m4", {"styles": {}}, H55)
    with pytest.raises(evaluate.Stale) as exc:
        evaluate.prepare(ctx, stage, "bench")
    assert command in str(exc.value)
    assert "LLM=haiku-5-5" in str(exc.value)  # or carry on with the stage's model


def test_judge_alone_with_fresh_rebuilds_only_its_own_stale_output():
    # Queries and M4 were redone by haiku-4-5; only the topic judging is haiku-5-5's.
    ctx = _ctx(llm=H45, fresh=True)
    _stage1_complete(ctx, H45)
    save(ctx, "stage1", "topics", {"hybrid_ndcg": 0.5}, H55)
    evaluate.prepare(ctx, "stage1", "judge")
    assert evaluate.read(ctx, "stage1", "topics", H45) is None  # to be rebuilt
    assert evaluate.read(ctx, "stage1", "personal-queries", H45) is not None


def test_a_whole_stage_run_with_fresh_goes_step_by_step():
    # gen-queries may rebuild its own sets; bench then rebuilds what the new
    # sets made stale; nothing is deleted on the way.
    ctx = _ctx(llm=H45, fresh=True)
    _stage1_complete(ctx, H55)
    before = set(ctx.store.data)
    evaluate.prepare(ctx, "stage1", "gen-queries")
    save(ctx, "stage1", "personal-queries", {"items": [_query("new")]}, H45)
    save(ctx, "stage1", "personal-topics", {"items": [{"query": "t"}]}, H45)
    evaluate.prepare(ctx, "stage1", "bench")
    assert before <= set(ctx.store.data)
    for name in ("m4", "m5", "topup-done", "topics", "review"):
        assert evaluate.read(ctx, "stage1", name, H45) is None, name


def test_fresh_is_a_no_op_when_nothing_is_stale():
    ctx = _ctx(llm=H55, fresh=True)
    _stage1_complete(ctx, H55)
    before = dict(ctx.store.data)
    for step in ("gen-queries", "bench", "judge"):
        evaluate.prepare(ctx, "stage1", step)
    assert ctx.store.data == before


def test_the_cli_reports_stale_work_with_its_own_exit_code(monkeypatch, capsys):
    def boom(args, stage):
        raise evaluate.Stale("stage1 judge: nothing was changed.")

    monkeypatch.setattr(cli, "build_ctx", boom)
    with pytest.raises(SystemExit) as exc:
        cli.main(["judge", "--stage", "stage1"])
    assert exc.value.code == 3
    assert "stale work" in capsys.readouterr().err


# --- the table ---


def test_every_model_step_artifact_is_made_by_every_stage_chain():
    for stage, steps in cli.STAGES.items():
        for a in lineage.ARTIFACTS:
            if a.step not in ("review", "merge", "deep", "report"):  # all but report: optional
                assert a.step in steps, (stage, a.name)


def test_the_step_order_is_every_stage_chains_order():
    # check_before() relies on it: a step may rely on the steps before it.
    for stage, steps in cli.STAGES.items():
        ran = [step for step in steps if step in lineage.STEPS]
        assert ran == sorted(ran, key=lineage.STEPS.index), stage


def test_every_completion_marker_is_made_by_a_step():
    for a in lineage.ARTIFACTS:
        if a.completed_by:
            marker = lineage.BY_NAME[a.completed_by]
            assert marker.stamped and marker.step in lineage.STEPS, a.name


# --- the human review ---


def test_review_records_its_model_and_the_sets_it_checked(monkeypatch):
    ctx = world.make(monkeypatch, llm=H55)  # the review's own setting is not what's recorded
    _stage1_complete(ctx, H45)
    ctx.store.delete(r("review.json"))
    evaluate.review(ctx, "stage1")
    got = ctx.store.get_json(r("review.json"))
    assert got["lineage"]["model"] == H45
    inputs = got["lineage"]["inputs"]
    assert q("known-item.json") in inputs and q("topics.json") in inputs
    grades = [k for k in inputs if k.startswith(paths.grades_prefix("real", H45))]
    assert grades and all(inputs[k] == lineage.ADDRESSED_ID for k in grades)
    indicative = evaluate.summary(ctx, "stage1")["m4"]["topics"]["indicative_only"]
    assert indicative is got["indicative_only"]


def test_review_refuses_stale_work(monkeypatch):
    ctx = _ctx(llm=H45)
    _stage1_complete(ctx, H45)
    ctx.store.put_json(q("known-item.json"), [_query()])  # unstamped
    with pytest.raises(evaluate.Stale):
        evaluate.review(ctx, "stage1")


# --- content-addressed caches need no stamp ---


def test_m4_runs_are_addressed_by_their_query():
    ctx = _ctx(llm=H45)
    old, new = _query("old words"), _query("new words")  # the same query id
    ctx.store.put_json(
        paths.bench_key("real", "stage1", "m4-runs.json"),
        {evaluate.run_id(old): {"hybrid": ["jmap:9"]}},
    )
    assert evaluate.m4_runs(ctx, "stage1", [old]) == {"jmap:jmap:1:keyword": {"hybrid": ["jmap:9"]}}
    assert evaluate.m4_runs(ctx, "stage1", [new]) == {}


def test_grades_are_kept_per_model():
    assert paths.grades_prefix("real", H45) != paths.grades_prefix("real", H55)
    assert paths.grades_key("real", H45, "t").startswith(paths.grades_prefix("real", H45))


def test_the_reply_cache_is_kept_per_model():
    from searchspike.checkpoint import MemoryStore

    store = MemoryStore()
    a = Llm(None, "profile-a", store, "ledger.json", 1, 1, 10)
    b = Llm(None, "profile-b", store, "ledger.json", 1, 1, 10)
    store.put_json(a._cache_key("k"), {"text": "from a"})
    assert a.complete("p", "k") == "from a"
    assert not store.exists(b._cache_key("k"))


def test_ambiguity_replies_are_cached_under_the_query_and_results():
    ctx = _ctx(llm=H45)
    _stage1_complete(ctx, H45)
    keys = []

    class FakeLlm:
        def complete(self, prompt, cache_key):
            keys.append(cache_key)
            return "{}"

    class Idx:
        def get(self, keys, metadata=False):
            return [{"key": k, "metadata": {}} for k in keys]

    run = {"style": "keyword", "set": "jmap", "hits": ["jmap:1"], "target": "jmap:1"}
    run.update({m: ["jmap:9"] for m in evaluate.MODES})
    ctx.index = lambda: Idx()
    for text in ("old words", "other words"):
        save(ctx, "stage1", "personal-queries", {"items": [_query(text)]}, H45)
        ctx.store.put_json(
            paths.bench_key("real", "stage1", "m4-runs.json"), {evaluate.run_id(_query(text)): run}
        )
        evaluate.ambiguity_checks(ctx, "stage1", FakeLlm())
    # Three missing modes per query: the second query's checks never reuse the
    # first one's cached replies, though the query id is the same.
    assert len(keys) == 6 and len(set(keys)) == 6


# --- FRESH=1 across the builds of a run ---


class _CountingStore(world.LoggingStore):
    def __init__(self, data):
        super().__init__()
        self.data = data
        self.puts = []

    def _put_bytes(self, key, data):
        self.puts.append(key)
        super()._put_bytes(key, data)


class _CutAfter(chain.Clock):
    """A deadline that passes after `n` checks, or once `when()` holds."""

    def __init__(self, n=None, when=None):
        super().__init__(deadline=float("inf"), budget_s=37 * 60)
        self.left = n
        self.when = when

    def passed(self):
        if self.when is not None:
            return self.when()
        self.left -= 1
        return self.left < 0


def _next_build_fresh(fresh):
    """Whether the state machine's next build of a run gets FRESH=1."""
    from tests.test_orchestrator_asl import execute, overrides

    ex, _ = execute("continue", "continue", "done", run=dict(fresh=fresh))
    values = {overrides(p)["SPIKE_FRESH"] for p in ex.tasks}
    assert len(values) == 1, values  # every build of the run alike
    return values == {"1"}


def test_every_build_of_a_run_keeps_the_rebuild_authorisation():
    assert _next_build_fresh("1") is True
    assert _next_build_fresh("0") is False


def _stage1_artifacts(ctx):
    names = [
        a.name for a in lineage.ARTIFACTS if a.stamped and a.step not in ("review", "merge", "deep")
    ]
    return {k for n in names if (k := evaluate.artifact_key(ctx, "stage1", n))}


def _cut_build(monkeypatch, store, fresh, clock=None):
    """One build of a FRESH=1 stage 1 chain switching haiku-5-5's work to haiku-4-5."""
    ctx = world.make(monkeypatch, llm=H45, fresh=fresh, store=store)
    steps = ("gen-queries", "bench", "judge", "cold", "report")
    with chain.working_to(clock):
        try:
            world.run(ctx, "stage1", steps)
        except chain.Deadline:
            return ctx, False
    return ctx, True


def test_a_fresh_run_cut_mid_rebuild_resumes_without_redoing_rebuilt_work(monkeypatch):
    store = _CountingStore(world.done(H55, stages=("stage1",)))
    ctx = world.make(monkeypatch, llm=H45, fresh=True, store=store)
    artifacts = _stage1_artifacts(ctx)

    # Build 0: cut while generating the known-item set, the old set still in place.
    ctx, finished = _cut_build(monkeypatch, store, True, _CutAfter(3))
    assert not finished
    assert evaluate.stale(ctx, "stage1", "personal-queries", H45)

    # Without the authorisation, the next build refuses the stale set it was rebuilding.
    with pytest.raises(evaluate.Stale):
        _cut_build(monkeypatch, store, False)

    # Build 1, FRESH=1 as passed on: finishes generation and is cut part way through the bench.
    fresh = _next_build_fresh("1")
    m4 = evaluate.artifact_key(ctx, "stage1", "m4")
    ctx, finished = _cut_build(monkeypatch, store, fresh, _CutAfter(when=lambda: m4 in store.puts))
    assert not finished
    assert evaluate.read(ctx, "stage1", "personal-queries", H45) is not None
    assert evaluate.read(ctx, "stage1", "m4", H45) is not None
    assert evaluate.stale(ctx, "stage1", "m5", H45)  # not yet rebuilt
    assert evaluate.stale(ctx, "stage1", "topics", H45)
    with pytest.raises(evaluate.Stale):
        _cut_build(monkeypatch, store, False)

    # Build 2 finishes the stage. Nothing rebuilt in builds 0 and 1 is made
    # again: each artifact is saved as often as in the same run left uncut.
    ctx, finished = _cut_build(monkeypatch, store, fresh)
    assert finished
    uncut = _CountingStore(world.done(H55, stages=("stage1",)))
    assert _cut_build(monkeypatch, uncut, True)[1]
    rebuilt = [k for k in artifacts if k in uncut.puts]
    assert len(rebuilt) > 5
    for key in rebuilt:
        name = evaluate._named(ctx)[key][0]
        assert evaluate.read(ctx, "stage1", name, H45) is not None, key
        assert store.puts.count(key) == uncut.puts.count(key), key
