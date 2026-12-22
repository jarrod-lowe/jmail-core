"""The corpus-wide steps stay near-linear (a few seconds in all).

Each is timed (CPU time) on the generated corpus at 1/8 and 1/4 of the
personal corpus's size: doubling the corpus must at most about double the
time (a quadratic step quadruples it), and the larger run must fit a budget
far below what the quadratic code took (the old M3 phrase search took 150 s
at 1/8 and 360 s at 1/4; the old MinHash, 14 s at 1/4).
"""

import time
from types import SimpleNamespace

import pytest

from searchspike import evaluate, sampling
from searchspike.metadata import indexed_view
from tests import synthcorpus

pytestmark = pytest.mark.perf  # in `make test`; `pytest -m "not perf"` skips it

SCALES = (1 / 8, 1 / 4)
MAX_RATIO = 3.2  # linear is 2, quadratic 4; room for noise and set-up


@pytest.fixture(scope="module")
def corpora():
    return {s: [indexed_view(r) for r in synthcorpus.corpus(s)] for s in SCALES}


def cpu(fn) -> float:
    t0 = time.process_time()
    fn()
    return time.process_time() - t0


def check_scaling(times: dict[float, float], budget_s: float, what: str) -> None:
    small, large = (times[s] for s in SCALES)
    assert large <= budget_s, f"{what}: {large:.1f} s at 1/4 scale, over {budget_s} s"
    assert large <= MAX_RATIO * max(small, 0.05), (
        f"{what}: {small:.2f} s at 1/8 scale, {large:.2f} s at 1/4: worse than linear"
    )


def test_m3_cases_are_near_linear(corpora, monkeypatch):
    # The MinHash clusters are timed on their own below.
    monkeypatch.setattr(evaluate, "near_duplicate_clusters", lambda jmap: {})
    times = {}
    for s, recs in corpora.items():
        times[s] = sum(
            cpu(
                lambda seed=seed, recs=recs: evaluate.m3_cases(
                    SimpleNamespace(cfg=SimpleNamespace(seed=seed)),
                    recs,
                    dict(evaluate.M3_WANT),
                    set(),
                    seed_offset=3,
                )
            )
            for seed in (1, 2)
        )
    check_scaling(times, budget_s=8, what="m3_cases (two seeds)")


def test_near_duplicate_clusters_are_near_linear(corpora):
    times = {
        s: cpu(
            lambda recs=recs: sampling.near_duplicate_clusters(
                [r for r in recs if r["set"] == "jmap"]
            )
        )
        for s, recs in corpora.items()
    }
    check_scaling(times, budget_s=8, what="near_duplicate_clusters")


def test_stratified_samples_count_each_body_once(corpora):
    """Query generation samples the whole corpus for every style and batch."""
    jmap = [r for r in corpora[SCALES[1]] if r["set"] == "jmap"]
    sampling.word_count.cache_clear()
    first = cpu(lambda: sampling.stratified_sample(jmap, 200, seed=0))
    later = cpu(lambda: [sampling.stratified_sample(jmap, 200, seed=s) for s in range(1, 11)])
    assert later <= max(first, 0.05) * 2, f"first {first:.2f} s, ten more {later:.2f} s"
