"""Every model-made output records its model, and runs never mix models
quietly: a step resuming from another model's checkpoints fails unless the
operator asks for a fresh run (FRESH=1), and grades carry over only from the
same model."""

import pytest

from searchspike import cli, evaluate, paths
from tests.test_evaluate import _ctx

H55, H45 = "haiku-5-5", "haiku-4-5"


def q(name, mode="real", stage="stage1"):
    return paths.queries_key(mode, stage, name)


def r(name, mode="real", stage="stage1"):
    return paths.results_key(mode, stage, name)


# --- recording ---


def test_generated_known_item_queries_record_their_model(monkeypatch):
    ctx = _ctx(llm=H45)
    recs = [{"key": f"jmap:{i}", "set": "jmap", "subject": "s", "body": "b"} for i in range(3)]
    monkeypatch.setattr(
        evaluate, "iter_records", lambda store, s: iter(recs if s == "jmap" else [])
    )
    monkeypatch.setattr(evaluate, "_set_vectors", lambda ctx, s, n: __import__("numpy").eye(n))
    monkeypatch.setattr(evaluate, "llm_for", lambda ctx, stage: None)
    monkeypatch.setattr(evaluate, "stratified_sample", lambda recs, n, seed, exclude: recs[:1])
    monkeypatch.setattr(
        evaluate,
        "generate_known_item",
        lambda llm, t, style, nb, rare, v: {
            "target": t["key"],
            "query": "q",
            "style": style,
            "rejections": 0,
        },
    )
    evaluate._generate(ctx, "stage1", "jmap", q("known-item.json"), ["keyword"], 1)
    (got,) = ctx.store.get_json(q("known-item.json"))
    assert got["model"] == H45


def test_generated_topics_record_their_model(monkeypatch):
    import numpy as np

    ctx = _ctx(llm=H45)
    recs = [{"key": f"jmap:{i}", "subject": f"s{i}"} for i in range(400)]
    monkeypatch.setattr(evaluate, "iter_records", lambda store, s: iter(recs))
    vecs = np.random.default_rng(0).normal(size=(400, 8)).astype(np.float32)
    vecs /= np.linalg.norm(vecs, axis=1, keepdims=True)
    monkeypatch.setattr(evaluate, "_set_vectors", lambda ctx, s, n: vecs)

    class FakeLlm:
        def complete(self, prompt, cache_key):
            return '{"query": "a topic"}'

    monkeypatch.setattr(evaluate, "llm_for", lambda ctx, stage: FakeLlm())
    evaluate.gen_topics(ctx, "stage1")
    got = ctx.store.get_json(q("topics.json"))
    assert got and {t["model"] for t in got} == {H45}


# --- resuming from another model's work ---


def _stage1_done_by(ctx, model):
    ctx.store.put_json(paths.model_key("real", "stage1"), {"llm": model})
    ctx.store.put_json(q("known-item.json"), [{"target": "jmap:1", "model": model}])
    ctx.store.put_json(q("topics.json"), [{"query": "t", "model": model}])
    ctx.store.put_json(q("m4-runs.json"), {"x": {}})
    ctx.store.put_json(q("topup-done.json"), {"styles": []})
    ctx.store.put_json(r("m4.json"), {"styles": {}})
    ctx.store.put_json(r("m1.json"), {"shapes": {}})
    ctx.store.put_json(r("topics.json"), {"model": model})


@pytest.mark.parametrize("step", ["gen_queries", "bench", "judge"])
def test_resuming_another_models_stage_fails_loudly(step):
    ctx = _ctx(llm=H45)
    _stage1_done_by(ctx, H55)
    with pytest.raises(evaluate.ModelMismatch) as exc:
        getattr(evaluate, step)(ctx, "stage1")
    msg = str(exc.value)
    assert "haiku-5-5" in msg and "haiku-4-5" in msg
    assert "LLM=haiku-5-5" in msg and "FRESH=1" in msg
    # Nothing was touched.
    assert ctx.store.get_json(q("known-item.json")) == [{"target": "jmap:1", "model": H55}]


