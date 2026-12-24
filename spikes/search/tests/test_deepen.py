"""The deep step: longer lists for M4's queries, saved as they come, and the
figures made from them."""

import json
import threading

import pytest

from searchspike import chain, deepen, evaluate, lineage
from searchspike.config import ConfigError
from tests import world
from tests.test_deadline_loops import AfterChecks
from tests.test_rescore import _run

H55 = world.H55


def _filler(p, n=100):
    return [f"{p}{i}" for i in range(n)]


def _at(rank, p):
    """A list of 100 with the target "x" at `rank` (from 1)."""
    out = _filler(p)
    out[rank - 1] = "x"
    return out


def test_found_counts_an_answer_only_from_its_depth_on():
    runs = {
        "a": _run("meaning", "x", text=_at(15, "t"), vector=_filler("v"), hybrid=_at(60, "h")),
    }
    got = deepen.found_by_depth(runs)

    def row(name):
        return [got[name][str(d)]["meaning"] for d in deepen.DEPTHS]

    assert row("text") == [0, 1, 1, 1]
    assert row("vector") == [0, 0, 0, 0]
    assert row("hybrid") == [0, 0, 0, 1]
    assert row("text or vector") == row("any list") == [0, 1, 1, 1]


def test_a_deeper_cut_lets_a_merge_find_what_both_lists_rank_low():
    # Eleventh in both: no ten-long merge can return it; agreement lifts it at 20.
    r = _run("meaning", "x", text=_at(11, "t"), vector=_at(11, "v"), hybrid=_filler("h"))
    q = "the house"
    assert "x" not in deepen.CANDIDATES["split-d10-k60-w0.5"](r, q)
    assert deepen.CANDIDATES["split-d20-k60-w0.5"](r, q)[0] == "x"


def test_lookups_take_hybrids_top_ten_at_any_depth():
    r = _run("codes", "x", text=_filler("t"), vector=_filler("v"), hybrid=_filler("h"))
    for name in ("split-d10-k1-w0.5", "split-d100-k60-w0.8", "hybrid"):
        assert deepen.CANDIDATES[name](r, "AB1234") == _filler("h", 10)


def _benched(monkeypatch):
    ctx = world.make(monkeypatch)
    world.run(ctx, "stage1", ("gen-queries", "bench", "judge", "cold", "report"))
    return ctx


def _count_searches(monkeypatch):
    seen = []
    real = world.FakeSearch.run

    def run(self, mode, text, flt=None, top_k=10, **kw):
        seen.append((mode, text, top_k))
        return real(self, mode, text, flt=flt, top_k=top_k, **kw)

    monkeypatch.setattr(world.FakeSearch, "run", run)
    return seen


def _personal(ctx):
    queries, _ = evaluate.complete_runs(ctx, "stage1")
    return [q for q in queries if q["set"] == "jmap"]


def test_the_step_searches_each_query_once_a_mode_and_a_rerun_searches_nothing(monkeypatch):
    ctx = _benched(monkeypatch)
    queries = _personal(ctx)
    seen = _count_searches(monkeypatch)
    deepen.deep(ctx, "stage1")
    assert len(seen) == 3 * len(queries)
    assert {k for _, _, k in seen} == {deepen.DEPTH}
    seen.clear()
    monkeypatch.setattr(evaluate, "Searcher", lambda ctx: pytest.fail("searched again"))
    deepen.deep(ctx, "stage1")
    assert not seen


def test_a_run_cut_by_the_deadline_keeps_its_lists_and_saves_no_result(monkeypatch):
    ctx = _benched(monkeypatch)
    seen = _count_searches(monkeypatch)
    with chain.working_to(AfterChecks(5)), pytest.raises(chain.Deadline):
        deepen.deep(ctx, "stage1")
    kept = ctx.store.get_json(evaluate.artifact_key(ctx, "stage1", "deep-runs"))
    assert kept and len(seen) == 3 * len(kept)
    assert not ctx.store.exists(evaluate.artifact_key(ctx, "stage1", "deep"))
    deepen.deep(ctx, "stage1")
    assert len(seen) == 3 * len(_personal(ctx))


