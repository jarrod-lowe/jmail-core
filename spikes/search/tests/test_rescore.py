"""The merge step: saved M4 lists re-scored with other merges and routers, with
no search, no embedding and no model call."""

import json

import pytest

from searchspike import evaluate, lineage, rescore
from searchspike.config import ConfigError
from tests import world

H55 = world.H55


def _run(style, target, text=(), vector=(), hybrid=(), hits=None):
    return {
        "style": style,
        "set": "jmap",
        "target": target,
        "hits": hits or [target],
        "text": list(text),
        "vector": list(vector),
        "hybrid": list(hybrid),
    }


# --- the merge ---


def test_wrrf_with_equal_weights_is_plain_reciprocal_rank_fusion():
    assert rescore.wrrf(["a", "b"], ["b", "c"], 0.5, 60) == ["b", "a", "c"]


def test_wrrf_weight_favours_the_vector_list():
    text, vector = ["t1", "t2"], ["v1", "v2"]
    assert rescore.wrrf(text, vector, 0.9, 60)[:2] == vector
    assert rescore.wrrf(text, vector, 0.1, 60)[:2] == text


def test_wrrf_with_a_small_k_interleaves_where_k_60_only_switches():
    text = [f"t{i}" for i in range(10)]
    vector = [f"v{i}" for i in range(10)]
    assert rescore.wrrf(text, vector, 0.6, 60) == vector  # text can't get in at all
    mixed = rescore.wrrf(text, vector, 0.6, 1)
    assert "t0" in mixed and "v0" in mixed and len(mixed) == 10


# --- the router ---


@pytest.mark.parametrize(
    "query",
    ["AB1234", "invoice 2024-00017", "jo@example.com", '"garden notes"', "plumber invoice"],
)
def test_every_router_sends_lookups_to_the_lookup_side(query):
    assert not any(natural(query) for natural in rescore.ROUTERS.values())


def test_every_router_but_question_sends_a_description_to_vector():
    q = "that message about when the people were coming to fix the leak"
    got = {name: natural(q) for name, natural in rescore.ROUTERS.items()}
    assert got.pop("question") is False
    assert all(got.values())
    assert rescore.ROUTERS["question"]("when is the plumber coming")


def test_a_code_in_a_sentence_is_still_a_lookup_but_a_year_is_not():
    assert not rescore.ROUTERS["stop2"]("what was the total for the order AB1234")
    assert rescore.ROUTERS["stop2"]("what was the trip we took in 2019")


def test_the_router_sees_only_the_query_text():
    # Same text, different style label: the same list is chosen.
    runs = {
        "a": _run("codes", "x", vector=["x"], hybrid=["y"]),
        "b": _run("meaning", "x", vector=["x"], hybrid=["y"]),
    }
    text = "what was the thing about the house"
    ranked = rescore.CANDIDATES["route-stop2-hybrid"]
    assert ranked(runs["a"], text) == ranked(runs["b"], text) == ["x"]


def test_split_sends_codes_to_hybrid_and_merges_the_rest():
    r = _run("meaning", "x", text=["t"], vector=["v"], hybrid=["h"])
    split = rescore.CANDIDATES["split-k1-w0.7"]
    assert split(r, "AB1234") == ["h"]
    assert split(r, "the house") == ["v", "t"]


# --- scoring ---


def _queries(runs, text="plumber"):
    return {qid: text for qid in runs}


def test_a_ceiling_counts_what_either_list_found():
    runs = {
        "a": _run("meaning", "x", text=["x"], vector=["y"]),
        "b": _run("meaning", "x", text=["z"], vector=["x"]),
        "c": _run("meaning", "x", text=["z"], vector=["y"], hybrid=["x"]),
        "d": _run("meaning", "x", text=["z"], vector=["y"], hybrid=["y"]),
    }
    got = rescore.score(runs, _queries(runs), {})
    assert got["ceilings"]["text+vector"]["meaning"] == 0.5
    assert got["ceilings"]["any list"]["meaning"] == 0.75
    for c in got["candidates"].values():
        if c["kind"] == "merge":
            assert c["styles"]["meaning"]["success10"] <= 0.5


