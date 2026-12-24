"""The deep step: M4's personal queries searched again for longer lists.

M4 keeps ten results a list, so no merge of its lists can find an answer
ranked eleventh. This fetches DEPTH from each of text, vector and hybrid, and
reports how deep the right answers sit and what merging longer lists scores.

It calls S3 Vectors (three searches a query) and Titan (one short embedding a
query): cents in all, and no Claude call. Each query's lists are saved as they
come, so a rerun only searches what is missing and always re-scores. Per-query
lists stay in the spike bucket; results and output are aggregates only.
"""

from __future__ import annotations

from collections.abc import Mapping
from typing import Any

from . import chain, evaluate, lineage, rescore
from .config import ConfigError
from .metrics import mean
from .report import deep_lines
from .testsets import is_test_key

DEPTH = 100  # results fetched per list
DEPTHS = (10, 20, 50, 100)  # depths reported, all cut from the same lists
KS = (1, 10, 60)
WEIGHTS = (0.5, 0.6, 0.7, 0.8)  # the vector list's share
SAVE_EVERY = 25


def _cut(mode: str) -> rescore.Ranker:
    return lambda r, _q: r[mode][:10]


def _split(depth: int, k: int, weight: float) -> rescore.Ranker:
    def ranked(r: Mapping[str, Any], q: str) -> list[str]:
        if rescore.is_lookup(q):
            return r["hybrid"][:10]
        return rescore.wrrf(r["text"][:depth], r["vector"][:depth], weight, k)

    return ranked


CANDIDATES: dict[str, rescore.Ranker] = {
    **{m: _cut(m) for m in evaluate.MODES},
    **{f"split-d{d}-k{k}-w{w}": _split(d, k, w) for d in DEPTHS for k in KS for w in WEIGHTS},
}


def search_deep(ctx: Any, stage: str, queries: list[dict[str, Any]]) -> dict[str, Any]:
    """Each personal query's lists, by query id: the saved ones, and the rest searched."""
    key = evaluate.artifact_key(ctx, stage, "deep-runs")
    cache = ctx.store.get_json(key) if ctx.store.exists(key) else {}
    todo = [q for q in queries if evaluate.run_id(q) not in cache]
    search = evaluate.Searcher(ctx) if todo else None

    def save() -> None:
        ctx.store.put_json(key, cache)
        ctx.progress.update(f"deep-{stage}", done=len(cache), total=len(queries))

    try:
        for i, q in enumerate(todo, 1):
            chain.check(f"deep query {i} of {len(todo)}")
            flt = evaluate.to_filter(q.get("filters") or {}) if q["style"] == "filters" else None
            run: dict[str, Any] = {k: q[k] for k in ("style", "set", "hits", "target")}
            for mode in evaluate.MODES:
                got = search.run(mode, q["query"], flt=flt, top_k=DEPTH)
                # M6's and M7's own records may be in the index by now; M4 ran before them.
                run[mode] = [k for k in got["keys"] if not is_test_key(k)]
            cache[evaluate.run_id(q)] = run
            if i % SAVE_EVERY == 0:
                save()
    except chain.Deadline:
        save()  # the next build carries on from here
        raise
    if todo:
        save()
    return {evaluate.query_id(q): cache[evaluate.run_id(q)] for q in queries}


def saved_runs(ctx: Any, stage: str, queries: list[dict[str, Any]]) -> dict[str, Any]:
    """These queries' saved lists, by query id, for another step to read. Inside
    `producing`, lists the deep step hasn't finished are refused."""
    key = evaluate.artifact_key(ctx, stage, "deep-runs")
    cache = ctx.store.get_json(key) if ctx.store.exists(key) else {}
    missing = sum(evaluate.run_id(q) not in cache for q in queries)
    if missing:
        raise evaluate.Incomplete(
            f"{stage}: {key} has no lists for {missing} of {len(queries)} queries. Run deep "
            "first: " + lineage.step_command(stage, "deep", ctx.cfg.llm, ctx.mode(stage))
        )
    return {evaluate.query_id(q): cache[evaluate.run_id(q)] for q in queries}


def found_by_depth(runs: dict[str, Any]) -> dict[str, dict[str, dict[str, float]]]:
    """list -> depth -> style -> how often a right answer is in its first `depth`."""
    lists = {
        **{m: (m,) for m in ("text", "vector", "hybrid")},
        "text or vector": ("text", "vector"),
        "any list": evaluate.MODES,
    }
    out: dict[str, dict[str, dict[str, float]]] = {}
    for name, modes in lists.items():
        out[name] = {}
        for depth in DEPTHS:
            by_style: dict[str, list[int]] = {}
            for r in runs.values():
                hit = max(evaluate._hit(r[m], set(r["hits"]), depth) for m in modes)
                by_style.setdefault(r["style"], []).append(hit)
            out[name][str(depth)] = {s: mean(v) for s, v in by_style.items()}
    return out


def deep(ctx: Any, stage: str) -> None:
    if ctx.mode(stage) != "real":
        raise ConfigError(f"{stage} deep needs real vectors: synthetic ones rank nothing")
    with evaluate.producing(ctx, stage, "deep", ctx.cfg.llm) as made:
        queries, m4 = evaluate.complete_runs(ctx, stage)
        queries = [q for q in queries if q["set"] == "jmap"]
        m4 = {k: r for k, r in m4.items() if r["set"] == "jmap"}
        texts = {evaluate.query_id(q): q["query"] for q in queries}
        runs = search_deep(ctx, stage, queries)
        judged = rescore.saved_judgements(ctx, stage, m4, texts)
        out = rescore.score(runs, texts, judged, seed=ctx.cfg.seed, using=CANDIDATES)
        del out["ceilings"]  # `found` has them, by depth
        out |= {
            "depth": DEPTH,
            "found": found_by_depth(runs),
            "same_top10": {
                m: mean([float(runs[q][m][:10] == m4[q][m]) for q in m4]) for m in evaluate.MODES
            },
        }
        made.save(out)
    print("\n".join(deep_lines(out)))