def test_queries_are_searched_a_few_at_once_and_saved_in_their_order(monkeypatch):
    ctx = _benched(monkeypatch)
    together = threading.Barrier(deepen.WORKERS, timeout=10)
    first = list(range(deepen.WORKERS))
    real = world.FakeSearch.run

    def run(self, mode, text, **kw):
        if mode == evaluate.MODES[0] and first:
            first.pop()
            together.wait()  # passes only if WORKERS queries are under way
        return real(self, mode, text, **kw)

    monkeypatch.setattr(world.FakeSearch, "run", run)
    deepen.deep(ctx, "stage1")
    kept = ctx.store.get_json(evaluate.artifact_key(ctx, "stage1", "deep-runs"))
    assert list(kept) == [evaluate.run_id(q) for q in _personal(ctx)]


def test_a_deadline_inside_a_search_keeps_the_queries_that_finished(monkeypatch):
    ctx = _benched(monkeypatch)
    queries = _personal(ctx)
    real = world.FakeSearch.run

    def run(self, mode, text, **kw):
        if text == queries[1]["query"]:
            raise chain.Deadline("cut in a worker")
        return real(self, mode, text, **kw)

    monkeypatch.setattr(world.FakeSearch, "run", run)
    with pytest.raises(chain.Deadline):
        deepen.deep(ctx, "stage1")
    kept = ctx.store.get_json(evaluate.artifact_key(ctx, "stage1", "deep-runs"))
    batch = queries[: deepen.WORKERS]
    want = [evaluate.run_id(q) for q in batch if q["query"] != queries[1]["query"]]
    assert want and list(kept) == want


def test_the_step_calls_no_claude_model(monkeypatch):
    ctx = _benched(monkeypatch)
    ledger = [k for k in ctx.store.data if "llm-" in k]
    before = {k: ctx.store.data[k] for k in ledger}
    ctx._clients["bedrock-runtime"].invoke_model = lambda **kw: pytest.fail("a model call")
    deepen.deep(ctx, "stage1")
    assert {k: v for k, v in ctx.store.data.items() if "llm-" in k} == before


def test_the_result_and_output_hold_no_query_or_key(monkeypatch, capsys):
    ctx = _benched(monkeypatch)
    capsys.readouterr()
    deepen.deep(ctx, "stage1")
    body = evaluate.read(ctx, "stage1", "deep", H55)
    assert body["n"] == len(_personal(ctx))
    del body[lineage.FIELD]
    shown = json.dumps(body) + capsys.readouterr().out
    for q in _personal(ctx):
        assert q["query"] not in shown and q["target"] not in shown


def test_test_records_loaded_since_m4_are_left_out(monkeypatch):
    ctx = _benched(monkeypatch)
    real = world.FakeSearch.run

    def run(self, mode, text, **kw):
        out = real(self, mode, text, **kw)
        return {**out, "keys": ["deltest:1", "labeltest:2", *out["keys"]]}

    monkeypatch.setattr(world.FakeSearch, "run", run)
    deepen.deep(ctx, "stage1")
    got = evaluate.read(ctx, "stage1", "deep", H55)
    assert got["same_top10"] == {m: 1.0 for m in evaluate.MODES}


def test_the_report_shows_it_and_the_verdict_stands(monkeypatch):
    ctx = _benched(monkeypatch)
    verdict = evaluate.read(ctx, "stage1", "report", H55)["verdict"]
    deepen.deep(ctx, "stage1")
    evaluate.report(ctx, "stage1")
    md = ctx.store.get_bytes(evaluate._res(ctx, "stage1", "report.md")).decode()
    assert "## Deeper lists (not a verdict input)" in md
    assert evaluate.read(ctx, "stage1", "report", H55)["verdict"] == verdict


def test_synthetic_vectors_are_refused(monkeypatch):
    with pytest.raises(ConfigError, match="real"):
        deepen.deep(world.make(monkeypatch, vectors="synthetic"), "stage2a")
