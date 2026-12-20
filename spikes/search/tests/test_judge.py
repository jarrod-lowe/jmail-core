import json
import re

from searchspike.judge import grade_pool, pool_results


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
