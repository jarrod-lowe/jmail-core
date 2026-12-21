"""FRESH=1 is safe: an invocation that would delete model work it doesn't
rebuild is refused before anything is touched, and every artifact derived from
a model's output is either discarded by FRESH or checked against the stage's
model when it is read (never consumed quietly under another model)."""

import pytest

from searchspike import cli, evaluate, lineage, paths
from searchspike.llm import Llm
from tests.test_evaluate import _ctx

H55, H45 = "haiku-5-5", "haiku-4-5"
QID = "jmap:jmap:1:keyword"


def q(name, mode="real", stage="stage1"):
    return paths.queries_key(mode, stage, name)


def r(name, mode="real", stage="stage1"):
    return paths.results_key(mode, stage, name)


def _query(model, text="old words"):
    return {
        "set": "jmap",
        "target": "jmap:1",
        "style": "keyword",
        "query": text,
        "hits": ["jmap:1"],
        "model": model,
    }


def _run(model, text="old words"):
    return {
        "style": "keyword",
        "set": "jmap",
        "hits": ["jmap:1"],
        "target": "jmap:1",
        "query": text,
        "model": model,
        "hybrid": ["jmap:9"],
        "text": ["jmap:9"],
        "vector": ["jmap:9"],
    }


def _stage1_complete(ctx, model):
    """Stage 1 run to the end, review included, by `model`."""
    ctx.store.put_json(paths.model_key("real", "stage1"), {"llm": model})
    ctx.store.put_json(q("known-item.json"), [_query(model)])
    ctx.store.put_json(q("topics.json"), [{"query": "a topic", "model": model}])
    ctx.store.put_json(q("m4-runs.json"), {QID: _run(model)})
    ctx.store.put_json(q("topup-done.json"), {"styles": [], "model": model})
    ctx.store.put_json(q("m3-cases.json"), {"exact": []})
    ctx.store.put_json(r("query-rejections-0.json"), {"keyword": 0})
    ctx.store.put_json(r("m1.json"), {"shapes": {}})
    ctx.store.put_json(r("m4.json"), {"styles": {}, "overall": 0.9, "model": model})
    ctx.store.put_json(r("m5.json"), {"pass": True, "model": model})
    ctx.store.put_bytes(r("m5-snippets.md"), b"- a snippet\n")
    ctx.store.put_json(
        r("topics.json"),
        {"model": model, "hybrid_ndcg": 0.7, "best_single_ndcg": 0.7, "missing_inputs": []},
    )
    ctx.store.put_json(r("cold.json"), {"probes": []})
    ctx.store.put_json(
        r("review.json"),
        {"model": model, "basis": evaluate.review_basis(ctx, "stage1"), "indicative_only": True},
    )
    ctx.store.put_bytes(r("report.md"), b"# old report\n")
    ctx.store.put_json(r("summary.json"), {"summary": {"llm": {"name": model}}})
    ctx.store.put_bytes(r("m4-styles.csv"), b"mode,style\n")


# --- finding 1: a single-step FRESH run that can't rebuild what it deletes ---


def test_judge_alone_with_fresh_is_refused_before_anything_is_deleted():
    ctx = _ctx(llm=H45, fresh=True)
    ctx.invocation = ("judge",)
    _stage1_complete(ctx, H55)
    before = dict(ctx.store.data)
    with pytest.raises(evaluate.FreshRejected) as exc:
        evaluate.judge(ctx, "stage1")
    assert ctx.store.data == before  # nothing deleted, archived or stamped
    msg = str(exc.value)
    assert "make spike-stage1 LLM=haiku-4-5 FRESH=1" in msg
    assert "gen-queries" in msg and "bench" in msg  # the steps judge can't redo


@pytest.mark.parametrize("step", ["gen-queries", "bench"])
def test_other_single_model_steps_with_fresh_are_refused_too(step):
    ctx = _ctx(llm=H45, fresh=True)
    ctx.invocation = (step,)
    _stage1_complete(ctx, H55)
    before = dict(ctx.store.data)
    fn = {"gen-queries": evaluate.gen_queries, "bench": evaluate.bench}[step]
    with pytest.raises(evaluate.FreshRejected):
        fn(ctx, "stage1")
    assert ctx.store.data == before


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
    ctx = _ctx(vectors, llm=H45, fresh=True)
    ctx.invocation = ("judge",)
    mode = ctx.mode(stage)
    ctx.store.put_json(paths.model_key(mode, stage), {"llm": H55})
    ctx.store.put_json(q("m4-runs.json", mode, stage), {})
    ctx.store.put_json(r("m4.json", mode, stage), {"model": H55})
    with pytest.raises(evaluate.FreshRejected) as exc:
        evaluate.claim_model(ctx, stage, "judge")
    assert command in str(exc.value)


