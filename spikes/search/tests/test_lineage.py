"""Content-addressed lineage: every artifact records the model that made it and
the identity of everything its producer read (recorded, not declared: see
test_recorded_lineage.py). An artifact is used only if its stamp exists, its
model is the one expected and every recorded input is unchanged; otherwise it
is stale and never consumed."""

import pytest

from searchspike import evaluate, lineage, paths
from tests import world
from tests.test_evaluate import _ctx, save

H55, H45 = "haiku-5-5", "haiku-4-5"
MODEL_STEPS = ("gen-queries", "bench", "judge", "review")


def q(name, mode="real", stage="stage1"):
    return paths.queries_key(mode, stage, name)


def r(name, mode="real", stage="stage1"):
    return paths.results_key(mode, stage, name)


def _query(text="old words", target="jmap:1", qset="jmap"):
    return {"set": qset, "target": target, "style": "keyword", "query": text, "hits": [target]}


def _world():
    """Both stages run start to finish by haiku-5-5 (tests/world.py)."""
    return world.done(H55)


def _ctx_for(stage, llm=H55, fresh=False):
    ctx = _ctx("real" if stage == "stage1" else "synthetic", llm=llm, fresh=fresh)
    ctx.store.data = _world()
    return ctx


def _cases():
    """(artifact, stage, input) for every recorded input of every stamped artifact."""
    data = _world()
    out = []
    for stage in ("stage1", "stage2a"):
        ctx = _ctx_for(stage)
        for a in lineage.ARTIFACTS:
            key = evaluate.artifact_key(ctx, stage, a.name)
            if a.stamped and key in data and evaluate._owner(a.name, stage) == stage:
                stamp = ctx.store.get_json(key)[lineage.FIELD]
                out += [(a.name, stage, k) for k in stamp["inputs"]]
                out.append((a.name, stage, None))
    return out


CASES = _cases()
ARTIFACTS = sorted({(n, s) for n, s, _ in CASES})


def _change(ctx, key):
    """Change an input: rewrite a file, add to a listing, remove an addressed entry."""
    if key.endswith("*"):
        ctx.store.put_json(key[:-1] + "zz-added.json", {})
    elif ctx.store.exists(key) and lineage.addressed(key):
        ctx.store.delete(key)
    elif ctx.store.exists(key):
        ctx.store.put_bytes(key, ctx.store.get_bytes(key) + b"\n")
    else:
        ctx.store.put_json(key, {"items": []})


@pytest.mark.parametrize(("name", "stage", "key"), [c for c in CASES if c[2]])
def test_changing_any_recorded_input_makes_an_artifact_stale_and_it_is_never_consumed(
    name, stage, key
):
    ctx = _ctx_for(stage)
    _change(ctx, key)
    why = evaluate.stale(ctx, stage, name, H55)
    assert why and key in why, (name, key)
    assert evaluate.read(ctx, stage, name, H55) is None
    _never_consumed(ctx, stage, name)


@pytest.mark.parametrize(("name", "stage"), ARTIFACTS)
def test_another_models_work_is_never_consumed(name, stage):
    if not lineage.BY_NAME[name].model:
        return  # model-free work is any model's
    ctx = _ctx_for(stage, llm=H45)
    why = evaluate.stale(ctx, stage, name, H45)
    assert why and H55 in why
    assert evaluate.read(ctx, stage, name, H45) is None
    for step in MODEL_STEPS:
        if lineage.STEPS.index(step) >= lineage.STEPS.index(lineage.BY_NAME[name].step):
            with pytest.raises(evaluate.Stale) as exc:
                evaluate.prepare(ctx, stage, step)
            assert "FRESH=1" in str(exc.value) and "LLM=haiku-5-5" in str(exc.value)


@pytest.mark.parametrize(("name", "stage"), ARTIFACTS)
def test_an_unstamped_artifact_is_never_consumed(name, stage):
    ctx = _ctx_for(stage)
    key = evaluate.artifact_key(ctx, stage, name)
    body = ctx.store.get_json(key)
    del body["lineage"]
    ctx.store.put_json(key, body)
    assert "no provenance stamp" in evaluate.stale(ctx, stage, name, H55)
    assert evaluate.read(ctx, stage, name, H55) is None
    _never_consumed(ctx, stage, name)


