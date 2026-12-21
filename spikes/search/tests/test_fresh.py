"""FRESH=1 rebuilds stale work, but only the work the step makes: a step that
would read stale work it doesn't make stops before touching anything, naming
the whole-stage command. Nothing is deleted or archived: stale work is simply
never consumed, and is overwritten when rebuilt."""

import pytest

from searchspike import cli, evaluate, lineage, paths
from searchspike.llm import Llm
from tests.test_evaluate import _ctx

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
    """Stage 1 run to the end, review included, by `model`."""
    ctx.store.put_json(paths.model_key("real", "stage1"), {"llm": model})
    w = evaluate.write
    w(ctx, "stage1", "personal-queries", {"items": [_query()]}, model)
    w(ctx, "stage1", "personal-topics", {"items": [{"query": "a topic"}]}, model)
    w(ctx, "stage1", "topup-done", {"styles": []}, model)
    w(ctx, "stage1", "m4", {"styles": {}, "overall": 0.9}, model)
    w(ctx, "stage1", "m5", {"pass": True}, model)
    w(ctx, "stage1", "topics", {"hybrid_ndcg": 0.7, "best_single_ndcg": 0.7}, model)
    w(ctx, "stage1", "review", {"indicative_only": True}, model)
    ctx.store.put_json(r("m1.json"), {"shapes": {}})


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
    evaluate.write(ctx, stage, "m4", {"styles": {}}, H55)
    with pytest.raises(evaluate.Stale) as exc:
        evaluate.prepare(ctx, stage, "bench")
    assert command in str(exc.value)
    assert "LLM=haiku-5-5" in str(exc.value)  # or carry on with the stage's model


def test_judge_alone_with_fresh_rebuilds_only_its_own_stale_output():
    # Queries and M4 were redone by haiku-4-5; only the topic judging is haiku-5-5's.
    ctx = _ctx(llm=H45, fresh=True)
    _stage1_complete(ctx, H45)
    evaluate.write(ctx, "stage1", "topics", {"hybrid_ndcg": 0.5}, H55)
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
    evaluate.write(ctx, "stage1", "personal-queries", {"items": [_query("new")]}, H45)
    evaluate.write(ctx, "stage1", "personal-topics", {"items": [{"query": "t"}]}, H45)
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
    for stage, chain in cli.STAGES.items():
        for a in lineage.ARTIFACTS:
            if a.step not in ("review", "report"):
                assert a.step in chain, (stage, a.name)


def test_every_input_is_an_artifact_made_before_it_or_a_named_cache():
    seen: set[str] = set()
    extra = {"grades", "stage1-results"}
    for a in lineage.ARTIFACTS:
        assert set(a.inputs) <= seen | extra, a.name
        seen.add(a.name)
    assert "grades" in lineage.CONTENT_ADDRESSED


# --- the human review ---


def test_review_records_its_model_and_the_sets_it_checked(monkeypatch):
    ctx = _ctx(llm=H55)  # the review's own setting is not what's recorded
    _stage1_complete(ctx, H45)
    ctx.store.delete(r("review.json"))
    ctx.store.put_json(
        paths.grades_key("real", H45, "a topic"),
        {"query": "a topic", "model": H45, "grades": {"jmap:1": 2.0}},
    )

    class Idx:
        def get(self, keys, metadata=False):
            return [{"key": k, "metadata": {"subject": "s", "body_en": "b"}} for k in keys]

    monkeypatch.setattr(type(ctx), "index", lambda self: Idx())
    monkeypatch.setattr("builtins.input", lambda prompt="": "y" if "[" in prompt else "2")
    evaluate.review(ctx, "stage1")
    got = ctx.store.get_json(r("review.json"))
    assert got["lineage"] == evaluate.expected(ctx, "stage1", "review", H45)
    assert paths.grades_prefix("real", H45) in got["lineage"]["inputs"]
    assert evaluate.summary(ctx, "stage1")["m4"]["topics"]["indicative_only"] is False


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
    ctx.store.put_json(q("m4-runs.json"), {evaluate.run_id(old): {"hybrid": ["jmap:9"]}})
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
        evaluate.write(ctx, "stage1", "personal-queries", {"items": [_query(text)]}, H45)
        ctx.store.put_json(q("m4-runs.json"), {evaluate.run_id(_query(text)): run})
        evaluate.ambiguity_checks(ctx, "stage1", FakeLlm())
    # Three missing modes per query: the second query's checks never reuse the
    # first one's cached replies, though the query id is the same.
    assert len(keys) == 6 and len(set(keys)) == 6
