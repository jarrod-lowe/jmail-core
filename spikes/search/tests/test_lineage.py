"""Content-addressed lineage: every model-dependent or derived artifact records
the model that made it and a hash of each input it consumed. An artifact is
used only if its stamp exists, its model is the one expected and every input
hash matches the input as it is now; otherwise it is stale and never consumed."""

import pytest

from searchspike import evaluate, lineage, paths
from tests.test_evaluate import _ctx

H55, H45 = "haiku-5-5", "haiku-4-5"
MODEL_STEPS = ("gen-queries", "bench", "judge")


def q(name, mode="real", stage="stage1"):
    return paths.queries_key(mode, stage, name)


def r(name, mode="real", stage="stage1"):
    return paths.results_key(mode, stage, name)


def _query(text="old words", target="jmap:1", qset="jmap"):
    return {
        "set": qset,
        "target": target,
        "style": "keyword",
        "query": text,
        "hits": [target],
    }


def _value(name):
    """A plausible value for each artifact, enough for summary() to read."""
    if name.endswith("-queries"):
        qset = "jmap" if name != "enron-queries" else "enron-a"
        return {"items": [_query(f"{name} words", f"{qset}:1", qset)]}
    if name.endswith("-topics"):
        return {"items": [{"query": f"{name} topic", "cluster": 1, "size": 9}]}
    if name == "m4":
        return {"styles": {"keyword": 0.9}, "overall": 0.9, "modes": {}, "enron_overall": 0.9}
    if name == "m5":
        return {"pass": True, "coverage": 1.0, "ms_p95": 1.0, "bm25_hits": 10}
    if name == "topics":
        return {
            "hybrid_ndcg": 0.7,
            "best_single_ndcg": 0.6,
            "missing_inputs": [],
            "n_by_set": {"personal": 1},
        }
    if name == "review":
        return {"indicative_only": True}
    return {"styles": []}


def _owner(name, stage):
    if name.startswith("personal-"):
        return "stage1"
    if name.startswith("enron-"):
        return "stage2a"
    return stage


def _build(ctx, model, stages=("stage1", "stage2a")):
    """Every artifact of the stages, made in table order (inputs first) by `model`."""
    for stage in stages:
        ctx.store.put_json(paths.model_key(ctx.mode(stage), stage), {"llm": model})
        for a in lineage.ARTIFACTS:
            if _owner(a.name, stage) == stage and evaluate.artifact_key(ctx, stage, a.name):
                evaluate.write(ctx, stage, a.name, _value(a.name), model)


def _cases():
    """(artifact, stage) for every artifact in the lineage table, in each stage it belongs to."""
    out = []
    for a in lineage.ARTIFACTS:
        for stage in ("stage1", "stage2a"):
            ctx = _ctx("synthetic")
            if _owner(a.name, stage) == stage and evaluate.artifact_key(ctx, stage, a.name):
                out.append((a.name, stage))
    return out


CASES = _cases()


def _inputs(ctx, stage, name):
    """The stored inputs of an artifact (content-addressed ones change only with the model)."""
    want = evaluate.expected(ctx, stage, name, H55)["inputs"]
    return [k for k in want if not k.endswith("/")]


def test_the_table_covers_every_stage_artifact():
    assert {n for n, _ in CASES} == {a.name for a in lineage.ARTIFACTS}
    # Each case has an input, except the generated query and topic sets.
    for name, stage in CASES:
        ctx = _ctx("synthetic")
        _build(ctx, H55)
        if not name.startswith(("personal-", "enron-")):
            assert _inputs(ctx, stage, name), name


@pytest.mark.parametrize(("name", "stage"), CASES)
def test_a_valid_artifact_is_read(name, stage):
    ctx = _ctx("synthetic", llm=H55)
    _build(ctx, H55)
    assert evaluate.read(ctx, stage, name, H55) is not None
    assert evaluate.stale(ctx, stage, name, H55) is None


@pytest.mark.parametrize(("name", "stage"), CASES)
def test_changing_any_input_makes_an_artifact_stale_and_it_is_never_consumed(name, stage):
    for key in [None, *_inputs(_built(), stage, name)]:
        ctx = _built()
        if key is None:  # its model changed
            ctx.store.put_json(paths.model_key(ctx.mode(stage), stage), {"llm": H45})
            ctx.cfg = _ctx("synthetic", llm=H45).cfg
            model = H45
        else:
            if ctx.store.exists(key):
                ctx.store.put_bytes(key, ctx.store.get_bytes(key) + b"\n")
            else:
                ctx.store.put_json(key, {"items": []})
            model = H55
        why = evaluate.stale(ctx, stage, name, model)
        assert why, (name, key)
        assert key is None or key in why
        assert evaluate.read(ctx, stage, name, model) is None
        _never_consumed(ctx, stage, name, model)


