"""Pure parts of the evaluation glue, run offline."""

import time

import pytest

from searchspike.checkpoint import MemoryStore
from searchspike.config import Config
from searchspike.evaluate import (
    _validate_filters,
    cold_over,
    kmeans,
    limits_ok,
    summarise_m4,
    to_filter,
)
from searchspike.pipeline import Ctx, estimate, iter_records, parse_needles


def epoch(d):
    return int(time.mktime(time.strptime(d, "%Y-%m-%d")))


TARGET = {"from": "sam@x.com", "to": ["me@x.com"], "labels": ["inbox"], "date": epoch("2025-03-15")}


def test_validate_filters():
    ok = {"person": "sam@x.com", "after": "2025-02-01", "before": "2025-04-30"}
    assert _validate_filters(ok, TARGET)
    assert not _validate_filters({"person": "zz@x.com"}, TARGET)
    assert not _validate_filters({"after": "2025-03-10", "before": "2025-03-20"}, TARGET)  # tight
    assert not _validate_filters({"after": "2025-04-01"}, TARGET)  # not true of target
    assert not _validate_filters({"label": "work"}, TARGET)
    assert not _validate_filters({}, TARGET)


def test_to_filter():
    f = to_filter({"person": "Sam@x.com", "label": "inbox", "after": "2025-02-01"})
    assert f["$and"][0] == {
        "$or": [{"from": {"$in": ["sam@x.com"]}}, {"to": {"$in": ["sam@x.com"]}}]
    }
    assert {"labels": "inbox"} in f["$and"]
    assert to_filter({}) is None


def test_summarise_m4():
    runs = {
        "a": {
            "style": "keyword",
            "set": "jmap",
            "hits": ["t1"],
            "hybrid": ["t1"],
            "text": ["x"],
            "vector": ["t1"],
        },
        "b": {
            "style": "meaning",
            "set": "jmap",
            "hits": ["t2"],
            "hybrid": ["x", "t2"],
            "text": ["x"],
            "vector": ["t2"],
        },
        "c": {
            "style": "keyword",
            "set": "enron-a",
            "hits": ["e1"],
            "hybrid": ["z"],
            "text": ["e1"],
            "vector": ["z"],
        },
    }
    s = summarise_m4(runs, "stage2a", "synthetic")
    assert s["styles"] == {"keyword": 1.0, "meaning": 1.0}
    assert s["modes"]["text"]["success10"] == 0
    assert s["modes"]["hybrid"]["mrr"] == 0.75
    assert s["enron_overall"] == 1.0 and s["enron_mode"] == "text"  # text-only when synthetic


def test_kmeans_separates_clusters():
    import numpy as np

    rng = np.random.default_rng(0)
    a = rng.normal(size=(20, 8)) * 0.01 + np.eye(8)[0]
    b = rng.normal(size=(20, 8)) * 0.01 + np.eye(8)[1]
    v = np.vstack([a, b])
    v /= np.linalg.norm(v, axis=1, keepdims=True)
    labels = kmeans(v.astype(np.float32), 2, seed=1)
    assert len(set(labels[:20])) == 1 and len(set(labels[20:])) == 1
    assert labels[0] != labels[20]


def test_parse_needles_and_estimate_offline():
    cfg = Config.from_env(
        {
            "SPIKE_BUCKET": "b",
            "SPIKE_VECTOR_BUCKET": "v",
            "JMAP_BLOB_BUCKET": "x",
            "JMAP_ACCOUNT_ID": "auto",
            "LLM_MODEL_ID": "au.anthropic.claude-haiku-5-5",
        }
    )
    ctx = Ctx(cfg=cfg, store=MemoryStore())
    parse_needles(ctx)
    parse_needles(ctx)  # idempotent
    recs = list(iter_records(ctx.store, "needles"))
    assert len(recs) == 1000 and all(r["set"] == "needles" for r in recs)
    est = estimate(ctx, "stage1", ["needles"])
    assert est["messages"] == 1000 and est["usd"] < 0.1
    assert ctx.store.exists("state/estimate-stage1.json")


@pytest.mark.parametrize(
    "or100,or101,p40,ok",
    [
        (True, False, True, True),
        (False, False, True, False),
        (True, True, True, False),
        (True, False, False, False),
    ],
)
def test_limits_ok_needs_100_working_101_rejected_and_40_addresses(or100, or101, p40, ok):
    out = {"or_100": (or100, ""), "or_101": (or101, "err"), "person_40": (p40, "")}
    assert limits_ok(out) is ok


def test_cold_over_counts_probes_over_3s():
    assert cold_over(None) is None
    probes = [{"e2e": x} for x in (1.0, 3.0, 3.01, 4.5)]
    assert cold_over({"probes": probes}) == 2


def test_summarise_m4_reports_strict_beside_cluster_accepted():
    runs = {
        "a": {
            "style": "keyword",
            "set": "jmap",
            "target": "t1",
            "hits": ["t1", "d1"],
            "hybrid": ["d1"],
            "text": [],
            "vector": [],
        },
        "b": {
            "style": "keyword",
            "set": "jmap",
            "target": "t2",
            "hits": ["t2"],
            "hybrid": ["t2"],
            "text": [],
            "vector": [],
        },
        "c": {
            "style": "codes",
            "set": "jmap",
            "target": "t3",
            "hits": ["t3"],
            "hybrid": ["x"],
            "text": [],
            "vector": [],
        },
    }
    s = summarise_m4(runs, "stage1", "real")
    assert s["styles"] == {"keyword": 1.0, "codes": 0.0}
    assert s["strict"]["styles"] == {"keyword": 0.5, "codes": 0.0}
    assert s["overall"] == 0.5  # mean of styles: each style weighs the same
    assert s["strict"]["overall"] == 0.25