def test_a_query_set_made_by_another_model_fails_even_without_a_stamp():
    ctx = _ctx(llm=H45)
    ctx.store.put_json(q("known-item.json"), [{"target": "jmap:1", "model": H55}])
    with pytest.raises(evaluate.ModelMismatch):
        evaluate.claim_model(ctx, "stage1", "gen-queries")


def test_a_judged_result_from_another_model_fails_even_without_a_stamp():
    ctx = _ctx(llm=H45)
    ctx.store.put_json(r("topics.json"), {"model": H55})
    with pytest.raises(evaluate.ModelMismatch):
        evaluate.claim_model(ctx, "stage1", "gen-queries")


def test_fresh_discards_the_stages_model_work_and_claims_it():
    ctx = _ctx(llm=H45, fresh=True)
    ctx.invocation = tuple(cli.STAGES["stage1"])
    _stage1_done_by(ctx, H55)
    step_a = q("known-item.json", stage="stage2a")
    ctx.store.put_json(step_a, [{"target": "enron:1", "model": H55}])
    evaluate.claim_model(ctx, "stage1", "gen-queries")
    for key in (
        q("known-item.json"),
        q("topics.json"),
        q("m4-runs.json"),
        q("topup-done.json"),
        r("m4.json"),
        r("topics.json"),
    ):
        assert not ctx.store.exists(key), key
    assert ctx.store.exists(r("m1.json"))  # model-free measurements stay
    assert ctx.store.exists(step_a)  # another stage's work stays
    assert ctx.store.get_json(paths.model_key("real", "stage1"))["llm"] == H45


def test_fresh_on_a_later_step_keeps_step_a_queries_it_reuses():
    ctx = _ctx("real", "spike-confirm-b", llm=H45, fresh=True)
    ctx.invocation = tuple(cli.STAGES["confirm-b"])
    ctx.store.put_json(paths.model_key("real", "confirm-b"), {"llm": H55})
    step_a = q("known-item.json", stage="stage2a")
    ctx.store.put_json(step_a, [{"target": "enron:1", "model": H55}])
    ctx.store.put_json(q("known-item-topup.json", stage="confirm-b"), [{"model": H55}])
    evaluate.claim_model(ctx, "confirm-b", "gen-queries")
    assert ctx.store.exists(step_a)
    assert not ctx.store.exists(q("known-item-topup.json", stage="confirm-b"))


def test_fresh_is_a_no_op_when_the_model_is_the_same():
    ctx = _ctx(llm=H55, fresh=True)
    _stage1_done_by(ctx, H55)
    evaluate.claim_model(ctx, "stage1", "gen-queries")
    assert ctx.store.exists(q("known-item.json")) and ctx.store.exists(r("topics.json"))


def test_fresh_regenerates_the_query_sets_with_the_new_model(monkeypatch):
    ctx = _ctx(llm=H45, fresh=True)
    ctx.invocation = tuple(cli.STAGES["stage1"])
    _stage1_done_by(ctx, H55)
    made = []

    def fake_generate(ctx, stage, source, key, styles, per_style):
        made.append(key)
        ctx.store.put_json(key, [{"target": "jmap:2", "model": ctx.cfg.llm}])

    monkeypatch.setattr(evaluate, "_generate", fake_generate)
    monkeypatch.setattr(evaluate, "gen_topics", lambda ctx, stage: None)
    evaluate.gen_queries(ctx, "stage1")
    assert made == [q("known-item.json")]


def test_a_later_stage_reuses_stage_1_queries_made_by_another_model(monkeypatch):
    # Reuse across stages is allowed (and reported); only resuming is refused.
    ctx = _ctx("synthetic", llm=H45)
    _stage1_done_by(ctx, H55)
    monkeypatch.setattr(evaluate, "_generate", lambda *a: None)
    monkeypatch.setattr(evaluate, "gen_topics", lambda ctx, stage: None)
    evaluate.gen_queries(ctx, "stage2a")
    assert ctx.store.get_json(paths.model_key("synthetic", "stage2a"))["llm"] == H45


def test_the_first_model_step_stamps_the_stage():
    ctx = _ctx(llm=H45)
    evaluate.claim_model(ctx, "stage1", "gen-queries")
    assert ctx.store.get_json(paths.model_key("real", "stage1")) == {
        "llm": H45,
        "profile": "au.anthropic.claude-haiku-4-5-20251001-v1:0",
    }


