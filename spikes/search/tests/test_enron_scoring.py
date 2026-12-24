"""Stage 2's Enron known-item queries through deep, rerank and grade-top, apart
from the personal ones, and the Enron mark judged as the personal marks are."""

import copy
import dataclasses

import pytest

from searchspike import deepen, evaluate, gradetop, lineage, paths, report, rerank
from searchspike.llm import BudgetExceeded
from tests import world
from tests.test_gradetop import _summary
from tests.test_judgetop import _prompts

H55 = world.H55
BASE = ("gen-queries", "bench", "judge", "cold")
SCORING = ("deep", "rerank", "grade-top")
PER_STYLE = {"stage1": 3, "stage2a": 2}
N = 2 * len(report.M4_MARKS)  # Enron queries
STAGE = "stage2a"


def _query(llm, t, style, nb, rare, v, **kw):
    """Codes queries are lookups. The other words are in every email or in none, so
    many searches miss."""
    n = int(t["key"].rsplit(":", 1)[1])
    text = f"AB{1000 + n}" if style == "codes" else f"about the notes {style}{t['set'][0]}{'x' * n}"
    return {"target": t["key"], "query": text, "style": style, "filters": {}, "rejections": 0}


@pytest.fixture
def ctx(monkeypatch):
    """Stage 1 scored, then stage 2a benched on the same store."""
    ctx = world.make(monkeypatch)
    monkeypatch.setattr(evaluate, "PER_STYLE", PER_STYLE)
    monkeypatch.setattr(evaluate, "generate_known_item", _query)
    monkeypatch.setattr(evaluate, "topup_styles", lambda styles: ["keyword"])
    monkeypatch.setattr(report, "missing_measurements", lambda *a: {})
    world.run(ctx, "stage1", (*BASE, *SCORING, "report"))
    world.run(ctx, STAGE, BASE)
    ctx.client("bedrock-runtime", rerank.REGION).seen.clear()
    return ctx


def _read(ctx, name, stage=STAGE):
    return evaluate.read(ctx, stage, name, H55)


def _report(ctx):
    evaluate.report(ctx, STAGE)
    md = ctx.store.get_bytes(evaluate._res(ctx, STAGE, "report.md")).decode()
    return md, _read(ctx, "report")


def _enron_check(md):
    (row,) = (x for x in md.splitlines() if x.startswith("| M4 Enron known-item overall"))
    return row


def _queries(ctx):
    with lineage.not_a_dependency("stamp-check"):
        return evaluate.known_items(ctx, STAGE, H55)


def test_stage_2a_judges_the_chosen_setup_for_personal_and_enron_queries(ctx):
    world.run(ctx, STAGE, SCORING)
    deep, reranked, graded = (_read(ctx, n) for n in SCORING)
    personal = sum(evaluate.is_personal(q) for q in _queries(ctx))
    for made in (deep, reranked, graded):
        assert (made["n"], made["enron"]["n"]) == (personal, N)
        for part in (made, made["enron"]):
            assert part["n"]
    assert set(graded["enron"]["systems"]) == {"hybrid", "split", "chosen"}
    md, got = _report(ctx)
    assert (got["m4_rule"], got["m4_system"], got["m4_enron"]) == ("agreed", "chosen", "chosen")
    judged = graded["enron"]["systems"]["chosen"]["as_fails"]["low"]
    row = _enron_check(md)
    assert "(chosen setup success@10, agreed rule) | ≥ 80% (red < 65%) |" in row
    assert f"| {judged * 100:.1f}% |" in row
    hybrid = graded["enron"]["systems"]["hybrid"]
    section = md.split("## M4's Enron mark: both rules")[1].split("\n## ")[0]
    for label, value in (
        ("The chosen setup | agreed", judged),
        ("The index's own hybrid | agreed", hybrid["as_fails"]["low"]),
        ("The index's own hybrid | strict", hybrid["strict"]),
        ("strict", _read(ctx, "m4")["enron_overall"]),
    ):
        assert f"{label} | {value * 100:.1f}% |" in section
    assert "judges the chosen setup under the agreed rule too" in md
    assert "topic marks (nDCG@10) judge the index's own hybrid" in md
    assert "judged by two rules" not in md
    for q in _queries(ctx):
        assert q["target"] not in md
    for made in (deep, reranked, graded):
        for q in _queries(ctx):
            assert q["target"] not in str({k: v for k, v in made.items() if k != lineage.FIELD})


