"""Chunked vectors end to end, offline: embed and load write every chunk; the
searcher over-fetches, collapses chunks to messages and queries again
excluding the messages it has; label changes and deletes touch every chunk;
M8 reports chunks per message; results from other vectors are never reused."""

import dataclasses

import numpy as np
import pytest

from searchspike import aws, chunks, evaluate, labeltest, lineage, paths, pipeline
from searchspike.deltest import run_delete_test
from tests.test_evaluate import _ctx, save


class FakeS3V:
    """S3 Vectors in memory: a query ranks vectors by dot product with the query
    vector (ties by insertion), and honours `labels`, `msg` $nin and $and."""

    def __init__(self):
        self.vectors = {}
        self.calls = []

    def put_vectors(self, vectorBucketName, indexName, vectors):
        self.calls.append(("put", len(vectors)))
        for v in vectors:
            self.vectors[v["key"]] = v

    def get_vectors(self, vectorBucketName, indexName, keys, returnData, returnMetadata):
        self.calls.append(("get", len(keys)))
        return {"vectors": [dict(self.vectors[k]) for k in keys if k in self.vectors]}

    def delete_vectors(self, vectorBucketName, indexName, keys):
        self.calls.append(("delete", len(keys)))
        for k in keys:
            self.vectors.pop(k, None)

    @staticmethod
    def _match(md, flt):
        if not flt:
            return True
        if "$and" in flt:
            return all(FakeS3V._match(md, f) for f in flt["$and"])
        for key, cond in flt.items():
            if isinstance(cond, dict) and "$nin" in cond:
                if md.get(key) in cond["$nin"]:
                    return False
            elif isinstance(md.get(key), list):
                if cond not in md[key]:
                    return False
            elif md.get(key) != cond:
                return False
        return True

    @staticmethod
    def bm25ish(md, texts):
        """A stand-in for BM25 summed across fields: term hits in each field
        searched. A vector with none of the fields isn't a text document."""
        words = [w for t in texts for w in t["text"].lower().split()]
        return sum(
            str(md.get(t["metadataKey"], "")).lower().split().count(w) for t in texts for w in words
        )

    def query_vectors(self, topK, filter=None, queryVector=None, queryTexts=None, **kw):
        self.calls.append(("query", topK, filter))
        q = np.array(queryVector["float32"]) if queryVector else None
        hits = [v for v in self.vectors.values() if self._match(v["metadata"], filter)]
        if queryTexts and q is None:
            scored = [(self.bm25ish(v["metadata"], queryTexts), v) for v in hits]
            hits = [v for sc, v in sorted(scored, key=lambda x: -x[0]) if sc > 0]
        if q is not None:
            hits = sorted(hits, key=lambda v: -float(np.dot(q, v["data"]["float32"])))
        return {"vectors": [{"key": v["key"], "metadata": v["metadata"]} for v in hits[:topK]]}


class FakeEmbedder:
    def __init__(self):
        self.tokens = self.shortened = 0
        self.texts = []

    def embed(self, text):
        self.texts.append(text)
        self.tokens += len(text) // 4
        return [1.0, 0.0, 0.0, 0.0]


def _rec(i, paragraphs=1):
    body = "\n\n".join(f"Paragraph {j} of message {i}. " + "word " * 700 for j in range(paragraphs))
    return {
        "key": f"jmap:{i}",
        "set": "jmap",
        "subject": f"Subject {i}",
        "from": "a@example.com",
        "to": ["me@example.com"],
        "labels": ["inbox"],
        "date": 1_700_000_000 + i,
        "body": body,
    }


def _parsed(ctx, set_name, recs):
    ctx.store.put_bytes(f"parsed/{set_name}/shard-00000.jsonl.gz", pipeline.gz_json_lines(recs))


@pytest.fixture
def loaded(monkeypatch):
    ctx = _ctx("real", "spike-chunks")
    emb = FakeEmbedder()
    ctx._clients["embedder"] = emb
    recs = [_rec(i, paragraphs=1 + i % 4) for i in range(6)]
    _parsed(ctx, "jmap", recs)
    _parsed(ctx, "needles", [])
    pipeline.embed(ctx, "stage1")
    s3v = FakeS3V()
    monkeypatch.setattr(pipeline.Ctx, "index", lambda self: aws.S3VIndex(s3v, "v", "spike-chunks"))
    pipeline.load(ctx, "stage1")
    return ctx, s3v, recs, emb


