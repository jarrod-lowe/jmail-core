"""The merge step: M4's saved top-10 lists re-scored under other ways of
combining text and vector search. No search, no embedding, no model call.

Three kinds of candidate (SEARCH-SPIKE-STATUS.md, "Proposed next step"):

- merge: weighted reciprocal rank fusion of the text and vector lists;
- route: the query's text alone decides which one list to return;
- split: a code, address or quoted phrase goes to hybrid, any other query to the
  merge. Added after seeing the first two on the real lists.

The lists hold 10 results each, so a merge can only return what text or vector
already found: `ceilings` gives the most any merge of them could score.

Everything saved or printed is an aggregate: no query, key or reply.
"""

from __future__ import annotations

import random
import re
from collections import Counter, defaultdict
from collections.abc import Callable, Mapping
from typing import Any

from . import chain, evaluate
from .config import ConfigError
from .leakage import STOPWORDS, words
from .llm import parse_json_reply
from .metrics import mean, paired_bootstrap_diff, proportion_ci
from .report import M4_MARKS, merge_lines

# With 10-long lists and k = 60, the ranks barely count: any vector weight above
# 70/131 (0.53) puts all ten vector results above every text-only one. Smaller
# ks let each list's top results through, so k is swept as well as the weight.
WEIGHTS = (0.3, 0.4, 0.5, 0.6, 0.7, 0.8)  # the vector list's share
KS = (1, 10, 60)
SPLITS = 50  # random halvings for the held-out figures


def wrrf(text: list[str], vector: list[str], weight: float, k: int, n: int = 10) -> list[str]:
    """Weighted reciprocal rank fusion: weight / (k + rank) for the vector list
    plus (1 - weight) / (k + rank) for the text list. Ties go to vector."""
    score: dict[str, float] = defaultdict(float)
    for ranked, w in ((vector, weight), (text, 1 - weight)):
        for i, key in enumerate(ranked, 1):
            score[key] += w / (k + i)
    return sorted(score, key=lambda key: -score[key])[:n]  # stable: vector's keys come first


# --- the router: decides from the query's text, never from its style label ---

# An address, a quoted phrase, a token mixing letters and digits, digits joined
# by - / . or a number of five or more digits (so a year is not one).
_LOOKUP = re.compile(
    r"@|\"|“|\b(?=\w*\d)(?=\w*[^\W\d_])\w+\b|\d[-/.]\d|\b\d{5,}\b",
)
_QUESTION = re.compile(
    r"^\s*(who|what|when|where|which|why|how|is|are|was|were|do|does|did|can|could|has|have)\b"
    r"|\?\s*$",
    re.I,
)


def is_lookup(q: str) -> bool:
    """Whether the query holds a code, an address or a quoted phrase."""
    return bool(_LOOKUP.search(q))


def _natural(test: Callable[[str], bool]) -> Callable[[str], bool]:
    return lambda q: not is_lookup(q) and test(q)


def _stopwords(q: str) -> int:
    return sum(w in STOPWORDS for w in words(q))


# Each says whether a query reads as natural language (so goes to vector).
ROUTERS: dict[str, Callable[[str], bool]] = {
    "question": _natural(lambda q: bool(_QUESTION.search(q))),
    "stop1": _natural(lambda q: _stopwords(q) >= 1),
    "stop2": _natural(lambda q: _stopwords(q) >= 2),
    "words6": _natural(lambda q: len(words(q)) >= 6),
}

Ranker = Callable[[Mapping[str, Any], str], list[str]]


def _merge(weight: float, k: int) -> Ranker:
    return lambda r, _q: wrrf(r["text"], r["vector"], weight, k)


def _route(router: str, lookup: str) -> Ranker:
    return lambda r, q: r["vector"] if ROUTERS[router](q) else r[lookup]


def _split(weight: float, k: int) -> Ranker:
    merged = _merge(weight, k)
    return lambda r, q: r["hybrid"] if is_lookup(q) else merged(r, q)


