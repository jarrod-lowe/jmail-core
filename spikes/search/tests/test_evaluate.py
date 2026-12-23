"""Pure parts of the evaluation glue, run offline."""

import time
from collections import Counter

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
    def r(accepted):
        return {"accepted": accepted, "error": "", "exact": accepted}

    out = {"or_100": r(or100), "or_101": r(or101), "person_40": r(p40)}
    assert limits_ok(out) is ok
    # Accepted but returning the wrong records is not "working".
    out["or_100"] = {"accepted": True, "error": "", "exact": False}
    assert limits_ok(out) is False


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
    assert s["styles_by_mode"] == {
        "hybrid": {"keyword": 1.0, "codes": 0.0},
        "fusion": {"keyword": 1.0, "codes": 0.0},
    }


def test_text_filter_truth_is_stemmed_like_the_highlighter():
    from searchspike.evaluate import text_filter_truth

    msgs = [
        {"key": "a", "subject": "Invoices attached", "body": ""},
        {"key": "b", "subject": "", "body": "the invoice is due"},
        {"key": "c", "subject": "", "body": "invoicing software"},  # Snowball: invoic
        {"key": "d", "subject": "", "body": "nothing here"},
    ]
    assert text_filter_truth(msgs, "invoice") == {"a", "b", "c"}


def _ctx(vectors="real", index="spike-main", llm="haiku-5-5", fresh=False):
    import dataclasses

    cfg = Config.from_env(
        {
            "SPIKE_BUCKET": "b",
            "SPIKE_VECTOR_BUCKET": "v",
            "JMAP_BLOB_BUCKET": "x",
            "JMAP_ACCOUNT_ID": "auto",
            "VECTORS": vectors,
            "SPIKE_LLM": llm,
            "SPIKE_FRESH": "1" if fresh else "0",
        }
    )
    return Ctx(cfg=dataclasses.replace(cfg, index=index), store=MemoryStore())


def save(ctx, stage, name, value, model=None, reads=()):
    """An artifact saved as its producer saves it, having read `reads` (and
    nothing else): its stamp holds those, and `model` if it is model work."""
    from searchspike import evaluate

    with evaluate.producing(ctx, stage, name, model, strict=False) as made:
        for key in reads:
            if ctx.store.exists(key):
                ctx.store.get_bytes(key)
        made.save(value)


def test_synthetic_embed_writes_under_its_mode_and_reads_real_jmap():
    import numpy as np

    from searchspike import paths
    from searchspike.pipeline import embed, gz_json_lines, npy_bytes

    ctx = _ctx("synthetic")
    base = np.eye(4, 1024, dtype=np.float32)
    ctx.store.put_bytes(paths.vector_key("real", "jmap", "shard-00000", 0), npy_bytes(base))
    recs = [{"key": f"enron:{i}", "embed_text": "x" * 40} for i in range(3)]
    ctx.store.put_bytes("parsed/enron-a/shard-00000.jsonl.gz", gz_json_lines(recs))
    embed(ctx, "stage2a")
    assert ctx.store.exists(paths.vector_key("synthetic", "enron-a", "shard-00000", 0))
    assert not ctx.store.list(paths.vector_prefix("real", "enron-a"))
    # A real run of the same step finds nothing to skip on.
    real = _ctx("real")
    real.store = ctx.store
    assert not real.store.list(paths.vector_prefix(real.set_mode("enron-a"), "enron-a"))


def test_confirm_stage_loads_whole_corpus():
    from searchspike.pipeline import NEW_SETS, STAGE_SETS

    assert NEW_SETS["confirm-a"] == ["jmap", "needles", "enron-a"]
    assert NEW_SETS["confirm-b"] == STAGE_SETS["stage2b"]


_SETS = {"known-item.json": "queries", "topics.json": "topics"}


def _put_queries(ctx, mode, stage, name, items):
    """A generated query set, stamped (personal sets are stage 1's; Enron, step A's)."""

    owner = "personal" if stage == "stage1" else "enron"
    assert ctx.mode(stage) == mode, "a set is read in its own stage's mode"
    save(ctx, stage, f"{owner}-{_SETS[name]}", {"items": items}, ctx.cfg.llm)


def _result(ctx, stage, name, body):
    """A model-dependent result, stamped by the stage's model on the inputs as they are."""
    from searchspike import paths

    ctx.store.put_json(paths.model_key(ctx.mode(stage), stage), {"llm": ctx.cfg.llm})
    save(ctx, stage, name, body, ctx.cfg.llm)


def test_confirm_b_generates_real_step_a_enron_queries_when_absent(monkeypatch):
    from searchspike import evaluate, paths

    ctx = _ctx("real", "spike-confirm-b")
    _put_queries(ctx, "real", "stage1", "known-item.json", [{"target": "jmap:1"}])
    _put_queries(ctx, "real", "stage1", "topics.json", [{"query": "q"}])
    # Synthetic step A queries exist, but they can't stand in for real ones.
    _put_queries(_ctx("synthetic"), "synthetic", "stage2a", "known-item.json", [])
    ctx.store.put_json(
        paths.queries_key("synthetic", "stage2a", "known-item.json"),
        {"items": [{"target": "enron:1"}], "lineage": {"model": "haiku-5-5", "inputs": {}}},
    )
    calls = []

    def fake_generate(ctx, stage, source, name, styles, per_style):
        calls.append((stage, source, evaluate.artifact_key(ctx, stage, name), per_style))
        save(ctx, stage, name, {"items": [{"target": "enron:2"}]}, ctx.cfg.llm)

    def fake_topics(ctx, stage):
        calls.append((stage, "topics"))

    monkeypatch.setattr(evaluate, "_generate", fake_generate)
    monkeypatch.setattr(evaluate, "gen_topics", fake_topics)
    evaluate.gen_queries(ctx, "confirm-b")
    assert (
        "confirm-b",
        "enron-a",
        paths.queries_key("real", "stage2a", "known-item.json"),
        20,
    ) in calls
    assert ("confirm-b", "topics") in calls


def test_gen_topics_for_a_later_step_writes_step_a_topics(monkeypatch):
    import numpy as np

    from searchspike import evaluate, paths

    ctx = _ctx("real", "spike-confirm-b")
    recs = [{"key": f"enron:{i}", "subject": f"s{i}"} for i in range(400)]
    monkeypatch.setattr(evaluate, "iter_records", lambda store, s: iter(recs))
    rng = np.random.default_rng(0)
    vecs = rng.normal(size=(400, 8)).astype(np.float32)
    vecs /= np.linalg.norm(vecs, axis=1, keepdims=True)
    monkeypatch.setattr(evaluate, "_set_vectors", lambda ctx, s, n: vecs)

    class FakeLlm:
        def complete(self, prompt, cache_key):
            return '{"query": "a topic"}'

    monkeypatch.setattr(evaluate, "llm_for", lambda ctx, stage: FakeLlm())
    evaluate.gen_topics(ctx, "confirm-b")
    got = ctx.store.get_json(paths.queries_key("real", "stage2a", "topics.json"))
    assert len(got["items"]) == 10