def test_embed_and_load_put_every_chunk_with_the_real_keys(loaded):
    ctx, s3v, recs, emb = loaded
    want = []
    for r in recs:
        want += chunks.vector_keys(r["key"], chunks.layout(chunks.message_parts(r)))
    assert sorted(s3v.vectors) == sorted(want)
    assert any(k.endswith("#2") for k in want) and any(k.endswith("#subject") for k in want)
    assert len(emb.texts) == len(want)  # one Titan call a vector
    prefix = chunks.header_prefix(recs[3])
    assert s3v.vectors["jmap:3#1"]["metadata"]["msg"] == "jmap:3"
    assert "body_en" not in s3v.vectors["jmap:3#1"]["metadata"]
    assert s3v.vectors["jmap:3#0"]["metadata"]["body_en"].startswith("Paragraph 0")
    assert all(t.startswith(prefix) for t in emb.texts if "message 3." in t)
    marker = ctx.store.get_json(paths.loaded_key("real", "spike-chunks", "jmap", "shard-00000", 0))
    assert marker["count"] == len(recs) and marker["vectors"] == len(want)


def test_embed_derives_one_message_vector_each_where_none_exists(loaded):
    ctx, *_ = loaded
    vecs = pipeline.npy_load(
        ctx.store.get_bytes(paths.vector_key("real", "jmap", "shard-00000", 0))
    )
    assert len(vecs) == 6


class Killed(Exception):
    pass


@pytest.mark.parametrize("kill_at", ["message", "chunk"])
def test_a_kill_between_chunk_and_message_vectors_is_repaired(monkeypatch, kill_at):
    """The chunk array marks the record chunk done, so the derived one-vector
    file must be written first, or made on the next run if it's missing."""
    ctx = _ctx("real", "spike-chunks")
    ctx._clients["embedder"] = FakeEmbedder()
    _parsed(ctx, "jmap", [_rec(i, paragraphs=2) for i in range(4)])
    _parsed(ctx, "needles", [])
    real_put = ctx.store.put_bytes

    def put_bytes(key, data):
        is_message = "/chunks1-" not in key and key.startswith("vectors/")
        if (kill_at == "message" and is_message) or (kill_at == "chunk" and "/chunks1-" in key):
            raise Killed(key)
        return real_put(key, data)

    monkeypatch.setattr(ctx.store, "put_bytes", put_bytes)
    with pytest.raises(Killed):
        pipeline.embed(ctx, "stage1")
    monkeypatch.setattr(ctx.store, "put_bytes", real_put)
    pipeline.embed(ctx, "stage1")
    assert len(evaluate._set_vectors(ctx, "jmap", 4)) == 4


def test_a_missing_message_vector_file_is_made_from_the_chunks():
    ctx = _ctx("real", "spike-chunks")
    ctx._clients["embedder"] = FakeEmbedder()
    _parsed(ctx, "jmap", [_rec(i, paragraphs=2) for i in range(4)])
    _parsed(ctx, "needles", [])
    pipeline.embed(ctx, "stage1")
    mkey = paths.vector_key("real", "jmap", "shard-00000", 0)
    want = ctx.store.get_bytes(mkey)
    ctx.store.delete(mkey)
    calls = len(ctx._clients["embedder"].texts)
    pipeline.embed(ctx, "stage1")
    assert ctx.store.get_bytes(mkey) == want
    assert len(ctx._clients["embedder"].texts) == calls  # nothing embedded again


def test_an_index_holds_one_scheme(loaded):
    ctx, *_ = loaded
    other = dataclasses.replace(ctx, cfg=dataclasses.replace(ctx.cfg, chunk_unit="paragraph"))
    with pytest.raises(RuntimeError, match="SPIKE_INDEX"):
        pipeline.load(other, "stage1")