@pytest.mark.parametrize(("name", "stage"), CASES)
def test_an_unstamped_artifact_is_never_consumed(name, stage):
    ctx = _built()
    key = evaluate.artifact_key(ctx, stage, name)
    body = ctx.store.get_json(key)
    del body["lineage"]
    ctx.store.put_json(key, body)
    assert "no provenance stamp" in evaluate.stale(ctx, stage, name, H55)
    assert evaluate.read(ctx, stage, name, H55) is None
    _never_consumed(ctx, stage, name, H55)


def _built():
    ctx = _ctx("synthetic", llm=H55)
    _build(ctx, H55)
    return ctx


def _never_consumed(ctx, stage, name, model):
    """No model step that makes or reads it carries on (without FRESH=1), and
    the report ignores it."""
    for step in MODEL_STEPS:
        reads = any(
            a.step == step and (a.name == name or name in a.inputs) for a in lineage.ARTIFACTS
        )
        if not reads:
            continue
        before = dict(ctx.store.data)
        with pytest.raises(evaluate.Stale) as exc:
            evaluate.prepare(ctx, stage, step)
        assert "FRESH=1" in str(exc.value)
        assert ctx.store.data == before, step
    if name in ("m4", "m5", "topics", "review"):
        s = evaluate.summary(ctx, stage)
        got = {
            "m4": s.get("m4"),
            "m5": s.get("m5"),
            "topics": (s.get("m4") or {}).get("topics"),
            "review": ((s.get("m4") or {}).get("topics") or {}).get("indicative_only") or None,
        }[name]
        assert not got, name


def test_check_is_generic():
    want = lineage.stamp(H55, {"a": "1", "b": "2"})
    assert lineage.check({"lineage": want}, want) is None
    assert "no provenance stamp" in lineage.check({}, want)
    assert "no provenance stamp" in lineage.check(None, want)
    assert H45 in lineage.check({"lineage": lineage.stamp(H45, {"a": "1", "b": "2"})}, want)
    assert "b" in lineage.check({"lineage": lineage.stamp(H55, {"a": "1", "b": "3"})}, want)
    assert "b" in lineage.check({"lineage": lineage.stamp(H55, {"a": "1"})}, want)
    # Any model, when none is expected (another stage's query sets).
    assert lineage.check({"lineage": lineage.stamp(H45, {})}, lineage.stamp(None, {})) is None


# --- finding 1: an unstamped checkpoint is not passed off as the new model's ---


@pytest.mark.parametrize("step", ["gen_queries", "bench", "judge"])
def test_unstamped_checkpoints_stop_a_model_step_and_nothing_is_stamped(step):
    ctx = _ctx(llm=H45)
    ctx.store.put_json(q("known-item.json"), [_query()])  # no stamp: who made it is unknown
    ctx.store.put_json(q("topics.json"), [{"query": "t"}])
    ctx.store.put_json(r("m4.json"), {"styles": {}})
    ctx.store.put_json(r("topics.json"), {"hybrid_ndcg": 0.5})
    before = dict(ctx.store.data)
    with pytest.raises(evaluate.Stale) as exc:
        getattr(evaluate, step)(ctx, "stage1")
    assert "no provenance stamp" in str(exc.value)
    assert "make spike-stage1 LLM=haiku-4-5 FRESH=1" in str(exc.value)
    assert ctx.store.data == before
    assert not ctx.store.exists(paths.model_key("real", "stage1"))


def test_unstamped_results_are_not_reported_as_the_stages_model():
    ctx = _ctx(llm=H45)
    ctx.store.put_json(paths.model_key("real", "stage1"), {"llm": H45})
    ctx.store.put_json(r("m4.json"), {"styles": {"keyword": 1.0}, "overall": 1.0})
    ctx.store.put_json(r("topics.json"), {"hybrid_ndcg": 0.9, "best_single_ndcg": 0.1})
    s = evaluate.summary(ctx, "stage1")
    assert "m4" not in s
    assert any("m4" in w and "no provenance stamp" in w for w in s["warnings"])


def test_a_stage_with_no_recorded_model_owns_no_model_work():
    ctx = _ctx(llm=H55)
    _build(ctx, H55, stages=("stage1",))
    ctx.store.delete(paths.model_key("real", "stage1"))
    s = evaluate.summary(ctx, "stage1")
    assert "m4" not in s and "m5" not in s
    assert any("m4" in w and "none recorded" in w for w in s["warnings"])


def test_fresh_regenerates_unstamped_queries_without_reading_them(monkeypatch):
    ctx = _ctx(llm=H45, fresh=True)
    ctx.store.put_json(q("known-item.json"), [_query("unknown origin")])
    seen = []

    def fake_generate(ctx, stage, source, name, styles, per_style):
        seen.append(evaluate.known_items(ctx, stage, ctx.cfg.llm))
        evaluate.write(ctx, stage, name, {"items": [_query("new")]}, ctx.cfg.llm)

    monkeypatch.setattr(evaluate, "_generate", fake_generate)
    monkeypatch.setattr(evaluate, "gen_topics", lambda ctx, stage: None)
    evaluate.gen_queries(ctx, "stage1")
    assert seen == [[]]  # the unknown queries were never read
    got = evaluate.read(ctx, "stage1", "personal-queries", H45)
    assert got["items"] == [_query("new")]


