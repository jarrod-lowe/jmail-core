"""Stratified target sampling and MinHash near-duplicate clusters (plan, M4)."""

from __future__ import annotations

import random
import re
from collections import defaultdict
from datetime import UTC, datetime
from functools import lru_cache
from typing import Any

from datasketch import MinHash, MinHashLSH

from .testsets import is_test_record

MIN_WORDS = 5


@lru_cache(maxsize=1 << 17)
def word_count(text: str) -> int:
    """Cached: each query-generation batch samples the whole corpus again
    (three counts a message a call), and the bodies don't change."""
    return len(re.findall(r"\w+", text or ""))


def stratum(rec: dict[str, Any], terciles: tuple[int, int]) -> tuple[str, ...]:
    year = str(datetime.fromtimestamp(rec["date"], UTC).year) if rec.get("date") else "unknown"
    n = word_count(rec.get("body", ""))
    length = "short" if n <= terciles[0] else "medium" if n <= terciles[1] else "long"
    return (
        year,
        "automated" if rec.get("bulk") else "person",
        length,
        rec.get("lang") or "und",
        "att" if rec.get("has_attachment") else "noatt",
        # Enron targets are spread across mailboxes too (plan, M4 stage 2).
        *((rec["mailbox"],) if rec.get("mailbox") else ()),
    )


def length_terciles(recs: list[dict[str, Any]]) -> tuple[int, int]:
    counts = sorted(word_count(r.get("body", "")) for r in recs)
    if not counts:
        return 0, 0
    return counts[len(counts) // 3], counts[2 * len(counts) // 3]


def stratified_sample(
    recs: list[dict[str, Any]],
    n: int,
    seed: int,
    minimum: int = 2,
    exclude: set[str] | None = None,
) -> list[dict[str, Any]]:
    """Take `minimum` from every stratum (smallest first), then fill at random."""
    exclude = exclude or set()
    pool = [
        r
        for r in recs
        if r["key"] not in exclude
        and not is_test_record(r)
        and word_count(r.get("body", "")) >= MIN_WORDS
    ]
    rng = random.Random(seed)
    terciles = length_terciles(pool)
    groups: dict[tuple[str, ...], list[dict[str, Any]]] = defaultdict(list)
    for r in sorted(pool, key=lambda r: r["key"]):
        groups[stratum(r, terciles)].append(r)
    strata = sorted(groups, key=lambda s: (len(groups[s]), rng.random()))
    chosen: dict[str, dict[str, Any]] = {}
    for s in strata:
        members = groups[s][:]
        rng.shuffle(members)
        for r in members[:minimum]:
            if len(chosen) < n:
                chosen[r["key"]] = r
    rest = [r for r in sorted(pool, key=lambda r: r["key"]) if r["key"] not in chosen]
    rng.shuffle(rest)
    for r in rest:
        if len(chosen) >= n:
            break
        chosen[r["key"]] = r
    return list(chosen.values())


def _shingles(text: str, n: int = 5) -> set[str]:
    words = re.findall(r"\w+", (text or "").lower())
    if len(words) < n:
        return {" ".join(words)}
    return {" ".join(words[i : i + n]) for i in range(len(words) - n + 1)}


def near_duplicate_clusters(
    recs: list[dict[str, Any]], threshold: float = 0.8, num_perm: int = 128
) -> dict[str, set[str]]:
    lsh = MinHashLSH(threshold=threshold, num_perm=num_perm)
    hashes: dict[str, MinHash] = {}
    for r in recs:
        m = MinHash(num_perm=num_perm, seed=1)
        # One batch per message: the same hash values as an update per
        # shingle (tests/test_perf.py), about thirty times faster.
        m.update_batch([sh.encode() for sh in _shingles(r.get("body", ""))])
        hashes[r["key"]] = m
        lsh.insert(r["key"], m)
    parent = {k: k for k in hashes}

    def find(k: str) -> str:
        while parent[k] != k:
            parent[k] = parent[parent[k]]
            k = parent[k]
        return k

    for key, m in hashes.items():
        for other in lsh.query(m):
            if other != key and m.jaccard(hashes[other]) >= threshold:
                parent[find(other)] = find(key)
    members: dict[str, set[str]] = defaultdict(set)
    for k in hashes:
        members[find(k)].add(k)
    return {k: members[find(k)] for k in hashes}