def _searcher(ctx):
    s = evaluate.Searcher.__new__(evaluate.Searcher)
    s.idx = ctx.index()
    s.embedder = ctx.embedder()
    s.cache = {}
    s.stats = __import__("collections").Counter()
    return s


def test_search_over_fetches_and_returns_whole_messages(loaded):
    ctx, s3v, _, _ = loaded
    got = _searcher(ctx).run("vector", "anything", top_k=3)
    assert got["keys"] == ["jmap:0", "jmap:1", "jmap:2"]  # equal scores: insertion order
    assert s3v.calls[-1] == ("query", 50, None)  # (3 * 3, at least 50)
    assert got["rounds"] == 1 and not got["short"]


def test_search_queries_again_excluding_messages_it_has(loaded, monkeypatch):
    ctx, s3v, _, _ = loaded
    monkeypatch.setattr(chunks, "first_fetch", lambda k, mode: 4)  # chunks of 1-2 messages
    s = _searcher(ctx)
    got = s.run("vector", "anything", top_k=5)
    assert got["keys"] == [f"jmap:{i}" for i in range(5)]
    assert got["rounds"] > 1
    queries = [c for c in s3v.calls if c[0] == "query"]
    assert queries[1][2] == {"msg": {"$nin": got["keys"][: len(queries[1][2]["msg"]["$nin"])]}}
    assert s.collapse_stats()["requeried"] == 1 and s.collapse_stats()["short"] == 0


def test_a_search_that_cannot_exclude_enough_is_counted_short(loaded, monkeypatch):
    ctx, *_ = loaded
    monkeypatch.setattr(chunks, "first_fetch", lambda k, mode: 2)
    monkeypatch.setattr(chunks, "S3V_FILTER_MAX_CONDITIONS", 1)
    s = _searcher(ctx)
    got = s.run("vector", "anything", top_k=6)
    assert got["short"] and len(got["keys"]) < 6
    assert s.collapse_stats()["short_rate"] == 1.0


def test_top_ten_messages_are_exactly_the_best_by_best_chunk(monkeypatch):
    """However the chunks fall, the collapsed top 10 equals the true top 10
    ranked by each message's best chunk."""
    rng = np.random.default_rng(3)
    s3v = FakeS3V()
    best = {}
    for m in range(40):
        for c in range(int(rng.integers(1, 12))):
            score = float(rng.random())
            best[f"m{m}"] = max(best.get(f"m{m}", 0.0), score)
            s3v.vectors[f"m{m}#{c}"] = {
                "key": f"m{m}#{c}",
                "data": {"float32": [score, 0, 0, 0]},
                "metadata": {"msg": f"m{m}"},
            }
    ctx = _ctx("real", "spike-chunks")
    ctx._clients["embedder"] = FakeEmbedder()
    monkeypatch.setattr(pipeline.Ctx, "index", lambda self: aws.S3VIndex(s3v, "v", "i"))
    monkeypatch.setattr(chunks, "first_fetch", lambda k, mode: 12)
    got = _searcher(ctx).run("vector", "q", top_k=10)
    assert got["keys"] == sorted(best, key=lambda m: -best[m])[:10]


def test_results_needing_a_body_get_it_from_chunk_zero(loaded):
    ctx, s3v, *_ = loaded
    for k, v in s3v.vectors.items():  # make a later chunk the best match of jmap:3
        v["data"] = {"float32": [2.0 if k == "jmap:3#2" else 1.0, 0, 0, 0]}
    got = _searcher(ctx).run("vector", "q", top_k=2, metadata=True)
    top = got["results"][0]
    assert top["key"] == "jmap:3" and top["vector_key"] == "jmap:3#2"
    assert top["metadata"]["body_en"].startswith("Paragraph 0 of message 3")


def test_only_chunk_zero_is_a_text_document(loaded):
    """One BM25 document a message: no other vector carries a text-searched
    field, and chunk 0's text fields are the one-vector index's."""
    from searchspike.aws import TEXT_FIELDS
    from searchspike.metadata import to_vector_metadata

    _, s3v, recs, _ = loaded
    by_key = {r["key"]: r for r in recs}
    for key, v in s3v.vectors.items():
        md = v["metadata"]
        if key.endswith("#0"):
            one = to_vector_metadata(by_key[md["msg"]])
            assert {f: md.get(f) for f in TEXT_FIELDS} == {f: one.get(f) for f in TEXT_FIELDS}
        else:
            assert not set(TEXT_FIELDS) & set(md), key
            assert md["msg_subject"] == by_key[md["msg"]]["subject"]