def test_judgements_bound_the_adjusted_figure_and_unjudged_pairs_are_counted():
    runs = {
        "a": _run("meaning", "x", vector=["good"]),
        "b": _run("meaning", "x", vector=["bad"]),
        "c": _run("meaning", "x", vector=["never judged"]),
        "d": _run("meaning", "x", vector=["x"]),
    }
    judged = {("a", "good"): True, ("b", "bad"): False}
    got = rescore.score(runs, _queries(runs), judged)["candidates"]["vector"]["styles"]["meaning"]
    assert got["success10"] == 0.25
    assert got["adjusted_low"] == 0.5  # the unjudged one as a miss
    assert got["adjusted_high"] == 0.75  # ... and as a hit
    assert got["unjudged"] == 1


def test_an_empty_list_is_a_miss_not_an_unjudged_pair():
    runs = {"a": _run("meaning", "x")}
    got = rescore.score(runs, _queries(runs), {})["candidates"]["vector"]["styles"]["meaning"]
    assert (got["success10"], got["adjusted_high"], got["unjudged"]) == (0.0, 0.0, 0)


def test_routing_reports_how_often_each_style_went_to_vector():
    runs = {
        "a": _run("meaning", "x", vector=["x"]),
        "b": _run("codes", "y", hybrid=["y"]),
    }
    texts = {"a": "what was the thing about the house", "b": "AB1234"}
    got = rescore.score(runs, texts, {})["candidates"]["route-stop2-hybrid"]
    assert got["to_vector"] == {"meaning": 1.0, "codes": 0.0}
    assert got["styles"]["meaning"]["success10"] == got["styles"]["codes"]["success10"] == 1.0


def test_enron_queries_are_left_out():
    runs = {"a": _run("meaning", "x", vector=["x"]), "b": _run("meaning", "x")}
    runs["b"]["set"] = "enron-a"
    got = rescore.score(runs, _queries(runs), {})
    assert got["n"] == 1


def test_held_out_scores_a_choice_on_queries_that_did_not_make_it():
    # Ten meaning queries only vector finds, ten codes only hybrid finds: every
    # split chooses routing, and the held-out halves confirm it.
    runs, texts = {}, {}
    for i in range(10):
        runs[f"m{i}"] = _run("meaning", "x", vector=["x"], text=["z"], hybrid=["z"])
        texts[f"m{i}"] = "what was the thing about the house"
        runs[f"c{i}"] = _run("codes", "y", vector=["z"], text=["z"], hybrid=["y"])
        texts[f"c{i}"] = "AB1234"
    held = rescore.held_out(rescore.score_table(runs, texts), seed=1)
    assert held["styles"] == {"codes": 1.0, "meaning": 1.0}
    assert all(name.startswith("route-") for name in held["chosen"])
    assert sum(held["chosen"].values()) == 2 * rescore.SPLITS


def test_held_out_never_offers_the_single_modes_as_a_merge():
    assert {"text", "vector", "hybrid"}.isdisjoint(rescore.choices(rescore.CANDIDATES))


# --- the step ---


def _ran(monkeypatch):
    ctx = world.make(monkeypatch)
    world.run(ctx, "stage1", ("gen-queries", "bench", "judge", "cold", "report"))
    return ctx


