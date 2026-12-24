"""Retrieval metrics: success@k, MRR, nDCG, P@k, intervals, percentiles."""

from __future__ import annotations

import math
import random
from collections.abc import Sequence


def success_at_k(ranked: Sequence[str], hits: set[str], k: int) -> int:
    return int(any(key in hits for key in ranked[:k]))


def reciprocal_rank(ranked: Sequence[str], hits: set[str]) -> float:
    for i, key in enumerate(ranked, 1):
        if key in hits:
            return 1 / i
    return 0.0


def dcg(grades: Sequence[float]) -> float:
    """Exponential gain (2^g - 1), so a 2 ("what they wanted") outweighs two 1s."""
    return sum((2**g - 1) / math.log2(i + 2) for i, g in enumerate(grades))


def ndcg_at_k(grades: Sequence[float], pool_grades: Sequence[float], k: int) -> float:
    ideal = dcg(sorted(pool_grades, reverse=True)[:k])
    return dcg(list(grades)[:k]) / ideal if ideal > 0 else 0.0


def precision_at_k(grades: Sequence[float], k: int, relevant_at: float = 1) -> float:
    return sum(1 for g in list(grades)[:k] if g >= relevant_at) / k


def mean(values: Sequence[float]) -> float:
    return sum(values) / len(values) if values else 0.0


def proportion_ci(p: float, n: int, z: float = 1.96) -> tuple[float, float]:
    if n <= 0:
        return 0.0, 1.0
    half = z * math.sqrt(p * (1 - p) / n)
    return max(0.0, p - half), min(1.0, p + half)


def wilson_ci(successes: int, n: int, z: float = 1.96) -> tuple[float, float]:
    """Wilson score interval: unlike proportion_ci's normal approximation, it
    holds for small n and keeps a width at 0% and 100%."""
    if n <= 0:
        return 0.0, 1.0
    p = successes / n
    scale = 1 + z * z / n
    mid = (p + z * z / (2 * n)) / scale
    half = z * math.sqrt(p * (1 - p) / n + z * z / (4 * n * n)) / scale
    return max(0.0, mid - half), min(1.0, mid + half)


def bootstrap_ci(
    values: Sequence[float], seed: int = 0, rounds: int = 2000, alpha: float = 0.05
) -> tuple[float, float]:
    if not values:
        return 0.0, 0.0
    rng = random.Random(seed)
    n = len(values)
    stats = sorted(mean([values[rng.randrange(n)] for _ in range(n)]) for _ in range(rounds))
    return stats[int(rounds * alpha / 2)], stats[int(rounds * (1 - alpha / 2)) - 1]


def paired_bootstrap_diff(
    a: Sequence[float], b: Sequence[float], seed: int = 0, rounds: int = 2000
) -> tuple[float, float, float]:
    if len(a) != len(b):
        raise ValueError("paired samples must have the same length")
    diffs = [x - y for x, y in zip(a, b, strict=True)]
    lo, hi = bootstrap_ci(diffs, seed=seed, rounds=rounds)
    return mean(diffs), lo, hi


def percentile(values: Sequence[float], q: float) -> float | None:
    """Nearest rank (plan, M1): the smallest value with at least q% of values at
    or below it, so with 5 or 10 cold probes the p95 is the slowest probe."""
    if not values:
        return None
    xs = sorted(values)
    rank = max(1, math.ceil(q / 100 * len(xs) - 1e-9))
    return xs[rank - 1]


def exact_agreement(a: Sequence[int], b: Sequence[int]) -> float:
    return sum(x == y for x, y in zip(a, b, strict=True)) / len(a) if a else 0.0


def weighted_kappa(a: Sequence[int], b: Sequence[int], levels: int = 3) -> float:
    """Cohen's kappa with linear weights, for 0/1/2 grades."""
    n = len(a)
    if n == 0:
        return 0.0
    obs = [[0.0] * levels for _ in range(levels)]
    for x, y in zip(a, b, strict=True):
        obs[x][y] += 1 / n
    pa = [sum(row) for row in obs]
    pb = [sum(obs[i][j] for i in range(levels)) for j in range(levels)]
    w = [[abs(i - j) / (levels - 1) for j in range(levels)] for i in range(levels)]
    do = sum(w[i][j] * obs[i][j] for i in range(levels) for j in range(levels))
    de = sum(w[i][j] * pa[i] * pb[j] for i in range(levels) for j in range(levels))
    return 1 - do / de if de else 1.0
