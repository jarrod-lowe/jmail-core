import json
import re

import pytest
from hypothesis import given
from hypothesis import strategies as st

from searchspike.judge import grade_pool, pool_results, topic_ndcg
from searchspike.metrics import dcg, ndcg_at_k


def test_pool_dedupes_and_collapses_identical_bodies():
    runs = {"hybrid": ["a", "b", "c"], "text": ["b", "d"], "vector": ["e"]}
    bodies = {"a": "x", "b": "y", "c": "x", "d": "z", "e": "w"}
    pool = pool_results(runs, bodies, k=10)
    assert pool == ["a", "b", "d", "e"]  # c collapses into a


class FakeLlm:
    def __init__(self, grade_for):
        self.grade_for = grade_for
        self.calls = 0

    def complete(self, prompt, cache_key):
        self.calls += 1
        ids = re.findall(r"<result id=\"(\w+)\">", prompt)
        return json.dumps({"grades": {i: self.grade_for(i, self.calls) for i in ids}})


def test_each_result_graded_twice_in_batches_of_five():
    pool = [f"r{i}" for i in range(12)]
    docs = {k: {"subject": k, "body": "text"} for k in pool}
    llm = FakeLlm(lambda i, n: 2)
    grades, disagree = grade_pool(llm, "topic", pool, docs, seed=1)
    assert set(grades) == set(pool)
    assert all(g == 2 for g in grades.values())
    assert llm.calls == 2 * 3  # 12 results, 5 a call, twice
    assert disagree == 0


def test_grades_averaged_and_disagreement_reported():
    pool = ["a", "b", "c", "d", "e"]
    docs = {k: {"subject": k, "body": ""} for k in pool}
    llm = FakeLlm(lambda i, n: 0 if n == 1 else 2)
    grades, disagree = grade_pool(llm, "topic", pool, docs, seed=1)
    assert all(g == 1 for g in grades.values())
    assert disagree == 1.0


def test_existing_grades_reused():
    pool = ["a", "b"]
    docs = {k: {"subject": k, "body": ""} for k in pool}
    llm = FakeLlm(lambda i, n: 1)
    grades, _ = grade_pool(llm, "topic", pool, docs, seed=1, known={"a": 2.0, "b": 0.5})
    assert grades == {"a": 2.0, "b": 0.5}
    assert llm.calls == 0


# --- scoring rankings against the pool: nDCG stays in [0, 1] ---


def _ndcg_old_way(runs, bodies, grades):
    """The scoring that used to run in evaluate.judge, kept to pin the bug."""
    body_to_grade = {bodies.get(k, k): g for k, g in grades.items()}
    pool_grades = list(grades.values())
    out = {}
    for mode, ranked in runs.items():
        g = [grades.get(k, body_to_grade.get(bodies.get(k, k), 0)) for k in ranked]
        out[mode] = ndcg_at_k(g, pool_grades, 10)
    return out


def test_identical_bodies_count_once():
    runs = {"hybrid": ["a", "b", "c"], "text": [], "vector": []}
    bodies = {"a": "same", "b": "same", "c": "same"}
    pool = pool_results(runs, bodies)
    assert pool == ["a"]
    grades = {"a": 2.0}
    assert _ndcg_old_way(runs, bodies, grades)["hybrid"] > 2  # the bug: about 2.13
    # Later copies of a body already ranked are non-relevant, not dropped.
    assert topic_ndcg(runs, bodies, pool, grades)["hybrid"] == pytest.approx(1.0)
    runs2 = {"hybrid": ["b", "a", "d"], "text": ["d"], "vector": []}
    bodies2 = {"a": "same", "b": "same", "d": "other"}
    pool2 = pool_results(runs2, bodies2)
    grades2 = {"b": 1.0, "d": 2.0}
    got = topic_ndcg(runs2, bodies2, pool2, grades2)["hybrid"]
    # [1, 0 (copy of b), 2] against ideal [2, 1]
    assert got == pytest.approx(dcg([1, 0, 2]) / dcg([2, 1]))


def test_ideal_uses_this_pool_only():
    # Grades carried over from an earlier stage for results no mode returned now
    # mustn't raise the ideal.
    runs = {"hybrid": ["a"], "text": ["a"], "vector": ["a"]}
    bodies = {"a": "x"}
    pool = pool_results(runs, bodies)
    got = topic_ndcg(runs, bodies, pool, {"a": 2.0, "old": 2.0})
    assert got == {"hybrid": 1.0, "text": 1.0, "vector": 1.0}


keys = st.sampled_from([f"k{i}" for i in range(15)])
rankings = st.lists(keys, max_size=12, unique=True)


@given(
    runs=st.fixed_dictionaries({"hybrid": rankings, "text": rankings, "vector": rankings}),
    body_of=st.dictionaries(keys, st.sampled_from(["b0", "b1", "b2", "b3", ""]), max_size=15),
    grade_of=st.dictionaries(keys, st.sampled_from([0.0, 0.5, 1.0, 1.5, 2.0]), max_size=15),
    stale=st.dictionaries(st.text(min_size=1, max_size=3), st.sampled_from([0.0, 1.0, 2.0])),
)
def test_topic_ndcg_is_always_between_0_and_1(runs, body_of, grade_of, stale):
    pool = pool_results(runs, body_of)
    grades = {**stale, **{k: grade_of.get(k, 0.0) for k in pool}}
    for mode, v in topic_ndcg(runs, body_of, pool, grades).items():
        assert 0.0 <= v <= 1.0 + 1e-9, (mode, v)


@given(
    ranked=st.lists(st.sampled_from([0.0, 0.5, 1.0, 1.5, 2.0]), max_size=12),
)
def test_ndcg_of_a_ranking_against_itself_is_at_most_1(ranked):
    assert 0.0 <= ndcg_at_k(ranked, ranked, 10) <= 1.0 + 1e-9