# --- finding 2: a fallback review applies only to the model and sets it checked ---


def _stage2a_judged_by(ctx, model):
    ctx.store.put_json(paths.model_key(ctx.mode("stage2a"), "stage2a"), {"llm": model})
    for name in ("enron-queries", "enron-topics", "m4", "topics"):
        evaluate.write(ctx, "stage2a", name, _value(name), model)


def test_a_stage_1_review_does_not_apply_to_a_stage_judged_by_another_model(capsys):
    ctx = _ctx("real", llm=H45)
    _build(ctx, H55, stages=("stage1",))
    assert evaluate.summary(ctx, "stage1")["m4"]["topics"]["indicative_only"] is True
    _stage2a_judged_by(ctx, H45)
    s = evaluate.summary(ctx, "stage2a")
    assert s["m4"]["topics"]["indicative_only"] is False
    assert any("review of stage1" in w and H55 in w for w in s["warnings"])


def test_a_stage_1_review_applies_when_the_model_and_reviewed_sets_match():
    ctx = _ctx("real", llm=H55)
    _build(ctx, H55, stages=("stage1",))
    _stage2a_judged_by(ctx, H55)
    s = evaluate.summary(ctx, "stage2a")
    assert s["m4"]["topics"]["indicative_only"] is True
    assert not any("review" in w for w in s["warnings"])


def test_a_stage_1_review_does_not_apply_to_another_grade_set():
    # Synthetic step A grades its personal topics afresh: not the grades reviewed.
    ctx = _ctx("synthetic", llm=H55)
    _build(ctx, H55, stages=("stage1",))
    _stage2a_judged_by(ctx, H55)
    s = evaluate.summary(ctx, "stage2a")
    assert s["m4"]["topics"]["indicative_only"] is False
    assert any("review of stage1" in w and "grades/vectors=real" in w for w in s["warnings"])


def test_a_stage_1_review_does_not_apply_once_the_personal_queries_change():
    ctx = _ctx("real", llm=H55)
    _build(ctx, H55, stages=("stage1",))
    review = ctx.store.get_json(r("review.json"))
    _stage2a_judged_by(ctx, H55)
    evaluate.write(ctx, "stage1", "personal-queries", {"items": [_query("new")]}, H55)
    for name in ("m4", "topics"):  # scored and judged on the new set
        evaluate.write(ctx, "stage2a", name, _value(name), H55)
    assert ctx.store.get_json(r("review.json")) == review
    s = evaluate.summary(ctx, "stage2a")
    assert s["m4"]["topics"]["indicative_only"] is False


# --- finding 3: new stage 1 queries invalidate every later stage's results ---


def _rerun_stage1_queries(ctx):
    evaluate.write(ctx, "stage1", "personal-queries", {"items": [_query("new words")]}, H45)
    ctx.store.put_json(paths.model_key("real", "stage1"), {"llm": H45})


def test_new_stage_1_queries_make_stage_2_results_stale_in_the_report():
    ctx = _ctx("real", llm=H55)
    _build(ctx, H55)
    _rerun_stage1_queries(ctx)
    s = evaluate.summary(ctx, "stage2a")
    assert "m4" not in s
    stale = [w for w in s["warnings"] if "known-item.json" in w and "stage1" in w]
    assert stale and "make spike-stage2a" in stale[0]


@pytest.mark.parametrize("step", ["bench", "judge"])
def test_new_stage_1_queries_stop_stage_2_steps_without_fresh(step):
    ctx = _ctx("real", llm=H55)
    _build(ctx, H55)
    _rerun_stage1_queries(ctx)
    before = dict(ctx.store.data)
    with pytest.raises(evaluate.Stale) as exc:
        getattr(evaluate, step)(ctx, "stage2a")
    assert q("known-item.json") in str(exc.value)
    assert "make spike-stage2a LLM=haiku-5-5 FRESH=1 VECTORS=real" in str(exc.value)
    assert ctx.store.data == before


def test_with_fresh_stage_2_rescores_m4_on_the_new_queries(monkeypatch):
    ctx = _ctx("real", llm=H55, fresh=True)
    _build(ctx, H55)
    _rerun_stage1_queries(ctx)
    scored = []

    def fake_m4(ctx, stage, search):
        scored.append([x["query"] for x in evaluate.known_items(ctx, stage, ctx.cfg.llm)])
        return _value("m4")

    monkeypatch.setattr(evaluate, "load_records", lambda ctx, stage: [])
    monkeypatch.setattr(evaluate, "Searcher", lambda ctx: None)
    monkeypatch.setattr(evaluate, "m4_known_item", fake_m4)
    for name in ("m1", "m2", "m3", "m6", "m7", "m8"):
        ctx.store.put_json(r(f"{name}.json", stage="stage2a"), {})
    evaluate.bench(ctx, "stage2a")
    assert scored and "new words" in scored[0]
    assert evaluate.read(ctx, "stage2a", "m4", H55) is not None
