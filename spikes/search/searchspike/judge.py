"""Pooling and blind, shuffled double grading of topic results (plan, M4 part 2)."""

from __future__ import annotations

import hashlib
import random
from pathlib import Path
from typing import Any

from .llm import parse_json_reply

PROMPTS = Path(__file__).resolve().parent.parent / "prompts"


def pool_results(runs: dict[str, list[str]], bodies: dict[str, str], k: int = 10) -> list[str]:
    pool: list[str] = []
    seen_bodies: set[str] = set()
    for ranked in runs.values():
        for key in ranked[:k]:
            if key in pool:
                continue
            digest = hashlib.sha256((bodies.get(key) or key).encode()).hexdigest()
            if digest in seen_bodies:
                continue
            seen_bodies.add(digest)
            pool.append(key)
    return pool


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
