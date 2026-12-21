"""Pooling and blind, shuffled double grading of topic results (plan, M4 part 2)."""

from __future__ import annotations

import hashlib
import random
from pathlib import Path
from typing import Any

from .llm import parse_json_reply
from .metrics import ndcg_at_k

PROMPTS = Path(__file__).resolve().parent.parent / "prompts"


def body_identity(key: str, bodies: dict[str, str]) -> str:
    """Results with identical bodies are one result for grading and scoring."""
    return hashlib.sha256((bodies.get(key) or key).encode()).hexdigest()


def pool_results(runs: dict[str, list[str]], bodies: dict[str, str], k: int = 10) -> list[str]:
    """Each mode's top k, one representative (the first seen) per identical body."""
    pool: list[str] = []
    seen_bodies: set[str] = set()
    for ranked in runs.values():
        for key in ranked[:k]:
            if key in pool:
                continue
            digest = body_identity(key, bodies)
            if digest in seen_bodies:
                continue
            seen_bodies.add(digest)
            pool.append(key)
    return pool


def topic_ndcg(
    runs: dict[str, list[str]],
    bodies: dict[str, str],
    pool: list[str],
    grades: dict[str, float],
    k: int = 10,
) -> dict[str, float]:
    """nDCG@k per mode, with identical bodies collapsed as in the grading pool.

    The ideal ranking is the pool's representatives, one per body, by grade
    (grades carried over for results outside this pool are ignored). In a
    mode's ranking the first result with a body takes that body's grade; a
    later result with the same body counts as non-relevant (grade 0), keeping
    its position, as it shows the person nothing new. So every ranked body is
    in the pool at most once and nDCG stays within [0, 1].
    """
    by_body = {body_identity(key, bodies): grades.get(key, 0.0) for key in pool}
    ideal = [by_body[body_identity(key, bodies)] for key in pool]
    out = {}
    for mode, ranked in runs.items():
        out[mode] = ndcg_at_k(ranked_grades(ranked, bodies, by_body, k), ideal, k)
    return out


def ranked_grades(
    ranked: list[str], bodies: dict[str, str], by_body: dict[str, float], k: int = 10
) -> list[float]:
    """Grades down one mode's ranking; repeated bodies after the first score 0."""
    seen: set[str] = set()
    out = []
    for key in ranked[:k]:
        ident = body_identity(key, bodies)
        out.append(0.0 if ident in seen else by_body.get(ident, 0.0))
        seen.add(ident)
    return out


def _grade_batch(llm: Any, query: str, batch: list[str], docs: dict[str, Any], tag: str):
    ids = {f"r{i}": key for i, key in enumerate(batch)}
    results = "\n\n".join(
        f'<result id="{rid}">\nSubject: {docs[key].get("subject", "")}\n'
        f"{(docs[key].get('body') or '')[:2000]}\n</result>"
        for rid, key in ids.items()
    )
    prompt = (PROMPTS / "grade.txt").read_text().format(query=query, results=results)
    reply = llm.complete(prompt, cache_key=f"grade:{tag}:{'|'.join(batch)}")
    grades = parse_json_reply(reply).get("grades", {})
    return {ids[rid]: float(g) for rid, g in grades.items() if rid in ids}


def grade_pool(
    llm: Any,
    query: str,
    pool: list[str],
    docs: dict[str, Any],
    seed: int,
    known: dict[str, float] | None = None,
    batch_size: int = 5,
) -> tuple[dict[str, float], float]:
    """Grade every new result twice, in different random batches; average the two.

    Returns the grades and the share of results whose two grades differ by 2.
    """
    known = dict(known or {})
    todo = [k for k in pool if k not in known]
    rng = random.Random(seed)
    rounds: list[dict[str, float]] = [{}, {}]
    tag = hashlib.sha256(query.encode()).hexdigest()[:12]
    for r in range(2):
        order = todo[:]
        rng.shuffle(order)
        for i in range(0, len(order), batch_size):
            batch = order[i : i + batch_size]
            rounds[r].update(_grade_batch(llm, query, batch, docs, f"{tag}:{r}"))
    disagree = 0
    for key in todo:
        a, b = rounds[0].get(key), rounds[1].get(key)
        vals = [v for v in (a, b) if v is not None]
        known[key] = sum(vals) / len(vals) if vals else 0.0
        if a is not None and b is not None and abs(a - b) >= 2:
            disagree += 1
    return known, (disagree / len(todo) if todo else 0.0)