def _mode(mode: str) -> Ranker:
    return lambda r, _q: r[mode]


CANDIDATES: dict[str, Ranker] = {
    **{m: _mode(m) for m in evaluate.MODES},
    **{f"merge-k{k}-w{w}": _merge(w, k) for k in KS for w in WEIGHTS},
    **{f"route-{r}-{side}": _route(r, side) for r in ROUTERS for side in ("hybrid", "text")},
    **{f"split-k1-w{w}": _split(w, 1) for w in (0.5, 0.6, 0.7, 0.8)},
}


def choices(candidates: Mapping[str, Ranker]) -> tuple[str, ...]:
    """The ways of combining, without the single modes they are compared with."""
    return tuple(c for c in candidates if c not in evaluate.MODES)


def _kind(name: str) -> str:
    return "mode" if name in evaluate.MODES else name.split("-")[0]


# --- scoring ---

# candidate -> style -> query id -> success@10
Table = dict[str, dict[str, dict[str, int]]]


def score_table(
    runs: dict[str, Any], texts: dict[str, str], candidates: Mapping[str, Ranker] = CANDIDATES
) -> Table:
    out: Table = {}
    for name, ranker in candidates.items():
        by_style: dict[str, dict[str, int]] = defaultdict(dict)
        for qid, r in runs.items():
            by_style[r["style"]][qid] = evaluate._hit(ranker(r, texts[qid]), set(r["hits"]))
        out[name] = dict(by_style)
    return out


def _fitness(styles: dict[str, float]) -> tuple[float, float]:
    """The choice between candidates: the least total shortfall from the M4
    marks, then the best mean over the styles."""
    short = sum(max(0.0, M4_MARKS[s] - v) for s, v in styles.items() if s in M4_MARKS)
    return (-round(short, 9), round(mean(list(styles.values())), 9))


def held_out(table: Table, seed: int) -> dict[str, Any]:
    """What choosing the best candidate is worth on queries that didn't choose
    it: halve each style at random, choose on one half, score on the other,
    both ways round, SPLITS times. The best of many candidates on the queries
    that picked it flatters itself; this doesn't."""
    rng = random.Random(seed)
    names = tuple(c for c in table if c not in evaluate.MODES)
    by_style = {s: sorted(q) for s, q in sorted(table[names[0]].items())}
    chosen: Counter[str] = Counter()
    scores: dict[str, list[float]] = defaultdict(list)
    for _ in range(SPLITS):
        halves: tuple[dict[str, list[str]], ...] = ({}, {})
        for style, qids in by_style.items():
            if len(qids) < 2:
                continue
            order = rng.sample(qids, len(qids))
            halves[0][style], halves[1][style] = order[::2], order[1::2]
        if not halves[0]:
            break
        for fit, test in (halves, halves[::-1]):

            def rates(name: str, half: dict[str, list[str]]) -> dict[str, float]:
                return {s: mean([table[name][s][q] for q in qs]) for s, qs in half.items()}

            best = max(names, key=lambda name: _fitness(rates(name, fit)))
            chosen[best] += 1
            for style, v in rates(best, test).items():
                scores[style].append(v)
    styles = {s: mean(v) for s, v in scores.items()}
    return {
        "styles": styles,
        "overall": mean(list(styles.values())) if styles else None,
        "chosen": dict(chosen.most_common()),
    }


