"""M7 uses dedicated delete-test records, never the corpus or needles."""

import pytest

from searchspike.deltest import DELTEST_SET, UnsafeDelete, generate_deltest, run_delete_test
from searchspike.groundtruth import GroundTruth
from searchspike.metadata import to_vector_metadata
from searchspike.needles import generate_needles
from searchspike.sampling import stratified_sample


def test_generate_deltest_fresh_per_stage():
    a = generate_deltest("stage1")
    b = generate_deltest("stage2a")
    assert len(a) == 100
    assert all(r["set"] == DELTEST_SET and r["key"].startswith("deltest:stage1:") for r in a)
    tokens_a = {r["unique"] for r in a}
    assert len(tokens_a) == 100
    assert not tokens_a & {r["unique"] for r in b}
    needle_tokens = {n["unique"] for n in generate_needles(seed=20261221)}
    assert not tokens_a & needle_tokens
    assert all(r["unique"] in r["body"] for r in a)


def test_set_is_filterable_metadata():
    md = to_vector_metadata(generate_deltest("stage1")[0])
    assert md["set"] == "deltest"


def test_excluded_from_ground_truth():
    gt = GroundTruth()
    jmap = {"key": "jmap:1", "set": "jmap", "type": "email", "from": "a@x.com", "labels": []}
    recs = [*generate_deltest("stage1")[:3], jmap]
    gt.load(recs)
    assert gt.matching({"type": "email"}) == {"jmap:1"}


def test_excluded_from_ranking_targets():
    recs = generate_deltest("stage1") + [
        {
            "key": f"jmap:{i}",
            "set": "jmap",
            "body": "some words here for a target " * 3,
            "date": 1700000000,
        }
        for i in range(10)
    ]
    sample = stratified_sample(recs, 50, seed=1)
    assert sample and all(not r["key"].startswith("deltest:") for r in sample)


class FakeIndex:
    def __init__(self, corpus_keys):
        self.vectors = {k: f"text {k}" for k in corpus_keys}
        self.calls = []

    def put(self, recs):
        self.calls.append("put")
        for r in recs:
            self.vectors[r["key"]] = r["body"]

    def delete(self, keys):
        self.calls.append("delete")
        for k in keys:
            self.vectors.pop(k, None)

    def get(self, keys):
        return [k for k in keys if k in self.vectors]

    def text_query(self, token):
        return [k for k, body in self.vectors.items() if token in body][:10]


def test_run_delete_test_passes_and_leaves_corpus():
    corpus = [f"jmap:{i}" for i in range(50)] + ["needle:0001"]
    idx = FakeIndex(corpus)
    result = run_delete_test(idx, "stage1")
    assert result["pass"] is True
    assert result["get_remaining"] == 0 and result["query_hits"] == 0
    assert idx.calls[:2] == ["put", "delete"]
    assert sorted(idx.vectors) == sorted(corpus)


def test_run_delete_test_detects_lingering():
    class Sticky(FakeIndex):
        def delete(self, keys):
            self.calls.append("delete")
            for k in keys[1:]:
                self.vectors.pop(k, None)

    result = run_delete_test(Sticky([]), "stage1")
    assert result["pass"] is False and result["get_remaining"] == 1


def test_refuses_to_delete_non_deltest_keys():
    idx = FakeIndex(["jmap:1"])
    with pytest.raises(UnsafeDelete):
        run_delete_test(
            idx, "stage1", records=[{"key": "jmap:1", "set": "jmap", "unique": "x", "body": "x"}]
        )
    assert "jmap:1" in idx.vectors


def test_run_delete_test_fails_if_a_token_query_returns_another_deleted_record():
    """Each token query must return none of the deleted keys, not just not its own."""

    class Crossed(FakeIndex):
        def text_query(self, token):
            return ["deltest:stage1:000"] if token != _token0() else []

    idx = Crossed([])
    result = run_delete_test(idx, "stage1")
    assert result["pass"] is False
    assert result["query_returned_deleted"] == ["deltest:stage1:000"]


def _token0():
    return generate_deltest("stage1")[0]["unique"]


def test_run_delete_test_fails_if_other_records_are_deleted_too():
    class Greedy(FakeIndex):
        def delete(self, keys):
            super().delete([*keys, "jmap:1"])

    idx = Greedy(["jmap:0", "jmap:1"])
    result = run_delete_test(idx, "stage1", controls=["jmap:0", "jmap:1"])
    assert result["pass"] is False
    assert result["controls_lost"] == ["jmap:1"]
    ok = run_delete_test(FakeIndex(["jmap:0", "jmap:1"]), "stage1", controls=["jmap:0", "jmap:1"])
    assert ok["pass"] is True and ok["controls_lost"] == []