def test_missing_query_inputs_names_absent_sets():
    from searchspike import evaluate, paths

    ctx = _ctx("real", "spike-confirm-b")
    _put_queries(ctx, "real", "stage1", "known-item.json", [{"target": "jmap:1"}])
    sets = ("personal-queries", "enron-queries")
    assert evaluate.query_sets(ctx, "confirm-b", sets, None) == [
        paths.queries_key("real", "stage2a", "known-item.json")
    ]
    assert evaluate.query_sets(ctx, "stage1", sets, None) == []
    assert (
        len(evaluate.query_sets(ctx, "confirm-b", ("personal-topics", "enron-topics"), None)) == 2
    )


def _m4_result(**extra):
    out = {
        "styles": {"keyword": 0.9},
        "overall": 0.9,
        "strict": {"styles": {}, "overall": None},
        "modes": {},
    }
    out.update(extra)
    return out


def test_summary_warns_when_enron_known_item_mark_has_no_inputs(capsys):
    from searchspike import evaluate

    ctx = _ctx("real", "spike-confirm-b")
    _result(ctx, "confirm-b", "m4", _m4_result())
    s = evaluate.summary(ctx, "confirm-b")
    assert "enron_overall" in s["m4"] and s["m4"]["enron_overall"] is None
    assert any("Enron known-item" in w for w in s["warnings"])
    assert "WARNING" in capsys.readouterr().err


def test_summary_carries_per_mode_style_scores():
    from searchspike import evaluate

    ctx = _ctx("real")
    by_mode = {"hybrid": {"keyword": 0.9}, "fusion": {"keyword": 0.8}}
    _result(ctx, "stage1", "m4", _m4_result(styles_by_mode=by_mode))
    assert evaluate.summary(ctx, "stage1")["m4"]["styles_by_mode"] == by_mode


def test_summary_rebuilds_per_mode_scores_from_an_older_m4_result():
    from searchspike import evaluate

    ctx = _ctx("real")
    old = _m4_result(styles_hybrid={"keyword": 0.9}, styles_fusion={"keyword": 0.8})
    _result(ctx, "stage1", "m4", old)
    got = evaluate.summary(ctx, "stage1")["m4"]["styles_by_mode"]
    assert got == {"hybrid": {"keyword": 0.9}, "fusion": {"keyword": 0.8}}
    _result(ctx, "stage1", "m4", _m4_result())
    assert "styles_by_mode" not in evaluate.summary(ctx, "stage1")["m4"]


def test_summary_marks_topics_unmeasured_when_a_topic_set_was_missing(capsys):
    from searchspike import evaluate, paths
    from searchspike.requirements import missing_measurements

    ctx = _ctx("real", "spike-confirm-b")
    _result(ctx, "confirm-b", "m4", _m4_result(enron_overall=0.9))
    missing = paths.queries_key("real", "stage2a", "topics.json")
    _result(
        ctx,
        "confirm-b",
        "topics",
        {
            "hybrid_ndcg": 0.7,
            "best_single_ndcg": 0.7,
            "missing_inputs": [missing],
            "n_by_set": {"personal": 20, "enron": 0},
        },
    )
    s = evaluate.summary(ctx, "confirm-b")
    gaps = missing_measurements(s, final=True)["m4.topics.hybrid_ndcg"]
    assert any("Enron topic queries: empty (n=0)" in g for g in gaps)
    assert any(missing in w for w in s["warnings"])
    assert "WARNING" in capsys.readouterr().err


def test_summary_without_missing_inputs_has_no_warnings():
    from searchspike import evaluate

    ctx = _ctx("real")
    _result(ctx, "stage1", "m4", _m4_result())
    _result(
        ctx,
        "stage1",
        "topics",
        {"hybrid_ndcg": 0.7, "best_single_ndcg": 0.7, "missing_inputs": []},
    )
    s = evaluate.summary(ctx, "stage1")
    assert s["warnings"] == []
    assert "enron_overall" not in s["m4"]


def _enron_runs():
    """One Enron query per style: text finds only the keyword-like ones."""
    runs = {}
    for style in ("keyword", "codes", "filters", "sender", "paraphrase", "meaning"):
        semantic = style in ("paraphrase", "meaning")
        runs[f"enron-a:{style}"] = {
            "style": style,
            "set": "enron-a",
            "hits": [style],
            "hybrid": [style],
            "text": ["x"] if semantic else [style],
            "vector": [style],
        }
    return runs


def test_synthetic_enron_known_item_scores_keyword_like_styles_only():
    # Plan, section 6: with synthetic vectors the Enron known-item queries are
    # scored text-only, over the four keyword-like styles.
    s = summarise_m4(_enron_runs(), "stage2a", "synthetic")
    assert s["enron_mode"] == "text"
    assert s["enron_overall"] == 1.0
    assert s["enron_n"] == 4


def test_real_enron_known_item_scores_every_style_on_hybrid():
    runs = _enron_runs()
    runs["enron-a:meaning"]["hybrid"] = ["x"]
    s = summarise_m4(runs, "stage2a", "real")
    assert s["enron_mode"] == "hybrid"
    assert s["enron_overall"] == pytest.approx(5 / 6)
    assert s["enron_n"] == 6


def test_synthetic_enron_without_keyword_like_queries_is_unmeasured():
    runs = {k: v for k, v in _enron_runs().items() if v["style"] in ("paraphrase", "meaning")}
    assert summarise_m4(runs, "stage2a", "synthetic")["enron_overall"] is None


def test_summary_gives_m1_per_shape_measurements_with_vector_dependence():
    from searchspike import evaluate

    ctx = _ctx("synthetic")
    shape = {"s3v_p50": 0.1, "s3v_p95": 0.2, "e2e_p50": 0.3, "e2e_p95": 0.4}
    m1 = {
        "shapes": {
            "1-text": dict(shape, e2e_p95=3.0),
            "3-hybrid": dict(shape, s3v_p50=0.35),
            "8-text-restrictive": shape,
        },
        "topk1000_p95": 1.0,
        "warm_p50_s3v": 0.35,
        "warm_p95_e2e": 3.0,
    }
    save(ctx, "stage2a", "m1", m1)
    save(ctx, "stage2a", "cold", {"probes": [{"e2e": 1.0}], "cold_p95_e2e": 1.0})
    got = {
        (m["stat"], m["shape"]): (m["value"], m["vector_dependent"])
        for m in evaluate.summary(ctx, "stage2a")["m1"]["measurements"]
    }
    assert got[("warm_p95_e2e", "1-text")] == (3.0, False)
    assert got[("warm_p50_s3v", "1-text")] == (0.1, False)
    assert got[("warm_p95_e2e", "8-text-restrictive")] == (0.4, False)
    assert got[("warm_p50_s3v", "3-hybrid")] == (0.35, True)
    assert got[("topk1000_p95", "topk1000")] == (1.0, True)
    assert got[("cold_p95_e2e", "cold")] == (1.0, True)