def score(
    runs: dict[str, Any],
    texts: dict[str, str],
    judged: dict[tuple[str, str], bool],
    seed: int = 0,
    using: Mapping[str, Ranker] = CANDIDATES,
) -> dict[str, Any]:
    """Every candidate's success@10 by style. `judged` holds the judge step's
    verdicts on (query id, top result): a miss whose top result was judged just
    as good counts in the adjusted figures; one never judged makes them a range."""
    runs = {k: r for k, r in runs.items() if r["set"] == "jmap"}
    table = score_table(runs, texts, using)
    styles = list(dict.fromkeys(r["style"] for r in runs.values()))
    candidates: dict[str, Any] = {}
    for name, ranker in using.items():
        per: dict[str, Any] = {}
        for style in styles:
            hits = table[name][style]
            good = unjudged = 0
            for qid, hit in hits.items():
                ranked = ranker(runs[qid], texts[qid])
                if hit or not ranked:
                    continue
                verdict = judged.get((qid, ranked[0]))
                good += verdict is True
                unjudged += verdict is None
            n = len(hits)
            rate = sum(hits.values()) / n
            per[style] = {
                "success10": rate,
                "ci": proportion_ci(rate, n),
                "adjusted_low": rate + good / n,
                "adjusted_high": rate + (good + unjudged) / n,
                "unjudged": unjudged,
                "n": n,
            }
        rates = {s: d["success10"] for s, d in per.items()}
        out = {
            "kind": _kind(name),
            "styles": per,
            "overall": mean(list(rates.values())) if rates else None,
            "meets": [s for s, v in rates.items() if s in M4_MARKS and v >= M4_MARKS[s]],
        }
        if out["kind"] == "route":
            natural = ROUTERS[name.split("-")[1]]
            out["to_vector"] = {
                s: mean([float(natural(texts[q])) for q in table[name][s]]) for s in styles
            }
        candidates[name] = out

    def ceiling(modes: tuple[str, ...]) -> dict[str, float]:
        return {
            s: mean([max(table[m][s][q] for m in modes) for q in table[modes[0]][s]])
            for s in styles
        }

    best = None
    if runs:
        best = max(
            choices(using),
            key=lambda c: _fitness({s: candidates[c]["styles"][s]["success10"] for s in styles}),
        )
    return {
        "n": len(runs),
        "candidates": candidates,
        "ceilings": {
            "text+vector": ceiling(("text", "vector")),
            "any list": ceiling(evaluate.MODES),
        },
        "best": best,
        "best_minus_hybrid": {
            s: paired_bootstrap_diff(
                list(table[best][s].values()), list(table["hybrid"][s].values())
            )
            for s in styles
        }
        if best
        else {},
        "held_out": held_out(table, seed),
    }


# --- the step ---


def saved_judgements(
    ctx: Any, stage: str, runs: dict[str, Any], texts: dict[str, str]
) -> dict[tuple[str, str], bool]:
    """The judge step's saved replies on each mode's misses, by (query id, top
    result). Read from the reply cache only: nothing is asked of the model."""
    replies = evaluate.saved_replies(ctx, stage)
    out: dict[tuple[str, str], bool] = {}
    for qid, mode, target, top in evaluate.ambiguity_cases(runs):
        reply = replies(evaluate.ambiguity_key(stage, mode, qid, texts[qid], target, top))
        if reply is None:
            continue
        try:
            good = bool(parse_json_reply(reply).get("just_as_good"))
        except ValueError:
            good = False  # as the judge step counts it
        # Two modes with the same top result were asked separately: either will do.
        out[(qid, top)] = out.get((qid, top), False) or good
    return out


def merge(ctx: Any, stage: str) -> None:
    """Always remade: it is free, and a stale one is only ever replaced."""
    if ctx.mode(stage) != "real":
        raise ConfigError(f"{stage} merge needs real vectors: synthetic ones find nothing to merge")
    chain.check("re-scoring M4's lists")
    with evaluate.producing(ctx, stage, "merge", ctx.cfg.llm) as made:
        queries, runs = evaluate.complete_runs(ctx, stage)
        texts = {evaluate.query_id(q): q["query"] for q in queries}
        judged = saved_judgements(ctx, stage, runs, texts)
        out = score(runs, texts, judged, seed=ctx.cfg.seed)
        made.save(out)
    print("\n".join(merge_lines(out)))