@pytest.mark.parametrize("missing", ["grade-top", "enron", "enron chosen", "mismatch", "stale"])
def test_without_a_whole_current_grading_the_enron_mark_is_as_before(ctx, missing):
    before = _enron_check(_report(ctx)[0])
    assert "| M4 Enron known-item overall | " in before
    if missing != "grade-top":
        world.run(ctx, STAGE, SCORING)
        key = evaluate.artifact_key(ctx, STAGE, "grade-top")
        made = ctx.store.get_json(key)
        if missing == "enron":
            del made["enron"]
        elif missing == "enron chosen":
            del made["enron"]["systems"]["chosen"]
        elif missing == "mismatch":
            made["enron"]["n"] -= 1
        else:
            made[lineage.FIELD]["inputs"] = dict.fromkeys(made[lineage.FIELD]["inputs"], "old")
        ctx.store.put_json(key, made)
    md, got = _report(ctx)
    assert _enron_check(md) == before and got["m4_enron"] == "strict"
    whole = missing in ("grade-top", "stale")
    assert got["m4_rule"] == ("strict" if whole else "agreed")
    # Two rules at once is said up front.
    assert ("judged by two rules here" in md.split("| Measure |")[0]) != whole
    if not whole:
        assert "The Enron mark uses M4's original strict rule: " in md


def test_a_rerank_without_the_enron_queries_leaves_the_enron_mark_strict(ctx):
    world.run(ctx, STAGE, ("deep", "rerank"))
    key = evaluate.artifact_key(ctx, STAGE, "rerank")
    made = ctx.store.get_json(key)
    del made["enron"]
    ctx.store.put_json(key, made)
    world.run(ctx, STAGE, ("grade-top",))
    graded = _read(ctx, "grade-top")
    assert set(graded["enron"]["systems"]) == {"hybrid", "split"}
    md, got = _report(ctx)
    assert (got["m4_system"], got["m4_enron"]) == ("chosen", "strict")
    assert "the chosen setup wasn't graded for the Enron queries" in md


def test_the_verdict_beside_it_takes_hybrids_agreed_enron_figure_only_there():
    s = _summary(chosen=0.9, hybrid=0.5, fusion=0.6)
    s["m4"] |= {"enron_overall": 0.7, "enron_hybrid": 0.6}
    s["n"]["m4.enron_overall"] = 120
    systems = {
        "hybrid": {"strict": 0.6, "as_fails": {"low": 0.75}},
        "chosen": {"strict": 0.65, "as_fails": {"low": 0.85}},
    }
    s["grade-top"]["enron"] = {"n": 120, "systems": systems}
    assert report.enron_gap(s) is None
    assert report.chosen_marks(s)["m4"]["enron_overall"] == 0.85
    assert report.agreed_marks(s, enron=True)["m4"]["enron_overall"] == 0.75
    # When hybrid is what the verdict judges, its Enron mark is as it always was.
    assert report.agreed_marks(s)["m4"]["enron_overall"] == 0.7
    # Own fusion can still beat the hybrid it stands in for.
    fused = copy.deepcopy(s)
    fused["m4"]["enron_overall"] = 0.8
    assert report.agreed_marks(fused, enron=True)["m4"]["enron_overall"] == 0.8


def test_each_enron_request_is_the_chosen_setups_and_lookups_are_never_sent(ctx):
    world.run(ctx, STAGE, ("deep", "rerank"))
    seen = ctx.client("bedrock-runtime", rerank.REGION).seen
    with lineage.not_a_dependency("stamp-check"):
        p, e = rerank.plan(ctx, STAGE), rerank.plan(ctx, STAGE, enron=True)
    assert {q.split(":")[0] for q in e.runs} == {"enron-a"}
    assert not any(q.startswith("enron") for q in p.runs)
    assert len(e.lookups) == PER_STYLE["stage2a"] and len(e.cases) == N - len(e.lookups)
    assert all(len(c.keys) <= 50 and not c.lookup for c in e.cases)
    assert not any("AB1" in r["query"] for r in seen)
    assert _read(ctx, "rerank")["enron"]["requests"] == len(e.cases)


def test_neither_sets_prompts_depend_on_the_other(ctx, monkeypatch):
    """The personal calls (decoys, word counts and saved-reply keys) are the
    same whether or not the stage has Enron queries, and hold no Enron control."""
    world.run(ctx, STAGE, ("deep", "rerank"))
    with lineage.not_a_dependency("stamp-check"):
        p, e = gradetop.plan(ctx, STAGE), gradetop.plan(ctx, STAGE, enron=True)
        assert p.cases and e.cases
        whole = evaluate.complete_runs

        def personal(ctx, stage):
            queries, runs = whole(ctx, stage)
            return (
                [q for q in queries if evaluate.is_personal(q)],
                {k: r for k, r in runs.items() if evaluate.is_personal(r)},
            )

        monkeypatch.setattr(evaluate, "complete_runs", personal)
        assert gradetop.plan(ctx, STAGE).cases == p.cases
    assert {c.decoy.split(":")[0] for c in p.cases if c.decoy} <= {"jmap"}
    assert {c.decoy.split(":")[0] for c in e.cases if c.decoy} <= {"enron-a"}