def test_text_search_over_many_chunk_messages_returns_distinct_messages(monkeypatch):
    ctx = _ctx("real", "spike-chunks")
    ctx._clients["embedder"] = FakeEmbedder()
    recs = [dict(_rec(i, paragraphs=16), subject=f"Quarterly report {i}") for i in range(12)]
    _parsed(ctx, "jmap", recs)
    _parsed(ctx, "needles", [])
    pipeline.embed(ctx, "stage1")
    s3v = FakeS3V()
    monkeypatch.setattr(pipeline.Ctx, "index", lambda self: aws.S3VIndex(s3v, "v", "spike-chunks"))
    pipeline.load(ctx, "stage1")
    s = _searcher(ctx)
    got = s.run("text", "quarterly", top_k=10, scores=True)
    assert len(got["keys"]) == len(set(got["keys"])) == 10
    assert got["rounds"] == 1 and not got["short"]
    # Scores as an index with one document a message would give them.
    from searchspike.metadata import to_vector_metadata

    texts = [{"text": "quarterly", "metadataKey": f} for f in aws.TEXT_FIELDS]
    one = {r["key"]: FakeS3V.bm25ish(to_vector_metadata(r), texts) for r in recs}
    for r in got["results"]:
        assert FakeS3V.bm25ish(s3v.vectors[r["vector_key"]]["metadata"], texts) == one[r["key"]]


