"""M6 uses dedicated label-test records, never the main corpus (plan, M6)."""

import pytest

from searchspike.groundtruth import GroundTruth
from searchspike.labeltest import (
    LABELTEST_SET,
    THREAD_SIZES,
    UnsafeRewrite,
    generate_labeltest,
    run_label_test,
)
from searchspike.metadata import to_vector_metadata
from searchspike.sampling import stratified_sample
from searchspike.testsets import is_test_key, is_test_record


def test_generate_labeltest_threads_per_stage():
    a = generate_labeltest("stage1")
    assert THREAD_SIZES == (1, 10, 100)
    assert len(a) == 111
    assert all(r["set"] == LABELTEST_SET and r["key"].startswith("labeltest:stage1:") for r in a)
    threads = {}
    for r in a:
        threads.setdefault(r["threadId"], []).append(r)
    assert sorted(len(v) for v in threads.values()) == [1, 10, 100]
    b = generate_labeltest("stage2a")
    assert not {r["key"] for r in a} & {r["key"] for r in b}


def test_set_is_filterable_metadata():
    assert to_vector_metadata(generate_labeltest("stage1")[0])["set"] == "labeltest"


@pytest.mark.parametrize(
    "rec,test",
    [
        ({"key": "labeltest:stage1:t1:000", "set": "labeltest"}, True),
        ({"key": "deltest:stage1:000", "set": "deltest"}, True),
        ({"key": "jmap:1", "set": "jmap"}, False),
        ({"key": "needle:0001", "set": "needles"}, False),
    ],
)
def test_test_records_are_recognised(rec, test):
    assert is_test_record(rec) is test
    assert is_test_key(rec["key"]) is test


def test_excluded_from_ground_truth():
    gt = GroundTruth()
    jmap = {"key": "jmap:1", "set": "jmap", "type": "email", "from": "a@x.com", "labels": []}
    gt.load([*generate_labeltest("stage1")[:3], jmap])
    assert gt.matching({"type": "email"}) == {"jmap:1"}


def test_excluded_from_ranking_targets_and_generated_queries():
    recs = generate_labeltest("stage1") + [
        {
            "key": f"jmap:{i}",
            "set": "jmap",
            "body": "some words here for a target " * 3,
            "date": 1700000000,
        }
        for i in range(10)
    ]
    sample = stratified_sample(recs, 50, seed=1)
    assert sample and not any(is_test_record(r) for r in sample)


class FakeIndex:
    def __init__(self, corpus):
        self.v = {k: {"key": k, "data": [0.0], "metadata": {"labels": ["inbox"]}} for k in corpus}
        self.rewritten = []
        self.lag = False

    def put(self, recs):
        for r in recs:
            self.v[r["key"]] = {
                "key": r["key"],
                "data": [0.1],
                "metadata": dict(labels=r["labels"]),
            }

    def get_full(self, keys):
        return [dict(self.v[k], metadata=dict(self.v[k]["metadata"])) for k in keys if k in self.v]

    def rewrite(self, vectors):
        self.rewritten += [x["key"] for x in vectors]
        for x in vectors:
            if not self.lag:
                self.v[x["key"]] = x

    def keys_with_label(self, label, vector, top_k):
        return [k for k, x in self.v.items() if label in x["metadata"]["labels"]][:top_k]

    def labels_by_vector(self, keys):
        return [list(self.v[k]["metadata"]["labels"]) for k in keys if k in self.v]

    def delete(self, keys):
        for k in keys:
            self.v.pop(k, None)


def test_run_label_test_measures_and_leaves_corpus_untouched():
    corpus = [f"jmap:{i}" for i in range(20)]
    idx = FakeIndex(corpus)
    before = {k: dict(idx.v[k]) for k in corpus}
    out = run_label_test(idx, "stage1")
    for size in THREAD_SIZES:
        t = out[f"thread_{size}"]
        assert t["messages"] == size
        assert t["new_label_visible"] == size and t["old_label_visible"] == 0
        assert "get_s" in t and "put_s" in t
    assert out["deleted_after"] is True
    assert all(k.startswith("labeltest:") for k in idx.rewritten)
    assert {k: idx.v[k] for k in corpus} == before
    assert sorted(idx.v) == sorted(corpus)  # label-test records gone afterwards


def test_run_label_test_reports_stale_labels():
    idx = FakeIndex([])
    idx.lag = True
    out = run_label_test(idx, "stage1")
    assert out["thread_10"]["old_label_visible"] == 10
    assert out["thread_10"]["new_label_visible"] == 0
    # Read back by key, the stale labels show too.
    assert out["thread_10"]["vectors_old_label"] == 10
    assert out["thread_10"]["vectors_new_label"] == 0 and not out["thread_10"]["get_exact"]


def test_refuses_to_rewrite_corpus_records():
    idx = FakeIndex(["jmap:1"])
    with pytest.raises(UnsafeRewrite):
        run_label_test(
            idx, "stage1", records=[{"key": "jmap:1", "set": "jmap", "labels": [], "threadId": "x"}]
        )
    assert idx.rewritten == []


def test_run_label_test_compares_the_exact_keys_under_each_label():
    """A stray record carrying the new label, or the old label left on another
    record, is caught even when the count within the thread is right."""

    class Stray(FakeIndex):
        def rewrite(self, vectors):
            super().rewrite(vectors)
            self.v["jmap:0"]["metadata"] = {"labels": [vectors[0]["metadata"]["labels"][0]]}

    out = run_label_test(Stray(["jmap:0"]), "stage1")
    t = out["thread_1"]
    assert t["new_label_visible"] == 1  # the old count looked right
    assert t["new_label_exact"] is False and t["new_label_extra"] == ["jmap:0"]
    clean = run_label_test(FakeIndex([]), "stage1")
    for size in THREAD_SIZES:
        t = clean[f"thread_{size}"]
        assert t["new_label_exact"] is True and t["old_label_keys"] == []
        assert t["new_label_missing"] == [] and t["new_label_extra"] == []