def test_a_whole_stage_run_with_fresh_discards_and_archives_model_work():
    ctx = _ctx(llm=H45, fresh=True)
    ctx.invocation = tuple(cli.STAGES["stage1"])
    _stage1_complete(ctx, H55)
    old_review = ctx.store.get_json(r("review.json"))
    evaluate.claim_model(ctx, "stage1", "gen-queries")
    for key in (
        q("known-item.json"),
        q("topics.json"),
        q("m4-runs.json"),
        q("topup-done.json"),
        r("query-rejections-0.json"),
        r("m4.json"),
        r("m5.json"),
        r("m5-snippets.md"),
        r("topics.json"),
        r("review.json"),
        r("report.md"),
        r("summary.json"),
        r("m4-styles.csv"),
    ):
        assert not ctx.store.exists(key), key
    # Model-free measurements stay.
    for key in (r("m1.json"), r("cold.json"), q("m3-cases.json")):
        assert ctx.store.exists(key), key
    # The human review and the old report are archived, not destroyed.
    archived = ctx.store.list(r(f"archive/{H55}/"))
    assert any(k.endswith("/review.json") for k in archived)
    assert any(k.endswith("/report.md") for k in archived)
    (rk,) = [k for k in archived if k.endswith("/review.json")]
    assert ctx.store.get_json(rk) == old_review
    assert ctx.store.get_json(paths.model_key("real", "stage1"))["llm"] == H45


def test_judge_alone_with_fresh_is_accepted_when_only_its_own_output_is_stale():
    # Queries and M4 were redone by haiku-4-5; only the topic judging is haiku-5-5's.
    ctx = _ctx(llm=H45, fresh=True)
    ctx.invocation = ("judge",)
    _stage1_complete(ctx, H45)
    ctx.store.delete(r("review.json"))
    for name in ("report.md", "summary.json", "m4-styles.csv"):
        ctx.store.delete(r(name))
    ctx.store.put_json(r("topics.json"), {"model": H55, "hybrid_ndcg": 0.5})
    evaluate.claim_model(ctx, "stage1", "judge")
    assert not ctx.store.exists(r("topics.json"))
    for key in (q("known-item.json"), q("m4-runs.json"), r("m4.json")):
        assert ctx.store.exists(key), key


def test_judge_alone_with_fresh_is_refused_when_its_input_is_missing():
    ctx = _ctx(llm=H45, fresh=True)
    ctx.invocation = ("judge",)
    _stage1_complete(ctx, H45)
    ctx.store.delete(q("m4-runs.json"))
    ctx.store.put_json(r("topics.json"), {"model": H55})
    before = dict(ctx.store.data)
    with pytest.raises(evaluate.FreshRejected) as exc:
        evaluate.claim_model(ctx, "stage1", "judge")
    assert "m4-runs" in str(exc.value)
    assert ctx.store.data == before


def test_the_cli_tells_each_step_what_the_invocation_runs(monkeypatch):
    seen = []

    class FakeCtx:
        invocation = ()

    ctx = FakeCtx()
    monkeypatch.setattr(cli, "build_ctx", lambda args, stage: ctx)
    monkeypatch.setattr(cli, "run_step", lambda c, step, stage: seen.append(c.invocation))
    cli.main(["judge", "--stage", "stage1"])
    assert seen == [("judge",)]
    seen.clear()
    cli.main(["stage1"])
    assert seen and set(seen) == {tuple(cli.STAGES["stage1"])}


# --- the dependency graph ---


def test_every_model_dependent_output_is_rebuilt_by_a_stage_chain():
    for stage, chain in cli.STAGES.items():
        for a in lineage.ARTIFACTS:
            if a.model and a.on_fresh == "delete":
                assert a.step in chain, (stage, a.name)


def test_every_artifact_input_is_in_the_graph():
    names = {a.name for a in lineage.ARTIFACTS}
    for a in lineage.ARTIFACTS:
        assert set(a.inputs) <= names, a.name
        assert a.on_fresh in ("delete", "archive", "keep"), a.name
        if not a.model:
            assert a.on_fresh == "keep" and a.why, a.name