def test_m1_shape_mode_is_recorded_and_read_back():
    from searchspike import evaluate

    assert evaluate.shape_is_vector_dependent("2-vector", {}) is True
    assert evaluate.shape_is_vector_dependent("1-text", {}) is False
    assert evaluate.shape_is_vector_dependent("8-text-restrictive", {}) is False
    assert evaluate.shape_is_vector_dependent("x", {"mode": "hybrid"}) is True
    assert evaluate.shape_is_vector_dependent("x", {"mode": "text"}) is False


# --- M8: loading cost and its message count cover the same PUTs ---


class _FakeS3V:
    def __init__(self):
        self.batches = []

    def put_vectors(self, vectorBucketName, indexName, vectors):
        self.batches.append(vectors)


def test_put_records_measures_the_bytes_and_calls_it_sends():
    import numpy as np

    from searchspike.aws import S3VIndex
    from searchspike.metadata import put_size

    client = _FakeS3V()
    recs = [{"key": f"k{i}", "subject": "s" * i, "body": "b"} for i in range(501)]
    stats = S3VIndex(client, "v", "i").put_records(recs, np.zeros((501, 1024), np.float32))
    sent = [v for b in client.batches for v in b]
    assert stats.calls == 2 == len(client.batches)
    assert stats.bytes == sum(
        put_size(v["key"], len(v["data"]["float32"]), v["metadata"]) for v in sent
    )
    assert stats.seconds >= 0


SETS = {"jmap": 7, "needles": 3, "enron-a": 11}


def _corpus(ctx):
    """Parsed records and real vectors for every set, of varied sizes."""
    import numpy as np

    from searchspike import chunks, paths
    from searchspike.pipeline import gz_json_lines, npy_bytes

    for s, n in SETS.items():
        recs = [
            {"key": f"{s}:{i}", "set": s, "subject": "x" * (i * 13 % 50), "body": "y" * (i * 97)}
            for i in range(n)
        ]
        ctx.store.put_bytes(f"parsed/{s}/shard-00000.jsonl.gz", gz_json_lines(recs))
        lays = [chunks.layout(chunks.message_parts(r)) for r in recs]
        vk = paths.chunk_vector_key("real", chunks.DEFAULT.scheme, s, "shard-00000", 0)
        ctx.store.put_bytes(vk, npy_bytes(np.zeros((sum(map(sum, lays)), 1024), np.float32)))
        st = {
            "count": n,
            "vectors": sum(map(sum, lays)),
            "layouts": lays,
            "chars": 100 * n,
            "tokens": 25 * n,
            "tokens_per_message": [25] * n,
            "seconds": 1.0,
        }
        ctx.store.put_json(vk.replace(".npy", ".json"), st)


def _load_and_measure(ctx, stage, monkeypatch):
    from searchspike import aws, evaluate, pipeline

    client = _FakeS3V()
    monkeypatch.setattr(pipeline.Ctx, "index", lambda self: aws.S3VIndex(client, "v", "i"))
    pipeline.load(ctx, stage)
    m8 = evaluate.m8_ingest(ctx, stage)
    save(ctx, stage, "m8", m8)
    return m8


def test_m8_loading_cost_is_invariant_to_how_the_sets_are_split(monkeypatch):
    from searchspike.config import S3V_PUT_PER_GB
    from searchspike.pipeline import chunk_put_bytes, iter_records

    ctx = _ctx("real")
    _corpus(ctx)
    s1 = _load_and_measure(ctx, "stage1", monkeypatch)
    s2 = _load_and_measure(ctx, "stage2a", monkeypatch)
    confirm = _ctx("real", "spike-confirm-a")
    confirm.store = ctx.store
    c = _load_and_measure(confirm, "confirm-a", monkeypatch)

    def cost(sets):
        recs = [r for s in sets for r in iter_records(ctx.store, s)]
        return len(recs), chunk_put_bytes(recs) / 1e9 * S3V_PUT_PER_GB

    for m8, sets in ((s1, ["jmap", "needles"]), (s2, ["enron-a"]), (c, list(SETS))):
        n, usd = cost(sets)
        assert m8["loaded"] == n
        assert m8["load_usd"] == pytest.approx(usd)
    # One step loading everything costs the same per message as the steps that
    # split it: the confirmation's PUTs of reused personal vectors are counted.
    assert c["loaded"] == s1["loaded"] + s2["loaded"]
    assert c["load_usd"] == pytest.approx(s1["load_usd"] + s2["load_usd"])
    per_msg = (s1["load_usd"] + s2["load_usd"]) / (s1["loaded"] + s2["loaded"])
    assert c["load_usd_500k"] == pytest.approx(per_msg * 500_000)


def test_m8_counts_every_chunk_vector_and_chunks_per_message(monkeypatch):
    from searchspike import chunks, pipeline

    ctx = _ctx("real")
    _corpus(ctx)
    m8 = _load_and_measure(ctx, "stage1", monkeypatch)
    recs = [r for s in ("jmap", "needles") for r in pipeline.iter_records(ctx.store, s)]
    lays = [chunks.layout(chunks.message_parts(r)) for r in recs]
    assert m8["loaded"] == len(recs)
    assert m8["vectors_loaded"] == sum(map(sum, lays)) > len(recs)
    assert m8["vectors_per_message"] == pytest.approx(m8["vectors_loaded"] / len(recs))
    body = sorted(lay[0] for lay in lays)
    assert m8["chunks_per_message"]["max"] == body[-1]
    assert m8["chunks_per_message"]["mean"] == pytest.approx(sum(body) / len(body))
    assert m8["tokens_per_message"]["p50"] == 25
    assert m8["vectors_500k"] == pytest.approx(m8["vectors_per_message"] * 500_000)