def test_label_change_rewrites_every_chunk_of_every_message():
    s3v = FakeS3V()
    index = aws.LabeltestIndex(aws.S3VIndex(s3v, "v", "i"), FakeEmbedder())
    records = labeltest.generate_labeltest("stage1", chunk_counts=[1, 3, 7])
    out = labeltest.run_label_test(index, "stage1", records)
    for size in labeltest.THREAD_SIZES:
        thread = [r for r in records if r["threadId"].endswith(f"t{size}")]
        want = sum(r["chunks"] + 1 for r in thread)  # body chunks and the subject vector
        got = out[f"thread_{size}"]
        assert got["vectors"] == want
        assert got["get_calls"] == -(-want // 100)
        assert got["put_calls"] >= 1
        assert got["new_label_exact"] and got["old_label_visible"] == 0
    assert {r["chunks"] for r in records} <= {1, 3, 7}
    assert out["deleted_after"] and not s3v.vectors


def test_delete_removes_every_chunk():
    s3v = FakeS3V()
    index = aws.DeltestIndex(aws.S3VIndex(s3v, "v", "i"), FakeEmbedder())
    out = run_delete_test(index, "stage1")
    assert out["pass"] and out["vectors"] == 200  # chunk 0 and the subject, each
    assert not s3v.vectors


def test_m8_reports_chunks_and_tokens_per_message(loaded):
    ctx, s3v, recs, _ = loaded
    m8 = evaluate.m8_ingest(ctx, "stage1")
    body = [chunks.layout(chunks.message_parts(r))[0] for r in recs]
    assert m8["chunks_per_message"]["max"] == max(body)
    assert m8["chunks_per_message"]["mean"] == pytest.approx(sum(body) / len(body))
    assert m8["vectors_loaded"] == len(s3v.vectors)
    assert m8["tokens_per_message"]["max"] > m8["tokens_per_message"]["p50"] > 0
    assert m8["vectors_500k"] == pytest.approx(len(s3v.vectors) / len(recs) * 500_000)


# --- lineage: results from other vectors are rebuilt ---


def test_one_vector_results_are_not_read():
    ctx = _ctx("real", "spike-chunks")
    old = paths.queries_key("real", "stage1", "m4-runs.json").replace("queries/", "results/")
    old = old.replace("m4-runs.json", "m1.json")  # where the first run saved M1
    ctx.store.put_json(old, {"warm_p95_e2e": 9.9, lineage.FIELD: lineage.stamp(None, {})})
    assert evaluate.artifact_key(ctx, "stage1", "m1") != old
    assert evaluate.read(ctx, "stage1", "m1", None) is None


def test_results_go_stale_when_the_index_holds_other_vectors():
    ctx = _ctx("real", "spike-chunks")
    key = paths.scheme_key(ctx.cfg.index)
    ctx.store.put_json(key, {"scheme": "chunks1-slice-4000-2-fixed-subj"})
    save(ctx, "stage1", "m1", {"warm_p95_e2e": 1.0})
    assert evaluate.read(ctx, "stage1", "m1", None) is not None
    ctx.store.put_json(key, {"scheme": "something-else"})
    assert evaluate.read(ctx, "stage1", "m1", None) is None
    assert key in evaluate.stale(ctx, "stage1", "m1", None)


def test_query_sets_do_not_depend_on_the_vectors():
    ctx = _ctx("real", "spike-chunks")
    key = paths.scheme_key(ctx.cfg.index)
    ctx.store.put_json(key, {"scheme": "a"})
    save(ctx, "stage1", "personal-topics", {"items": [{"query": "q"}]}, "haiku-5-5")
    ctx.store.put_json(key, {"scheme": "b"})
    assert evaluate.read(ctx, "stage1", "personal-topics", "haiku-5-5") is not None


def test_another_chunk_setting_keeps_its_own_results():
    a = _ctx("real", "spike-chunks")
    b = dataclasses.replace(a, cfg=dataclasses.replace(a.cfg, chunk_unit="paragraph"))
    assert evaluate.artifact_key(a, "stage1", "m1") != evaluate.artifact_key(b, "stage1", "m1")
    assert evaluate.artifact_key(a, "stage1", "m4-runs") != evaluate.artifact_key(
        b, "stage1", "m4-runs"
    )
    assert evaluate.artifact_key(a, "stage1", "personal-queries") == evaluate.artifact_key(
        b, "stage1", "personal-queries"
    )


def test_a_real_report_shows_the_chunk_figures(loaded):
    """The figures go through summary() from saved results, as a run's do,
    and the report's chunk section shows them."""
    from searchspike.groundtruth import GroundTruth
    from tests.test_evaluate import _personal_recs, _ShortAtScaleSearch

    ctx, s3v, recs, _ = loaded
    save(ctx, "stage1", "m8", evaluate.m8_ingest(ctx, "stage1"))
    people = _personal_recs()
    gt = GroundTruth()
    gt.load(people)
    save(ctx, "stage1", "m1", evaluate.m1_latency(ctx, "stage1", people, gt, _ShortAtScaleSearch()))
    labels = aws.LabeltestIndex(aws.S3VIndex(FakeS3V(), "v", "i"), FakeEmbedder())
    records = labeltest.generate_labeltest("stage1", chunk_counts=[3])
    save(ctx, "stage1", "m6", labeltest.run_label_test(labels, "stage1", records))
    deletes = aws.DeltestIndex(aws.S3VIndex(FakeS3V(), "v", "i"), FakeEmbedder())
    save(ctx, "stage1", "m7", run_delete_test(deletes, "stage1"))

    s = evaluate.summary(ctx, "stage1")
    body = [chunks.layout(chunks.message_parts(r))[0] for r in recs]
    assert s["m8"]["chunks_per_message"]["max"] == max(body)
    assert s["m8"]["vectors_loaded"] == len(s3v.vectors)
    assert s["m1"]["collapse"]["short"] == 0
    assert s["m1"]["collapse_topk1000"]["short_rate"] == 1.0
    assert s["m6"]["thread_100"]["vectors"] == 400
    assert s["m7"]["vectors"] == 200

    evaluate.report(ctx, "stage1")
    md = ctx.store.get_bytes(paths.results_key("real", "stage1", "report.md")).decode()
    assert "## Chunked vectors" in md
    assert f"max {max(body)}" in md
    assert "queried again to fill 10 messages: 0.0%; still short: 0.0%" in md
    assert "Top-100 searches short of 100 messages: 100.0%" in md
    assert "short of 1,000 messages: 100.0%" in md
    assert "Chunks Titan refused and that were shortened: 0" in md
    assert "M6: a label change on a 100-message thread rewrote 400 vectors" in md
    assert "M7: deleting 100 messages removed 200 vectors" in md


# --- embedding saves its progress inside a record chunk ---


class EnumEmbedder(FakeEmbedder):
    """A distinct vector a call, so a re-embedded or misplaced vector shows."""

    def embed(self, text):
        super().embed(text)
        n = len(self.texts)
        return [float(n), 1.0, 0.0, 0.0]


def test_a_cut_mid_batch_resumes_without_embedding_saved_vectors_again(monkeypatch):
    from searchspike import chain
    from tests.test_deadline_loops import AfterChecks

    monkeypatch.setattr(pipeline, "PART_VECTORS", 4)
    recs = [_rec(i, paragraphs=2) for i in range(6)]  # 6 x (2 body + subject) vectors

    def fresh():
        ctx = _ctx("real", "spike-chunks")
        ctx._clients["embedder"] = EnumEmbedder()
        _parsed(ctx, "jmap", recs)
        _parsed(ctx, "needles", [])
        return ctx

    clean = fresh()
    pipeline.embed(clean, "stage1")
    key = paths.chunk_vector_key("real", clean.cfg.chunking.scheme, "jmap", "shard-00000", 0)
    total = len(clean._clients["embedder"].texts)
    assert total == 18

    ctx = fresh()
    emb = ctx._clients["embedder"]
    with chain.working_to(AfterChecks(2)), pytest.raises(chain.Deadline):
        pipeline.embed(ctx, "stage1")
    saved = len(emb.texts)
    assert 0 < saved < total
    assert not ctx.store.exists(key)  # the record chunk isn't done
    assert ctx.store.list(pipeline.parts_prefix(key))  # but its progress is saved
    pipeline.embed(ctx, "stage1")
    assert len(emb.texts) == total  # nothing embedded twice
    assert emb.texts == clean._clients["embedder"].texts
    assert ctx.store.get_bytes(key) == clean.store.get_bytes(key)
    stats = ctx.store.get_json(key.replace(".npy", ".json"))
    want = clean.store.get_json(key.replace(".npy", ".json"))
    for k in ("count", "vectors", "layouts", "tokens", "tokens_per_message", "shortened"):
        assert stats[k] == want[k]
    assert not ctx.store.list(pipeline.parts_prefix(key))  # parts go once it's done


def test_a_partial_save_counts_as_a_builds_progress(monkeypatch):
    """A build cut inside its first record chunk still saved work, so the
    state machine sees progress, not a stall."""
    from searchspike import chain
    from tests.test_deadline_loops import AfterChecks

    monkeypatch.setattr(pipeline, "PART_VECTORS", 4)
    ctx = _ctx("real", "spike-chunks")
    ctx._clients["embedder"] = EnumEmbedder()
    _parsed(ctx, "jmap", [_rec(i, paragraphs=2) for i in range(6)])
    _parsed(ctx, "needles", [])
    work = chain.Work()
    with (
        chain.counting(work),
        chain.working_to(AfterChecks(1)),
        pytest.raises(chain.Deadline),
    ):
        pipeline.embed(ctx, "stage1")
    assert work.advanced and "part-" in work.first


def test_label_checks_are_not_capped_by_a_threads_vector_count():
    """A 100-message thread of 13 vectors a message is 1,300 vectors, past a
    query's 1,000; every embedding ties. Every message must still be seen."""
    s3v = FakeS3V()
    index = aws.LabeltestIndex(aws.S3VIndex(s3v, "v", "i"), FakeEmbedder())
    records = labeltest.generate_labeltest("stage1", chunk_counts=[12])
    out = labeltest.run_label_test(index, "stage1", records)
    t = out["thread_100"]
    assert t["vectors"] == 1300
    assert t["new_label_exact"] and t["new_label_visible"] == 100
    assert t["old_label_visible"] == 0
    # Read back by key: every vector has the new label and none the old.
    assert t["vectors_new_label"] == 1300 and t["vectors_old_label"] == 0
    assert t["get_exact"]
    assert all(c[1] <= 1000 for c in s3v.calls if c[0] == "query")