def test_staleness_flows_downstream():
    got = lineage.downstream({"known-item"})
    assert {"m4-runs", "m4", "topics", "review", "report"} <= got


# --- finding 2: a stale human review ---


def test_a_review_of_another_models_work_does_not_suppress_topic_marks(capsys):
    ctx = _ctx(llm=H45)
    _stage1_complete(ctx, H55)
    # The stage was redone by haiku-4-5 (FRESH=1 before this fix left review.json).
    ctx.store.put_json(paths.model_key("real", "stage1"), {"llm": H45})
    for key in (q("known-item.json"),):
        ctx.store.put_json(key, [_query(H45, "new words")])
    ctx.store.put_json(r("m4.json"), {"styles": {}, "overall": 0.9, "model": H45})
    ctx.store.put_json(
        r("topics.json"),
        {"model": H45, "hybrid_ndcg": 0.7, "best_single_ndcg": 0.7, "missing_inputs": []},
    )
    s = evaluate.summary(ctx, "stage1")
    assert s["m4"]["topics"]["indicative_only"] is False
    assert any("review" in w and "stale" in w for w in s["warnings"])
    assert "WARNING" in capsys.readouterr().err
    from searchspike.report import render_report, stage1_verdict

    md = render_report("stage1", s, stage1_verdict(s))
    assert "stale" in md


def test_a_review_of_the_same_model_but_another_query_set_is_stale():
    ctx = _ctx(llm=H45)
    _stage1_complete(ctx, H45)
    ctx.store.put_json(q("known-item.json"), [_query(H45, "regenerated words")])
    s = evaluate.summary(ctx, "stage1")
    assert s["m4"]["topics"]["indicative_only"] is False
    assert any("stale" in w for w in s["warnings"])


def test_a_review_that_matches_the_model_and_set_is_used():
    ctx = _ctx(llm=H45)
    _stage1_complete(ctx, H45)
    s = evaluate.summary(ctx, "stage1")
    assert s["m4"]["topics"]["indicative_only"] is True
    assert not any("review" in w for w in s["warnings"])


def test_a_review_with_no_model_stamp_is_stale():
    ctx = _ctx(llm=H45)
    _stage1_complete(ctx, H45)
    ctx.store.put_json(r("review.json"), {"indicative_only": True})
    s = evaluate.summary(ctx, "stage1")
    assert s["m4"]["topics"]["indicative_only"] is False


def test_review_records_its_model_and_the_set_it_checked(monkeypatch):
    ctx = _ctx(llm=H55)  # the report's own setting is not what's recorded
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
    assert got["model"] == H45
    assert got["basis"] == evaluate.review_basis(ctx, "stage1")


# --- the class audit: no model-dependent artifact is read under another model ---


def _claim_refuses(setup):
    """With the stage otherwise on haiku-4-5, the artifact made by haiku-5-5
    makes every model step stop (without FRESH) before anything changes."""

    def check():
        for step in ("gen-queries", "bench", "judge"):
            ctx = _ctx(llm=H45)
            _stage1_complete(ctx, H45)
            setup(ctx)
            before = dict(ctx.store.data)
            with pytest.raises(evaluate.ModelMismatch):
                evaluate.claim_model(ctx, "stage1", step)
            assert ctx.store.data == before

    return check


def _summary_ignores(name, field):
    """summary() refuses a result stamped with another model, with a warning."""

    def check():
        ctx = _ctx(llm=H45)
        _stage1_complete(ctx, H45)
        body = ctx.store.get_json(r(name))
        body["model"] = H55
        ctx.store.put_json(r(name), body)
        s = evaluate.summary(ctx, "stage1")
        assert field(s) is None
        assert any(name in w and H55 in w for w in s["warnings"])

    return check


def _review_ignored():
    ctx = _ctx(llm=H45)
    _stage1_complete(ctx, H45)
    rv = ctx.store.get_json(r("review.json"))
    ctx.store.put_json(r("review.json"), dict(rv, model=H55))
    s = evaluate.summary(ctx, "stage1")
    assert s["m4"]["topics"]["indicative_only"] is False
    assert any("stale" in w for w in s["warnings"])