def _never_consumed(ctx, stage, name):
    """No step that makes it, or runs after the step that does, carries on
    (without FRESH=1), and the report ignores it."""
    made_by = lineage.STEPS.index(lineage.BY_NAME[name].step)
    for step in MODEL_STEPS:
        if lineage.STEPS.index(step) < made_by:
            continue
        before = dict(ctx.store.data)
        with pytest.raises(evaluate.Stale) as exc:
            evaluate.check_before(ctx, stage, step, H55)
        assert "FRESH=1" in str(exc.value)
        assert ctx.store.data == before, step
    s = evaluate.summary(ctx, stage)
    shown = {
        "m1": s.get("m1"),
        "m2": s.get("m2"),
        "m3": s.get("m3"),
        "m4": s.get("m4"),
        "m5": s.get("m5"),
        "m7": s.get("m7"),
        "m8": s.get("m8"),
        "cold": (s.get("m1") or {}).get("cold_p95_e2e"),
        "topics": (s.get("m4") or {}).get("topics"),
    }
    if name in shown:
        assert not shown[name], name
    if name == "review":
        assert "Optional human review not done; model results are unchecked." in s["notes"]


def test_check_is_generic():
    stamp = lineage.stamp(H55, {"a": "1", "b": "2"})
    now = {"a": "1", "b": "2"}
    assert lineage.check({"lineage": stamp}, H55, now) is None
    assert "no provenance stamp" in lineage.check({}, H55, now)
    assert "no provenance stamp" in lineage.check(None, H55, now)
    assert H45 in lineage.check({"lineage": stamp}, H45, now)
    assert "b" in lineage.check({"lineage": stamp}, H55, {"a": "1", "b": "3"})
    assert "b" in lineage.check({"lineage": stamp}, H55, {"a": "1"})  # removed since
    assert "b" in lineage.check({"lineage": stamp}, H55, lambda k: "1")
    # Any model, when none is expected (another stage's query sets).
    assert lineage.check({"lineage": stamp}, None, now) is None


# --- an unstamped checkpoint is not passed off as the new model's ---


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
    ctx = _ctx_for("stage1")
    ctx.store.delete(paths.model_key("real", "stage1"))
    s = evaluate.summary(ctx, "stage1")
    assert "m4" not in s and "m5" not in s
    assert any("m4" in w and "none recorded" in w for w in s["warnings"])


def test_fresh_regenerates_unstamped_queries_without_reading_them(monkeypatch):
    ctx = _ctx(llm=H45, fresh=True)
    ctx.store.put_json(q("known-item.json"), [_query("unknown origin")])
    seen = []

    def fake_generate(ctx, stage, source, name, styles, per_style):
        seen.append(items_of(evaluate.read(ctx, stage, name, ctx.cfg.llm)))
        save(ctx, stage, name, {"items": [_query("new")]}, ctx.cfg.llm)

    monkeypatch.setattr(evaluate, "_generate", fake_generate)
    monkeypatch.setattr(evaluate, "gen_topics", lambda ctx, stage: None)
    evaluate.gen_queries(ctx, "stage1")
    assert seen == [[]]  # the unknown queries were never read
    got = evaluate.read(ctx, "stage1", "personal-queries", H45)
    assert got["items"] == [_query("new")]


def items_of(value):
    return evaluate.items(value)


# --- a stage 1 review applies only to the model and the sets it checked ---


def _stages(monkeypatch, stage2_model, vectors="real", after_stage1=None):
    """Stage 1 with its review by haiku-5-5, then stage 2a by `stage2_model`."""
    s1 = world.make(monkeypatch)
    world.run(s1, "stage1", world.STEPS)
    if after_stage1:
        after_stage1(s1)
    s2 = world.make(monkeypatch, vectors=vectors, llm=stage2_model, store=s1.store)
    world.run(s2, "stage2a")
    return s1, s2


def test_a_stage_1_review_applies_when_the_model_and_reviewed_sets_match(monkeypatch):
    _, s2 = _stages(monkeypatch, H55)
    s = evaluate.summary(s2, "stage2a")
    assert s["m4"]["topics"]["indicative_only"] is evaluate.read(s2, "stage1", "review", H55).get(
        "indicative_only"
    )
    assert not any("review" in w for w in s["warnings"])
    assert not any("review not done" in n for n in s["notes"])