# --- grades carry over by message only from the same model ---


class _FakeSearch:
    def __init__(self, ctx):
        pass

    def run(self, mode, text, **kw):
        res = [{"key": k, "metadata": {"subject": k, "body_en": k}} for k in ("a", "b")]
        return {"keys": ["a", "b"], "results": res}


def _judge_stage2a(monkeypatch, model):
    ctx = _ctx("synthetic", llm=model)
    query = "invoices from the plumber"
    ctx.store.put_json(q("topics.json"), [{"query": query, "model": H55}])
    ctx.store.put_json(
        paths.grades_key("synthetic", H55, query),
        {"query": query, "model": H55, "grades": {"a": 2.0, "b": 1.0}},
    )
    seen = {}

    def fake_grade(llm, query, pool, docs, seed, known=None):
        seen["known"] = dict(known or {})
        out = dict(known or {})
        out.update({k: 0.0 for k in pool if k not in out})
        return out, 0.0

    monkeypatch.setattr(evaluate, "Searcher", _FakeSearch)
    monkeypatch.setattr(evaluate, "grade_pool", fake_grade)
    monkeypatch.setattr(evaluate, "llm_for", lambda ctx, stage: None)
    monkeypatch.setattr(evaluate, "ambiguity_checks", lambda ctx, stage, llm: {"checked": 0})
    evaluate.judge(ctx, "stage2a")
    return ctx, query, seen["known"]


def test_stage_2_carries_grades_over_from_the_same_model(monkeypatch):
    ctx, _, known = _judge_stage2a(monkeypatch, H55)
    assert known == {"a": 2.0, "b": 1.0}
    assert ctx.store.get_json(r("topics.json", "synthetic", "stage2a"))["model"] == H55


def test_stage_2_regrades_every_pooled_result_when_the_model_differs(monkeypatch):
    ctx, query, known = _judge_stage2a(monkeypatch, H45)
    assert known == {}
    new = ctx.store.get_json(paths.grades_key("synthetic", H45, query))
    assert new["model"] == H45 and set(new["grades"]) == {"a", "b"}
    # Stage 1's grades are kept, under their own model.
    old = ctx.store.get_json(paths.grades_key("synthetic", H55, query))
    assert old["grades"] == {"a": 2.0, "b": 1.0}
    assert ctx.store.get_json(r("topics.json", "synthetic", "stage2a"))["model"] == H45


# --- the report ---


def test_report_states_the_model():
    ctx = _ctx(llm=H45)
    evaluate.claim_model(ctx, "stage1", "gen-queries")
    evaluate.report(ctx, "stage1")
    md = ctx.store.get_bytes(r("report.md")).decode()
    assert "Model: haiku-4-5 (au.anthropic.claude-haiku-4-5-20251001-v1:0)" in md
    assert "different models" not in md


def test_report_states_the_stage_model_not_the_reports_own_setting():
    ctx = _ctx(llm=H45)
    evaluate.claim_model(ctx, "stage1", "gen-queries")
    other = _ctx(llm=H55)
    other.store = ctx.store
    evaluate.report(other, "stage1")
    assert "Model: haiku-4-5" in ctx.store.get_bytes(r("report.md")).decode()


def test_verdict_notes_when_stages_used_different_models():
    ctx = _ctx("synthetic", llm=H45)
    ctx.store.put_json(paths.model_key("real", "stage1"), {"llm": H55})
    ctx.store.put_json(q("known-item.json"), [{"target": "jmap:1", "model": H55}])
    evaluate.claim_model(ctx, "stage2a", "gen-queries")
    evaluate.report(ctx, "stage2a")
    md = ctx.store.get_bytes(r("report.md", "synthetic", "stage2a")).decode()
    head = md.split("| Measure")[0]
    assert "Model: haiku-4-5" in head
    assert "Stages used different models: stage1 haiku-5-5, stage2a haiku-4-5" in head
    s = ctx.store.get_json(r("summary.json", "synthetic", "stage2a"))["summary"]
    assert s["models"]["personal queries (stage1)"] == [H55]