def test_the_prices_split_personal_from_enron_and_saved_from_to_ask(ctx, capsys):
    world.run(ctx, STAGE, ("deep",))
    capsys.readouterr()
    cost = rerank.rerank_price(ctx, STAGE)
    sent = N - PER_STYLE["stage2a"]
    out = capsys.readouterr().out
    assert f"Enron queries (public mail), up to 50 candidates each: {sent} (0 already saved" in out
    assert f"(personal ${(cost['units'] - sent) * 0.002:.2f}, Enron ${sent * 0.002:.2f})" in out
    world.run(ctx, STAGE, ("rerank",))
    capsys.readouterr()
    assert rerank.rerank_price(ctx, STAGE)["to_ask"] == 0
    assert f"{sent} ({sent} already saved, 0 to ask)" in capsys.readouterr().out
    first = gradetop.grade_top_price(ctx, STAGE)
    out = capsys.readouterr().out
    line = next(x for x in out.splitlines() if "for the Enron queries, every system" in x)
    assert "(0 already saved, " in line and first["to_ask"] == first["calls"]
    world.run(ctx, STAGE, ("grade-top",))
    capsys.readouterr()
    assert gradetop.grade_top_price(ctx, STAGE)["to_ask"] == 0
    line = next(x for x in capsys.readouterr().out.splitlines() if "for the Enron queries" in x)
    assert ", 0 to ask, about $0.00)" in line


def test_a_rerun_asks_for_and_searches_nothing_again(ctx, monkeypatch):
    world.run(ctx, STAGE, SCORING)
    before = {n: _read(ctx, n) for n in SCORING}
    monkeypatch.setattr(evaluate, "Searcher", lambda ctx: pytest.fail("searched again"))
    monkeypatch.setattr(rerank, "ask", lambda *a: pytest.fail("sent again"))
    seen = _prompts(ctx, lambda ids, n: pytest.fail("asked again"))
    world.run(ctx, STAGE, SCORING)
    assert not seen and {n: _read(ctx, n) for n in SCORING} == before


def test_the_caps_cover_personal_and_enron_together_before_anything_is_sent(ctx):
    world.run(ctx, STAGE, ("deep",))
    with lineage.not_a_dependency("stamp-check"):
        personal = rerank.estimate(ctx, STAGE, rerank.plan(ctx, STAGE).cases)["usd"]
    seen = ctx.client("bedrock-runtime", rerank.REGION).seen
    cfg = ctx.cfg
    ctx.cfg = dataclasses.replace(cfg, rerank_cap_usd=personal)  # enough for those alone
    with pytest.raises(BudgetExceeded, match=r"nothing was sent.*RERANK_CAP_USD="):
        rerank.rerank(ctx, STAGE)
    assert not seen
    ctx.cfg = cfg
    ctx.store.put_json(rerank.ledger_key(ctx, STAGE), {"requests": 500, "units": 500, "usd": 1.0})
    with pytest.raises(BudgetExceeded, match=r"passes its \$1.00 cap"):
        rerank.rerank(ctx, STAGE)
    assert not seen
    ctx.cfg = dataclasses.replace(cfg, rerank_cap_usd=2.0)
    rerank.rerank(ctx, STAGE)
    assert seen
    spent = {"calls": 1, "input_tokens": 1, "output_tokens": 1, "usd": ctx.cfg.llm_cap_usd}
    ctx.store.put_json(f"{paths.llm_prefix('real', STAGE)}.json", spent)
    with pytest.raises(BudgetExceeded, match="nothing was asked"):
        gradetop.grade_top(ctx, STAGE)


def test_enron_mail_needs_the_owners_agreement_all_the_same(ctx, monkeypatch):
    world.run(ctx, STAGE, ("deep",))
    monkeypatch.delenv(rerank.CONSENT)
    with pytest.raises(rerank.ConfigError, match="nothing was sent"):
        rerank.rerank(ctx, STAGE)
    assert not ctx.client("bedrock-runtime", rerank.REGION).seen


def test_the_owners_check_shows_personal_results_only(ctx, monkeypatch):
    world.run(ctx, STAGE, SCORING)
    shown = []
    monkeypatch.setattr(gradetop, "_ask", lambda case, *a: shown.append(case.qid) or "full")
    gradetop.grade_top_check(ctx, STAGE)
    assert shown and not any(q.startswith("enron") for q in shown)


def test_deep_searches_the_enron_queries_into_the_same_saved_lists(ctx):
    world.run(ctx, STAGE, ("deep",))
    saved = ctx.store.get_json(evaluate.artifact_key(ctx, STAGE, "deep-runs"))
    assert sum(r["set"] == "enron-a" for r in saved.values()) == N
    e = _read(ctx, "deep")["enron"]
    assert set(e["systems"]) == set(deepen.ENRON_SYSTEMS)
    assert e["found"]["any list"]["100"] == 1.0  # the world has under 100 emails
