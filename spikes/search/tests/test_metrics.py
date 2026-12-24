import math

import pytest

from searchspike.metrics import (
    bootstrap_ci,
    dcg,
    mean,
    ndcg_at_k,
    paired_bootstrap_diff,
    percentile,
    precision_at_k,
    proportion_ci,
    reciprocal_rank,
    success_at_k,
    wilson_ci,
)


def test_success_at_k_counts_any_cluster_member():
    ranked = ["a", "b", "c", "d"]
    assert success_at_k(ranked, {"c"}, 3) == 1
    assert success_at_k(ranked, {"d"}, 3) == 0
    assert success_at_k(ranked, {"x", "b"}, 2) == 1
    assert success_at_k([], {"a"}, 10) == 0


def test_reciprocal_rank():
    assert reciprocal_rank(["a", "b", "c"], {"c"}) == pytest.approx(1 / 3)
    assert reciprocal_rank(["a", "b"], {"z"}) == 0
    assert reciprocal_rank(["a", "b"], {"b", "a"}) == 1


def test_dcg_and_ndcg():
    assert dcg([2, 1, 0]) == pytest.approx(3 + 1 / math.log2(3))
    assert ndcg_at_k([2, 1, 0], [2, 1, 0], 3) == pytest.approx(1)
    assert ndcg_at_k([0, 1, 2], [2, 1, 0], 3) < 1
    assert ndcg_at_k([0, 0], [0, 0], 10) == 0
    # ideal comes from the whole pool, not just this system's list
    assert ndcg_at_k([1], [2, 2, 1], 3) < ndcg_at_k([2], [2, 2, 1], 3)


def test_precision_at_k():
    assert precision_at_k([2, 0, 1, 0, 0], 5) == pytest.approx(0.4)
    assert precision_at_k([2], 5) == pytest.approx(0.2)


def test_proportion_ci_normal_approx():
    lo, hi = proportion_ci(0.85, 300)
    assert hi - 0.85 == pytest.approx(1.96 * math.sqrt(0.85 * 0.15 / 300), rel=1e-6)
    assert lo >= 0 and hi <= 1
    assert proportion_ci(0.5, 0) == (0.0, 1.0)


def test_wilson_ci():
    lo, hi = wilson_ci(23, 50)  # 46%
    assert (lo, hi) == (pytest.approx(0.3297, abs=1e-4), pytest.approx(0.5960, abs=1e-4))
    lo, hi = wilson_ci(10, 10)
    assert hi == pytest.approx(1.0) and lo == pytest.approx(0.7225, abs=1e-4)
    assert wilson_ci(0, 0) == (0.0, 1.0)


def test_bootstrap_is_deterministic_and_brackets_mean():
    vals = [1, 0, 1, 1, 0, 1, 1, 1, 0, 1] * 10
    a = bootstrap_ci(vals, seed=1)
    b = bootstrap_ci(vals, seed=1)
    assert a == b
    assert a[0] <= mean(vals) <= a[1]


def test_paired_diff():
    a = [1] * 50 + [0] * 50
    b = [0] * 50 + [0] * 50
    d, lo, hi = paired_bootstrap_diff(a, b, seed=3)
    assert d == pytest.approx(0.5)
    assert lo > 0.3 and hi < 0.7
    with pytest.raises(ValueError):
        paired_bootstrap_diff([1], [1, 0])


def test_percentile_is_nearest_rank():
    xs = list(range(1, 101))
    assert percentile(xs, 50) == 50
    assert percentile(xs, 95) == 95
    assert percentile([], 50) is None


@pytest.mark.parametrize("n", [5, 10])
def test_cold_p95_of_5_or_10_probes_is_the_slowest(n):
    probes = [0.5] * (n - 1) + [4.0]
    assert percentile(probes, 95) == 4.0


def test_weighted_kappa():
    from searchspike.metrics import exact_agreement, weighted_kappa

    a = [0, 1, 2, 2, 1, 0]
    assert weighted_kappa(a, a) == pytest.approx(1.0)
    assert exact_agreement(a, a) == 1.0
    assert weighted_kappa([0, 0, 2, 2], [2, 2, 0, 0]) < 0
    assert 0 < weighted_kappa([0, 1, 2, 2, 1], [0, 1, 2, 1, 1]) < 1
    assert exact_agreement([0, 1], [0, 2]) == 0.5