def test_a_stage_1_review_does_not_apply_to_a_stage_judged_by_another_model(monkeypatch):
    _, s2 = _stages(monkeypatch, H45)
    s = evaluate.summary(s2, "stage2a")
    assert s["m4"]["topics"]["indicative_only"] is False
    assert any("review of stage1" in w and H55 in w for w in s["warnings"])


def test_a_stage_1_review_does_not_apply_to_another_grade_set(monkeypatch):
    # Synthetic step A grades its personal topics afresh: not the grades reviewed.
    _, s2 = _stages(monkeypatch, H55, vectors="synthetic")
    s = evaluate.summary(s2, "stage2a")
    assert any("review of stage1" in w and "grades/vectors=real" in w for w in s["warnings"])


def test_a_stage_1_review_does_not_apply_once_the_personal_queries_change(monkeypatch):
    def new_queries(s1):
        key = q("known-item.json")
        body = s1.store.get_json(key)
        body["items"] = body["items"][1:]  # stage 1 regenerated with FRESH=1
        s1.store.put_json(key, body)
        fresh = world.make(monkeypatch, fresh=True, store=s1.store)
        world.run(fresh, "stage1", ("bench", "judge"))

    s1, s2 = _stages(monkeypatch, H55, after_stage1=new_queries)
    assert evaluate.stale(s1, "stage1", "review", H55)
    s = evaluate.summary(s2, "stage2a")
    assert any("review of stage1" in w and "known-item.json" in w for w in s["warnings"])


# --- new stage 1 queries invalidate every later stage's results ---


def _rerun_stage1_queries(ctx, model=H45):
    """Stage 1's gen-queries rerun with FRESH=1: a new set."""
    body = ctx.store.get_json(q("known-item.json"))
    new = [*body["items"], _query("new words", "jmap:5")]
    save(ctx, "stage1", "personal-queries", {"items": new}, model)
    ctx.store.put_json(paths.model_key("real", "stage1"), {"llm": model})


def test_new_stage_1_queries_make_stage_2_results_stale_in_the_report():
    ctx = _ctx_for("stage2a")
    _rerun_stage1_queries(ctx)
    s = evaluate.summary(ctx, "stage2a")
    assert "m4" not in s
    stale = [w for w in s["warnings"] if "known-item.json" in w and "stage1" in w]
    assert stale and "make spike-stage2a" in stale[0]


@pytest.mark.parametrize("step", ["bench", "judge"])
def test_new_stage_1_queries_stop_stage_2_steps_without_fresh(step):
    ctx = _ctx_for("stage2a")
    _rerun_stage1_queries(ctx)
    before = dict(ctx.store.data)
    with pytest.raises(evaluate.Stale) as exc:
        getattr(evaluate, step)(ctx, "stage2a")
    assert q("known-item.json") in str(exc.value)
    assert "make spike-stage2a LLM=haiku-5-5 FRESH=1 VECTORS=synthetic" in str(exc.value)
    assert ctx.store.data == before


def test_with_fresh_stage_2_rescores_m4_once_stage_1_has_topped_up_the_new_queries(monkeypatch):
    ctx = world.make(monkeypatch, vectors="synthetic", fresh=True, store=_ctx_for("stage2a").store)
    _rerun_stage1_queries(ctx, H55)
    # Stage 1's set isn't complete until stage 1's bench has topped it up.
    with pytest.raises(evaluate.Incomplete) as exc:
        evaluate.bench(ctx, "stage2a")
    assert "make spike-run STEP=bench STAGE=stage1" in str(exc.value)
    assert evaluate.read(ctx, "stage2a", "m4", H55) is None
    stage1 = world.make(monkeypatch, fresh=True, store=ctx.store)
    evaluate.bench(stage1, "stage1")
    evaluate.bench(ctx, "stage2a")
    runs = evaluate.m4_runs(ctx, "stage2a", evaluate.known_items(ctx, "stage2a", H55))
    assert any(k.endswith(":jmap:5:keyword") for k in runs)
    assert evaluate.read(ctx, "stage2a", "m4", H55) is not None