def _m4_runs_entry_not_reused():
    # An M4 run recorded for another query (same id) is never scored or checked.
    ctx = _ctx(llm=H45)
    _stage1_complete(ctx, H45)
    ctx.store.put_json(q("known-item.json"), [_query(H45, "new words")])
    sent = []

    class FakeLlm:
        def complete(self, prompt, cache_key):
            sent.append(prompt)
            return '{"just_as_good": true}'

    class Idx:
        def get(self, keys, metadata=False):
            return [{"key": k, "metadata": {}} for k in keys]

    ctx.index = lambda: Idx()
    out = evaluate.ambiguity_checks(ctx, "stage1", FakeLlm())
    assert sent == [] and out["checked"] == 0
    assert evaluate.current_runs(ctx, "stage1", ctx.store.get_json(q("m4-runs.json"))) == {}


def _grades_per_model():
    ctx = _ctx(llm=H45)
    assert paths.grades_prefix("real", H45) != paths.grades_prefix("real", H55)
    assert paths.grades_key("real", H45, "t").startswith(paths.grades_prefix("real", H45))
    del ctx


def _cache_per_model():
    from searchspike.checkpoint import MemoryStore

    store = MemoryStore()
    a = Llm(None, "profile-a", store, "ledger.json", 1, 1, 10)
    b = Llm(None, "profile-b", store, "ledger.json", 1, 1, 10)
    store.put_json(a._cache_key("k"), {"text": "from a"})
    assert a.complete("p", "k") == "from a"
    assert not store.exists(b._cache_key("k"))


def _ambiguity_cache_names_the_query():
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

    ctx.index = lambda: Idx()
    evaluate.ambiguity_checks(ctx, "stage1", FakeLlm())
    ctx.store.put_json(q("known-item.json"), [_query(H45, "other words")])
    ctx.store.put_json(q("m4-runs.json"), {QID: _run(H45, "other words")})
    evaluate.ambiguity_checks(ctx, "stage1", FakeLlm())
    # Three missing modes per query: the second query's checks never reuse the
    # first one's cached replies, though the query id is the same.
    assert len(keys) == 6 and len(set(keys)) == 6


def _set(key_fn, value):
    def setup(ctx):
        ctx.store.put_json(key_fn(), value)

    return setup


def _stage_stamp_other(ctx):
    ctx.store.put_json(paths.model_key("real", "stage1"), {"llm": H55})


AUDIT = {
    "known-item": [_claim_refuses(_set(lambda: q("known-item.json"), [_query(H55)]))],
    "topic-queries": [
        _claim_refuses(_set(lambda: q("topics.json"), [{"query": "t", "model": H55}]))
    ],
    "known-item-topup": [_claim_refuses(_set(lambda: q("known-item-topup.json"), [_query(H55)]))],
    "query-rejections": [_claim_refuses(_stage_stamp_other)],
    "m4-runs": [_claim_refuses(_stage_stamp_other), _m4_runs_entry_not_reused],
    "topup-done": [
        _claim_refuses(_set(lambda: q("topup-done.json"), {"styles": [], "model": H55}))
    ],
    "m4": [
        _claim_refuses(_set(lambda: r("m4.json"), {"styles": {}, "model": H55})),
        _summary_ignores("m4.json", lambda s: s.get("m4")),
    ],
    "m5": [
        _claim_refuses(_set(lambda: r("m5.json"), {"pass": True, "model": H55})),
        _summary_ignores("m5.json", lambda s: s.get("m5")),
    ],
    "topics": [
        _claim_refuses(_set(lambda: r("topics.json"), {"model": H55})),
        _summary_ignores("topics.json", lambda s: (s.get("m4") or {}).get("topics")),
    ],
    "review": [
        _claim_refuses(
            _set(lambda: r("review.json"), {"model": H55, "basis": "x", "indicative_only": True})
        ),
        _review_ignored,
    ],
    "report": [
        _claim_refuses(_set(lambda: r("summary.json"), {"summary": {"llm": {"name": H55}}}))
    ],
    "grades": [_grades_per_model],
    "llm-cache": [_cache_per_model, _ambiguity_cache_names_the_query],
}


def test_the_audit_covers_every_model_dependent_artifact():
    assert set(AUDIT) == {a.name for a in lineage.ARTIFACTS if a.model}


@pytest.mark.parametrize("name", sorted(AUDIT))
def test_a_mismatched_model_stamp_is_never_consumed_silently(name):
    for check in AUDIT[name]:
        check()