def test_confirm_estimate_covers_every_put_but_embeds_only_enron(monkeypatch):
    from searchspike import pipeline

    ctx = _ctx("real", "spike-confirm-a")
    _corpus(ctx)
    for s in SETS:  # parsed records carry embed text
        recs = [dict(r, embed_text="z" * 400) for r in pipeline.iter_records(ctx.store, s)]
        ctx.store.put_bytes(f"parsed/{s}/shard-00000.jsonl.gz", pipeline.gz_json_lines(recs))
    pipeline.parse(ctx, "confirm-a")
    est = ctx.store.get_json("state/estimate-confirm-a.json")
    assert est["messages"] == sum(SETS.values())
    # Every chunk of every Enron message, each with its header prefix.
    from searchspike import chunks

    enron = list(pipeline.iter_records(ctx.store, "enron-a"))
    parts = [p for r in enron for p in chunks.message_parts(r)]
    assert est["embed_tokens"] == sum(len(p.text) // 4 for p in parts)
    assert est["vectors"] == sum(
        len(chunks.message_parts(r)) for s in SETS for r in pipeline.iter_records(ctx.store, s)
    )
    assert est["embed_tokens"] > sum(len(r["body"]) for r in enron) // 4


# --- ground truth comes from the indexed text only ---

PAD = "w " * (32 * 1024 // 2)  # tokenless filler that fills the 32 KiB body field


def test_text_filter_truth_ignores_text_past_the_indexed_cutoff():
    from searchspike.evaluate import text_filter_truth

    msgs = [
        {"key": "a", "subject": "", "body": "the invoice is due"},
        {"key": "b", "subject": "", "body": PAD + " invoice"},
    ]
    assert text_filter_truth(msgs, "invoice") == {"a"}


def test_m3_never_chooses_words_past_the_indexed_cutoff():
    from types import SimpleNamespace

    from searchspike.evaluate import m3_cases

    def rec(key, body):
        return {"key": key, "set": "jmap", "subject": "hello there", "body": body}

    recs = [
        rec("long", PAD + " zebrafinch past@example.com"),
        rec("a", "plain words here"),
        rec("b", "plain words here again"),
    ]
    for seed in range(5):
        ctx = SimpleNamespace(cfg=SimpleNamespace(seed=seed))
        cases = m3_cases(ctx, recs, {"rare_word": 5, "email": 5}, set(), seed_offset=3)
        queries = [c["query"] for cs in cases.values() for c in cs]
        assert "zebrafinch" not in queries
        assert "past@example.com" not in queries
        assert all(c["target"] != "long" for cs in cases.values() for c in cs)


def test_generation_guards_rare_identifiers(monkeypatch):
    from searchspike import evaluate

    ctx = _ctx("real", "spike-main")
    target = {
        "key": "jmap:t",
        "set": "jmap",
        "subject": "Parcel dispatched",
        "body": "Your parcel AB1234 has been dispatched.",
    }
    recs = [target] + [
        {"key": f"jmap:{i}", "set": "jmap", "subject": "Garden", "body": f"note {i} on beds"}
        for i in range(30)
    ]
    monkeypatch.setattr(
        evaluate, "iter_records", lambda store, s: iter(recs if s == "jmap" else [])
    )
    monkeypatch.setattr(evaluate, "_set_vectors", lambda ctx, s, n: __import__("numpy").eye(n))
    monkeypatch.setattr(evaluate, "llm_for", lambda ctx, stage: None)
    monkeypatch.setattr(evaluate, "stratified_sample", lambda recs, n, seed, exclude: recs[:1])
    seen = []
    monkeypatch.setattr(
        evaluate, "generate_known_item", lambda llm, t, style, nb, rare, v, **kw: seen.append(rare)
    )
    evaluate._generate(ctx, "stage1", "jmap", "personal-queries", ["paraphrase"], 1)
    assert "ab1234" in seen[0]


class _FakeHighlightSearch:
    """Returns fixed top-10 results per mode, as QueryVectors would."""

    def __init__(self, results):
        self.results = results
        self.calls = []

    def run(self, mode, text, **kw):
        self.calls.append((mode, text, kw))
        res = self.results.get(mode, [])
        return {"keys": [r["key"] for r in res], "results": res}


def _bm25_result(key, **md):
    return {"key": key, "metadata": md, "scores": {"bm25Scores": {"subject": 1.0}}}


def test_m5_counts_subject_and_sender_matches_as_coverage():
    from searchspike.evaluate import measure_highlighting

    results = [
        _bm25_result("a", subject="Plumber quote", from_display="", body_en="see attached"),
        _bm25_result("b", subject="Re: hi", from_display="Plumber Bob", body_en="thanks"),
        _bm25_result("c", subject="", from_display="", body_en="the plumber came"),
    ]
    search = _FakeHighlightSearch({"hybrid": results, "text": results})
    out = measure_highlighting(search, ["plumber"])
    assert out["coverage"] == 1.0
    assert out["bm25_hits"] == 6


def test_m5_times_all_three_fields_per_result(monkeypatch):
    import searchspike.evaluate as ev
    from searchspike.highlight import Highlight

    seen = []
    monkeypatch.setattr(ev, "highlight", lambda q, text: seen.append(text) or Highlight("", 0, 0))
    res = [_bm25_result("a", subject="S", from_display="F", body_en="B")]
    out = ev.measure_highlighting(_FakeHighlightSearch({"hybrid": res, "text": []}), ["x"])
    assert seen == ["S", "F", "B"]
    assert len(out["times_ms"]) == 1


def test_m5_runs_text_only_and_hybrid_top_10_of_every_query():
    from searchspike.evaluate import measure_highlighting

    search = _FakeHighlightSearch({"hybrid": [], "text": []})
    measure_highlighting(search, [f"q{i}" for i in range(350)])
    modes = Counter(c[0] for c in search.calls)
    assert modes == {"hybrid": 350, "text": 350}
    assert all(c[2]["top_k"] == 10 and c[2]["metadata"] for c in search.calls)


def test_m5_records_the_metadata_payload_for_100_results():
    from searchspike.evaluate import measure_highlighting

    res = [_bm25_result("a", subject="", from_display="", body_en="x" * 1000)]
    out = measure_highlighting(_FakeHighlightSearch({"hybrid": res, "text": res}), ["q"])
    assert 100_000 < out["payload_bytes_per_100"] < 110_000


def _enron_folder_recs():
    recs = []
    for box, n in (("allen-p", 900), ("beck-s", 120)):
        for i in range(n):
            recs.append(
                {
                    "key": f"enron:{box}/{i}",
                    "set": "enron-a",
                    "from": f"s{i % 7}@enron.com",
                    "labels": [f"{box}/projects"],
                    "date": 1_000_000 + i * 3600,
                    "subject": "",
                    "body": "",
                }
            )
    recs += [
        {"key": f"jmap:{i}", "set": "jmap", "labels": ["Inbox"], "date": 5, "from": "a@x"}
        for i in range(300)
    ]
    return recs


def test_m1_shape_7_is_an_enron_folder_plus_a_date_range_matching_a_few_hundred():
    import random

    from searchspike.evaluate import restrictive_folder_filters
    from searchspike.groundtruth import GroundTruth

    recs = _enron_folder_recs()
    gt = GroundTruth()
    gt.load(recs)
    filters = restrictive_folder_filters(recs, gt, random.Random(1))
    assert filters
    for f in filters:
        label, rng = f["$and"][0]["labels"], f["$and"][1]["date"]
        assert label == "allen-p/projects"  # beck-s has too few; JMAP isn't Enron
        assert "$gte" in rng and "$lte" in rng
        assert 200 <= len(gt.matching(f)) <= 500


def test_m1_shape_8_uses_a_term_common_elsewhere_under_a_3_to_50_filter():
    import random

    from searchspike.evaluate import restrictive_text_cases
    from searchspike.groundtruth import GroundTruth

    recs = [
        {"key": f"r{i}", "set": "jmap", "from": "rare@x.com", "body": "meeting notes zebra"}
        for i in range(5)
    ]
    recs += [
        {"key": f"c{i}", "set": "jmap", "from": f"bulk{i % 2}@x.com", "body": "meeting agenda"}
        for i in range(200)
    ]
    gt = GroundTruth()
    gt.load(recs)
    cases = restrictive_text_cases(recs, gt, random.Random(1), n=3, common=100)
    assert cases == [("meeting", {"from": "rare@x.com"})] * 3


def test_text_filter_truth_covers_every_message_the_filter_matches():
    """The true set is every message matching the filter in SQLite, not only JMAP ones."""
    import random

    from searchspike.evaluate import _text_filter_recall
    from searchspike.groundtruth import GroundTruth

    recs = [
        {"key": f"j{i}", "set": "jmap", "from": "s@x.com", "subject": "", "body": "ok"}
        for i in range(12)
    ]
    for i in range(3):
        recs[i]["body"] = "the gazebo"
    recs.append({"key": "n1", "set": "needles", "from": "s@x.com", "subject": "gazebo", "body": ""})
    gt = GroundTruth()
    gt.load(recs)

    class Search:
        def run(self, mode, text, flt=None, **kw):
            return {"keys": ["j0", "j1", "j2"]}

    found, want, _ = _text_filter_recall(random.Random(0), recs, Search(), gt)
    assert (found, want) == (3, 4)


def test_m3_email_class_has_30_targets_from_needles_and_real_mail():
    from types import SimpleNamespace

    from searchspike.evaluate import m3_cases

    recs = [
        {
            "key": f"needle:e{i}",
            "set": "needles",
            "needle_class": "email",
            "needle_query": f"n{i}@example.com",
            "subject": "Contact",
            "body": f"use n{i}@example.com",
        }
        for i in range(80)
    ]
    recs += [
        {"key": f"jmap:{i}", "set": "jmap", "subject": "hi", "body": f"write to r{i}@mail.example"}
        for i in range(80)
    ]
    ctx = SimpleNamespace(cfg=SimpleNamespace(seed=1))
    cases = m3_cases(ctx, recs, {"email": 30}, set(), seed_offset=3)["email"]
    assert len(cases) == 30
    assert {c["target"].split(":")[0] for c in cases} == {"needle", "jmap"}


class _PhraseSearch:
    def run(self, mode, text, top_k=10, metadata=False, **kw):
        res = [
            {"key": "other", "metadata": {"subject": "", "body_en": "kitchen sink, tap water"}},
            {"key": "target", "metadata": {"subject": "", "body_en": "the Kitchen\nTap leaks"}},
        ]
        return {"keys": [r["key"] for r in res], "results": res}


def test_phrase_postfilter_matches_the_phrase_across_line_breaks():
    from searchspike.evaluate import phrase_postfilter

    keys, seconds = phrase_postfilter(_PhraseSearch(), '"kitchen tap"')
    assert keys[0] == "target"
    assert seconds >= 0


def test_m3_records_the_phrase_postfilter_latency():
    from searchspike.evaluate import _score_m3

    cases = {"phrase": [{"target": "target", "query": '"kitchen tap"', "hits": ["target"]}]}
    out = _score_m3(_PhraseSearch(), cases)
    assert out["classes"]["phrase"] == 1.0
    assert out["phrase_postfilter_ms"]["p95"] is not None


def test_own_fusion_merges_text_and_hybrid_by_reciprocal_rank():
    from searchspike.evaluate import own_fusion

    assert own_fusion(["a", "b"], ["b", "c"]) == ["b", "a", "c"]
    assert len(own_fusion([f"t{i}" for i in range(10)], [f"h{i}" for i in range(10)])) == 10


def _run(style, hits, hybrid, text, **kw):
    return {
        "style": style,
        "set": "jmap",
        "hits": hits,
        "target": hits[0],
        "hybrid": hybrid,
        "text": text,
        "vector": [],
        **kw,
    }


def test_own_fusion_stands_in_for_hybrid_on_a_style_mark():
    runs = {
        "a": _run("meaning", ["t"], ["x"], ["t"], hybrid_e2e=0.3, text_e2e=0.2),
        "b": _run("keyword", ["u"], ["u"], [], hybrid_e2e=0.4, text_e2e=0.5),
    }
    s = summarise_m4(runs, "stage1", "real")
    assert s["styles_hybrid"] == {"meaning": 0.0, "keyword": 1.0}
    assert s["styles_fusion"] == {"meaning": 1.0, "keyword": 1.0}
    assert s["styles"] == {"meaning": 1.0, "keyword": 1.0}
    assert s["fusion_used"] == ["meaning"]
    # Run in parallel: a query takes as long as the slower of the two.
    assert s["fusion_e2e_p95"] == 0.5


def test_overall_takes_hybrid_or_fusion_whole_never_mixed_per_style():
    others = [f"o{i}" for i in range(10)]
    runs = {
        # hybrid finds t at rank 10; fused with ten other text results it drops out
        "a": _run("keyword", ["t"], [f"h{i}" for i in range(9)] + ["t"], others),
        # hybrid misses u; text has it first, so fusion finds it
        "b": _run("meaning", ["u"], ["x"], ["u"]),
    }
    s = summarise_m4(runs, "stage1", "real")
    assert s["styles"] == {"keyword": 1.0, "meaning": 1.0}  # each mark may use either
    assert s["overall"] == 0.5  # but overall is hybrid's or fusion's, not a mix


def test_summary_notes_where_own_fusion_stood_in(capsys):
    from searchspike import evaluate

    ctx = _ctx()
    m4 = dict(_m4_result(), fusion_used=["meaning"], fusion_e2e_p95=0.61, hybrid_e2e_p95=0.5)
    _result(ctx, "stage1", "m4", m4)
    s = evaluate.summary(ctx, "stage1")
    assert any("Own fusion" in n and "meaning" in n and "0.61" in n for n in s["notes"])


def test_ambiguity_checks_every_mode_that_misses_against_the_target():
    from searchspike.evaluate import ambiguity_cases

    runs = {
        "q1": _run("keyword", ["t", "dup"], ["t"], ["x"]),
        "q2": dict(_run("meaning", ["u"], ["y"], ["u"]), vector=["z"]),
        "e": dict(_run("keyword", ["e"], ["w"], ["w"]), set="enron-a"),
    }
    cases = ambiguity_cases(runs)
    assert ("q1", "text", "t", "x") in cases
    assert ("q2", "hybrid", "u", "y") in cases and ("q2", "vector", "u", "z") in cases
    assert not any(c[0] == "e" for c in cases)  # personal queries only
    assert not any(c[0] == "q1" and c[1] == "hybrid" for c in cases)
    assert ("q1", "vector", "t", None) not in cases  # nothing returned, nothing to judge


def test_ambiguity_adjusted_success_is_per_mode_and_a_mean_of_styles():
    from searchspike.evaluate import adjusted_success

    runs = {
        "a": _run("keyword", ["t"], ["t"], ["x"]),
        "b": _run("keyword", ["u"], ["y"], ["y"]),
        "c": _run("meaning", ["v"], ["z"], ["z"]),
    }
    out = adjusted_success(runs, {("b", "hybrid"), ("c", "text")})
    assert out["hybrid"]["styles"] == {"keyword": 1.0, "meaning": 0.0}
    assert out["hybrid"]["overall"] == 0.5
    assert out["text"]["styles"] == {"keyword": 0.0, "meaning": 1.0}


def test_report_shows_the_ambiguity_adjusted_figure_beside_strict():
    from searchspike import evaluate

    ctx = _ctx()
    _result(ctx, "stage1", "m4", _m4_result())
    _result(
        ctx,
        "stage1",
        "topics",
        {
            "hybrid_ndcg": 0.7,
            "best_single_ndcg": 0.7,
            "missing_inputs": [],
            "ambiguity": {
                "checked": 3,
                "adjusted": {"hybrid": {"styles": {"keyword": 0.95}, "overall": 0.95}},
            },
        },
    )
    s = evaluate.summary(ctx, "stage1")
    assert s["m4"]["ambiguity"]["hybrid"]["overall"] == 0.95
    from searchspike.report import render_report, stage1_verdict

    md = render_report("stage1", s, stage1_verdict(s))
    assert "Ambiguity-adjusted" in md and "95.0%" in md


def test_stage1_judge_check_makes_later_topic_marks_indicative_only():
    from searchspike import evaluate

    ctx = _ctx("real")
    # A review of stage 1's current work by the model that judged step A, on
    # the same grade cache (test_lineage.py has the cases where it doesn't apply).
    _put_queries(ctx, "real", "stage1", "known-item.json", [{"target": "jmap:1"}])
    _put_queries(ctx, "real", "stage1", "topics.json", [{"query": "q"}])
    _result(ctx, "stage1", "review", {"indicative_only": True})
    _result(ctx, "stage2a", "m4", _m4_result(enron_overall=0.9))
    _result(
        ctx,
        "stage2a",
        "topics",
        {"hybrid_ndcg": 0.7, "best_single_ndcg": 0.7, "missing_inputs": []},
    )
    s = evaluate.summary(ctx, "stage2a")
    assert s["m4"]["topics"]["indicative_only"] is True
    assert not any("review not done" in n for n in s["notes"])


def test_m3_non_english_records_the_routed_language_field():
    from searchspike.evaluate import _score_m3

    class Search:
        def __init__(self):
            self.fields = []

        def run(self, mode, text, top_k=10, fields=None, **kw):
            self.fields.append(tuple(fields or ()))
            return {"keys": ["n1"] if fields in (None, ["body_de"]) else [], "results": []}

    search = Search()
    cases = {
        "non_english": [
            {"target": "n1", "query": "überweisen", "hits": ["n1"], "lang": "de"},
            {"target": "n2", "query": "marae", "hits": ["n2"], "lang": "mi"},
        ]
    }
    out = _score_m3(search, cases)
    assert ("body_de",) in search.fields
    assert out["analyzers"]["non_english"]["body_de"] == 1.0  # over the German cases only
    assert out["analyzers"]["non_english"]["body_std"] == 0.0


def test_m8_records_each_steps_embedding_cost_and_tokens_per_message(monkeypatch):
    from searchspike.config import TITAN_PRICE_PER_M

    ctx = _ctx("real")
    _corpus(ctx)
    m8 = _load_and_measure(ctx, "stage1", monkeypatch)
    assert m8["embed_usd"] == pytest.approx(m8["embed_tokens"] / 1e6 * TITAN_PRICE_PER_M)
    assert m8["embed_tokens_per_message"] == pytest.approx(25)


def test_m3_topup_exclusion_limits_targets_not_corpus_statistics():
    """A top-up avoids tested targets, but they stay in the index: they still
    count in document frequencies and holders."""
    from types import SimpleNamespace

    from searchspike.evaluate import m3_cases

    body = "the quarterly figures are attached for your review before friday"
    recs = [
        # Shares "xylophone" with "shared", so it isn't a rare word there.
        {"key": "jmap:old", "set": "jmap", "subject": "hi", "body": "xylophone lessons weekly"},
        {"key": "jmap:shared", "set": "jmap", "subject": "hi", "body": "xylophone tune here"},
        # Near duplicates by body; only the subject's word is rare.
        {"key": "jmap:dup", "set": "jmap", "subject": "hello", "body": body},
        {"key": "jmap:tgt", "set": "jmap", "subject": "marmalade", "body": body},
        # An address held by a tested message too.
        {"key": "jmap:mail-old", "set": "jmap", "subject": "a", "body": "ask ab@mail.example"},
        {"key": "jmap:mail-new", "set": "jmap", "subject": "b", "body": "or ab@mail.example"},
    ]
    exclude = {"jmap:old", "jmap:dup", "jmap:mail-old"}
    ctx = SimpleNamespace(cfg=SimpleNamespace(seed=1))
    cases = m3_cases(ctx, recs, {"rare_word": 10, "email": 4}, exclude, seed_offset=4)
    rare = {c["target"]: c for c in cases["rare_word"]}
    assert "jmap:shared" not in rare or rare["jmap:shared"]["query"] != "xylophone"
    assert rare["jmap:tgt"]["query"] == "marmalade"
    # The excluded near duplicate lacks the rare word, so it can't answer it.
    assert rare["jmap:tgt"]["hits"] == ["jmap:tgt"]
    assert not exclude & {c["target"] for cs in cases.values() for c in cs}
    emails = [c for c in cases["email"] if c["target"] == "jmap:mail-new"]
    assert emails and sorted(emails[0]["hits"]) == ["jmap:mail-new", "jmap:mail-old"]


def test_best_single_topic_ndcg_is_unmeasured_without_both_single_modes():
    from searchspike.evaluate import best_single_ndcg

    assert best_single_ndcg({"hybrid": 0.6, "text": 0.5, "vector": 0.7}) == 0.7
    # A missing single mode would otherwise count as 0 and ease the relative mark.
    assert best_single_ndcg({"hybrid": 0.6, "text": 0.5}) is None
    assert best_single_ndcg({}) is None


# --- every required measurement reaches the summary with its sample size ---


class _FakeSearch:
    def __init__(self):
        from collections import Counter

        self.stats = Counter()

    def collapse_stats(self, since=None):
        from searchspike import evaluate

        return evaluate.collapse_stats(self.stats, since)

    def run(self, mode, text, flt=None, top_k=10, fresh_embed=False, **kw):
        return {"keys": [], "results": [], "s3v": 0.1, "embed": 0.05, "e2e": 0.15}


def _personal_recs():
    """A small personal corpus: no Enron folder or sender fits shapes 7 and 8."""
    return [
        {"key": f"jmap:{i}", "set": "jmap", "from": f"s{i % 3}@x.com", "date": 1000 + i}
        for i in range(30)
    ]


class _ShortAtScaleSearch(_FakeSearch):
    """Top-10 searches fill; every larger one re-queries and comes back short."""

    def run(self, mode, text, flt=None, top_k=10, **kw):
        self.stats["searches"] += 1
        if top_k > 10:
            self.stats["requeried"] += 1
            self.stats["short"] += 1
        return {
            "keys": ["k"] * min(top_k, 10),
            "results": [],
            "s3v": 0.1,
            "e2e": 0.15,
            "embed": 0.05,
        }


def test_m1_keeps_top_10_collapse_stats_apart_from_larger_searches():
    from searchspike import evaluate
    from searchspike.groundtruth import GroundTruth

    ctx = _ctx("real")
    recs = _personal_recs()
    gt = GroundTruth()
    gt.load(recs)
    m1 = evaluate.m1_latency(ctx, "stage2a", recs, gt, _ShortAtScaleSearch())
    top10 = sum(sh["n"] for sh in m1["shapes"].values())
    assert m1["collapse"]["searches"] == top10
    assert m1["collapse"]["short"] == m1["collapse"]["requeried"] == 0
    assert m1["collapse_topk1000"]["searches"] == m1["topk_n"]
    assert m1["collapse_topk1000"]["short_rate"] == 1.0
    assert m1["collapse_topk100"]["short_rate"] == 1.0


def test_m1_without_restrictive_filters_leaves_shapes_7_and_8_unmeasured(capsys):
    """Review finding: a stage 2 corpus with no eligible filter for shape 7 or
    8 must not let the verdict judge the remaining shapes as if complete."""
    from searchspike import evaluate
    from searchspike.groundtruth import GroundTruth
    from searchspike.requirements import missing_measurements

    ctx = _ctx("real")
    recs = _personal_recs()
    gt = GroundTruth()
    gt.load(recs)
    m1 = evaluate.m1_latency(ctx, "stage2a", recs, gt, _FakeSearch())
    assert "missing_shapes" not in m1  # nothing read it: the table decides now
    assert set(m1["shapes"]) == {
        "1-text",
        "2-vector",
        "3-hybrid",
        "4-hybrid-date-person",
        "5-hybrid-selective",
        "6-hybrid-broad-person",
    }
    assert all(sh["n"] == 30 for sh in m1["shapes"].values())
    assert m1["topk_n"] == 30
    assert "8-text-restrictive" in capsys.readouterr().err
    save(ctx, "stage2a", "m1", m1)
    s = evaluate.summary(ctx, "stage2a")
    gaps = missing_measurements(s, final=True)
    for mark in ("m1.warm_p50_s3v", "m1.warm_p95_e2e"):
        for shape in ("7-hybrid-restrictive", "8-text-restrictive"):
            assert any(f"M1 shape {shape}" in g for g in gaps[mark]), gaps[mark]
        assert not any("3-hybrid" in g for g in gaps[mark])


def test_summary_carries_every_sample_size():
    from searchspike import evaluate

    ctx = _ctx("real")
    shape = {"mode": "text", "s3v_p50": 0.1, "e2e_p95": 0.4, "n": 30}
    results = {
        "m1.json": {
            "shapes": {"1-text": shape},
            "warm_p50_s3v": 0.1,
            "warm_p95_e2e": 0.4,
            "topk1000_p95": 1.0,
            "topk_n": 30,
        },
        "cold.json": {"probes": [{"e2e": 1.0}] * 5, "cold_p95_e2e": 1.0},
        "m2.json": {
            "precision": 1.0,
            "precision_filters": 50,
            "selective_recall": 1.0,
            "selective_n": 20,
            "restrictive_recall": 1.0,
            "restrictive_n": 19,
            "text_filter_recall": 0.97,
            "text_filter_n": 20,
        },
        "m3.json": {"classes": {"codes": 0.9}, "counts": {"codes": 50}},
        "m4.json": _m4_result(
            modes={"hybrid": {"styles": {"keyword": {"n": 50}}}}, enron_overall=0.9, enron_n=118
        ),
        "topics.json": {
            "hybrid_ndcg": 0.7,
            "best_single_ndcg": 0.7,
            "n_by_set": {"personal": 20, "enron": 10},
        },
        "m7.json": {"pass": True, "records": 100},
        "m8.json": {"load_hours_500k": 1.0, "load_usd_500k": 1.0, "loaded": 1000},
    }
    for name, body in results.items():
        if name in ("m4.json", "topics.json"):
            _result(ctx, "stage2a", name[:-5], body)
        else:
            save(ctx, "stage2a", name[:-5], body)
    s = evaluate.summary(ctx, "stage2a")
    assert s["m1"]["shapes"] == {"1-text": {"s3v_p50": 0.1, "e2e_p95": 0.4}}
    assert "m5" not in s  # measured in stage 1 only (final_verdict takes stage 1's)
    assert s["n"] == {
        "m1.shapes.1-text": 30,
        "m1.topk1000": 30,
        "m1.cold": 5,
        "m2.precision": 50,
        "m2.selective_recall": 20,
        "m2.restrictive_recall": 19,
        "m2.text_filter_recall": 20,
        "m3.codes": 50,
        "m4.styles.keyword": 50,
        "m4.enron_overall": 118,
        "m4.topics.personal": 20,
        "m4.topics.enron": 10,
        "m7": 100,
        "m8": 1000,
    }


def test_older_results_without_sample_sizes_are_not_measured():
    from searchspike import evaluate
    from searchspike.requirements import missing_measurements

    ctx = _ctx("real")
    shape = {"s3v_p50": 0.1, "e2e_p95": 0.4}  # no n: recorded before sample sizes were
    save(
        ctx, "stage1", "m1", {"shapes": {"1-text": shape}, "warm_p50_s3v": 0.1, "warm_p95_e2e": 0.4}
    )
    s = evaluate.summary(ctx, "stage1")
    gaps = missing_measurements(s, final=False)["m1.warm_p95_e2e"]
    assert any("M1 shape 1-text warm p95 end to end: sample size not recorded" in g for g in gaps)


def test_topic_sets_counts_each_set_and_names_absent_ones():
    from searchspike import evaluate, paths

    ctx = _ctx("real", "spike-confirm-b")
    _put_queries(ctx, "real", "stage1", "topics.json", [{"query": "a"}, {"query": "b"}])
    topics, n_by_set, missing = evaluate.topic_sets(ctx, "confirm-b", None)
    assert [t["query"] for t in topics] == ["a", "b"]
    assert n_by_set == {"personal": 2, "enron": 0}
    assert missing == [paths.queries_key("real", "stage2a", "topics.json")]
    assert evaluate.topic_sets(ctx, "stage1", None)[1] == {"personal": 2}


# --- checks compare exact expected keys, never a count ---


def _needle_corpus():
    """The committed needles as indexed, with their SQLite ground truth."""
    import json

    from searchspike.groundtruth import GroundTruth
    from searchspike.metadata import indexed_view
    from searchspike.pipeline import SPIKE_DIR
    from searchspike.records import needle_record

    needles = json.loads((SPIKE_DIR / "needles.json").read_text())
    recs = [indexed_view(needle_record(n)) for n in needles]
    gt = GroundTruth()
    gt.load(recs)
    return recs, gt


class KeysSearch:
    """Returns fixed keys, or what a callable makes of the filter."""

    def __init__(self, keys):
        self.keys = keys
        self.calls = []

    def run(self, mode, text, flt=None, top_k=10, **kw):
        self.calls.append({"mode": mode, "text": text, "flt": flt, "top_k": top_k, **kw})
        keys = self.keys(flt) if callable(self.keys) else self.keys
        return {"keys": list(keys)[:top_k], "results": [{"key": k} for k in keys]}


PERSON_RSS = ["needle:0180", "needle:0181", "needle:0182", "needle:0183"]


def test_person_across_types_needs_every_dedicated_record_not_any_four():
    """needle:0664 is an ordinary codes needle from the same address: with three
    dedicated records it makes four, but the rss record needle:0181 is missing."""
    from searchspike.evaluate import _person_across_types

    recs, gt = _needle_corpus()
    out = _person_across_types(
        KeysSearch(["needle:0180", "needle:0182", "needle:0183", "needle:0664"]), recs, gt
    )
    assert out["pass"] is False
    assert out["missing"] == ["needle:0181"]
    assert out["expected"] == PERSON_RSS


def test_person_across_types_accepts_extras_only_if_they_match_the_filter():
    from searchspike.evaluate import _person_across_types

    recs, gt = _needle_corpus()
    out = _person_across_types(KeysSearch([*PERSON_RSS, "needle:0664"]), recs, gt)
    assert out["pass"] is True and out["extra"] == ["needle:0664"] and out["wrong"] == []
    bad = _person_across_types(KeysSearch([*PERSON_RSS, "needle:0001"]), recs, gt)
    assert bad["pass"] is False and bad["wrong"] == ["needle:0001"]


def test_person_across_types_expected_set_comes_from_the_needle_class():
    from searchspike.evaluate import _person_across_types

    recs, gt = _needle_corpus()
    search = KeysSearch(PERSON_RSS)
    _person_across_types(search, recs, gt)
    flt = search.calls[0]["flt"]
    assert gt.matching(flt) == {*PERSON_RSS, "needle:0664"}
    assert search.calls[0]["top_k"] >= 5


def test_limits_need_the_right_records_not_just_acceptance():
    """An accepted filter that returns the wrong records doesn't 'work'."""
    from searchspike.evaluate import _limits

    recs, gt = _needle_corpus()
    good = _limits(KeysSearch(lambda flt: _accept_100(flt, gt)), gt, recs)
    assert good["limits_ok"] is True
    assert good["limits"]["or_100"]["exact"] is True

    def wrong(flt):
        keys = sorted(_accept_100(flt, gt))
        return [*keys[:-1], "needle:0001"]  # right count, one wrong record

    bad = _limits(KeysSearch(wrong), gt, recs)
    assert bad["limits_ok"] is False
    assert bad["limits"]["or_100"]["accepted"] is True
    assert bad["limits"]["or_100"]["exact"] is False


def _conditions(flt):
    if "$or" in flt:
        return sum(_conditions(f) for f in flt["$or"])
    if "$and" in flt:
        return sum(_conditions(f) for f in flt["$and"])
    v = next(iter(flt.values()))
    return len(v["$in"]) if isinstance(v, dict) and "$in" in v else 1


def _accept_100(flt, gt):
    if _conditions(flt) > 100:
        raise ValueError("too many conditions")
    return gt.matching(flt)


def test_rare_word_hits_are_only_cluster_members_holding_the_word():
    from types import SimpleNamespace

    from searchspike.evaluate import m3_cases

    body = "the quarterly figures are attached for your review before friday"
    recs = [
        {"key": "jmap:dup", "set": "jmap", "subject": "hello", "body": body},
        {"key": "jmap:tgt", "set": "jmap", "subject": "marmalade", "body": body},
    ]
    ctx = SimpleNamespace(cfg=SimpleNamespace(seed=1))
    cases = m3_cases(ctx, recs, {"rare_word": 5}, set(), seed_offset=3)
    rare = {c["target"]: c for c in cases["rare_word"]}
    assert rare["jmap:tgt"]["hits"] == ["jmap:tgt"]


def test_non_english_hits_are_the_needles_holding_the_query_word():
    """Ground truth by content, not by class and language: a needle of the same
    language that lacks the word doesn't count."""
    from types import SimpleNamespace

    from searchspike.evaluate import m3_cases

    def needle(key, body):
        return {
            "key": key,
            "set": "needles",
            "needle_class": "non_english",
            "needle_query": "marae",
            "lang": "mi",
            "subject": "Hui",
            "body": body,
        }

    recs = [needle("needle:a", "ki te marae"), needle("needle:b", "kaore he kupu")]
    ctx = SimpleNamespace(cfg=SimpleNamespace(seed=1))
    cases = m3_cases(ctx, recs, {"non_english": 2}, set(), seed_offset=3)
    assert all(c["hits"] == ["needle:a"] for c in cases["non_english"])


def test_m9_needs_every_record_from_the_feed_address_not_any():
    from searchspike.evaluate import m9_searchable

    recs, _ = _needle_corpus()
    ok = m9_searchable(KeysSearch(["needle:0181", "needle:0183", "needle:0180"]), recs)
    assert ok["searchable"] is True and ok["searchable_other"] == ["needle:0180"]
    # Two results, as many as expected, but one is from the email address.
    bad = m9_searchable(KeysSearch(["needle:0181", "needle:0180"]), recs)
    assert bad["searchable"] is False and bad["searchable_missing"] == ["needle:0183"]


def test_m7_checks_corpus_controls_survive(monkeypatch):
    from types import SimpleNamespace

    from searchspike import evaluate

    seen = {}

    def fake_run(index, stage, controls=None):
        seen["controls"] = controls
        return {"pass": True}

    monkeypatch.setattr(evaluate, "run_delete_test", fake_run)
    monkeypatch.setattr(evaluate, "DeltestIndex", lambda idx, emb, cfg: None)
    recs = [{"key": f"jmap:{i}", "set": "jmap"} for i in range(30)]
    recs.append({"key": "deltest:stage1:000", "set": "deltest"})
    ctx = SimpleNamespace(cfg=SimpleNamespace(seed=1, chunking=None))
    evaluate.m7_delete(ctx, "stage1", SimpleNamespace(idx=None, embedder=None), recs)
    assert len(seen["controls"]) == 20
    assert all(k.startswith("jmap:") for k in seen["controls"])