def test_the_step_calls_no_model_search_or_index(monkeypatch, capsys):
    ctx = _ran(monkeypatch)
    ledger = dict(ctx.store.data)

    def refuse(*a, **kw):
        raise AssertionError("the merge step made a call")

    ctx._clients.clear()
    monkeypatch.setattr(type(ctx), "client", refuse)
    monkeypatch.setattr(type(ctx), "index", refuse)
    monkeypatch.setattr(evaluate, "Searcher", refuse)
    rescore.merge(ctx, "stage1")
    wrote = {k for k, v in ctx.store.data.items() if ledger.get(k) != v}
    key = evaluate.artifact_key(ctx, "stage1", "merge")
    assert key in wrote
    assert all(k.startswith(("results/", "state/progress")) for k in wrote), wrote
    # The saved figures, the report section and the output hold no query and no key.
    queries = evaluate.items(ctx.store.get_json(evaluate.artifact_key(ctx, "stage1", QUERIES)))
    body = ctx.store.get_json(key)
    del body[lineage.FIELD]
    shown = json.dumps(body) + capsys.readouterr().out
    for q in queries:
        assert q["query"] not in shown and q["target"] not in shown


QUERIES = "personal-queries"


def test_the_step_uses_the_judge_steps_saved_replies(monkeypatch):
    ctx = _ran(monkeypatch)
    rescore.merge(ctx, "stage1")
    got = evaluate.read(ctx, "stage1", "merge", H55)
    topics = evaluate.read(ctx, "stage1", "topics", H55)
    # Every miss of a single mode was judged, so its adjusted figure is exact,
    # and is the judge step's own.
    for mode in evaluate.MODES:
        for style, d in got["candidates"][mode]["styles"].items():
            assert d["unjudged"] == 0
            adjusted = topics["ambiguity"]["adjusted"]
            if adjusted:
                assert d["adjusted_low"] == d["adjusted_high"] == adjusted[mode]["styles"][style]


def test_a_rerun_replaces_the_result(monkeypatch):
    ctx = _ran(monkeypatch)
    rescore.merge(ctx, "stage1")
    key = evaluate.artifact_key(ctx, "stage1", "merge")
    first = ctx.store.data[key]
    ctx.store.put_json(key, {"stale": True})
    rescore.merge(ctx, "stage1")
    assert ctx.store.data[key] == first


def test_the_report_shows_the_merge_and_leaves_the_verdict_alone(monkeypatch):
    ctx = _ran(monkeypatch)
    report = evaluate._res(ctx, "stage1", "report.md")
    before = ctx.store.get_bytes(report).decode()
    assert "Merging and routing" not in before
    verdict = evaluate.read(ctx, "stage1", "report", H55)["verdict"]
    rescore.merge(ctx, "stage1")
    evaluate.report(ctx, "stage1")
    after = ctx.store.get_bytes(report).decode()
    assert "## Merging and routing (not a verdict input)" in after
    assert "route-stop2-hybrid" in after
    assert evaluate.read(ctx, "stage1", "report", H55)["verdict"] == verdict


def test_a_stale_merge_is_left_out_of_the_report_and_names_its_own_step(monkeypatch):
    ctx = _ran(monkeypatch)
    rescore.merge(ctx, "stage1")
    key = evaluate.artifact_key(ctx, "stage1", "merge")
    body = ctx.store.get_json(key)
    body[lineage.FIELD]["inputs"][evaluate._b(ctx, "stage1", "m4-runs.json")] = "other"
    ctx.store.put_json(key, body)
    s = evaluate.summary(ctx, "stage1")
    assert "merge" not in s
    warning = next(w for w in s["warnings"] if w.startswith("merge is stale"))
    assert "make spike-run STEP=merge STAGE=stage1" in warning
    assert "FRESH" not in warning  # it is free to remake, and nothing else need be


def test_synthetic_vectors_are_refused(monkeypatch):
    ctx = world.make(monkeypatch, vectors="synthetic")
    with pytest.raises(ConfigError, match="real"):
        rescore.merge(ctx, "stage2a")


def test_the_cli_runs_the_step(monkeypatch):
    from searchspike import cli

    seen = []
    monkeypatch.setattr(rescore, "merge", lambda ctx, stage: seen.append(stage))
    cli.run_step(world.make(monkeypatch), "merge", "stage1")
    assert seen == ["stage1"]
