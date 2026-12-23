"""Chunked vectors: the header prefix, the parts of a message, keys, metadata
per chunk, the collapse of chunks to messages and the over-fetch."""

import pytest

from searchspike import chunks
from searchspike.chunks import ChunkConfig
from searchspike.metadata import NON_FILTERABLE_KEYS, to_vector_metadata

REC = {
    "key": "jmap:e1",
    "subject": "Kitchen tap",
    "from": "bob@example.com",
    "from_name": "Bob Smith",
    "to": ["me@example.com", "you@example.com"],
    "labels": ["inbox"],
    "date": 1_700_000_000,
    "threadId": "t1",
    "body": "First para.\n\nSecond para.",
}


def test_header_prefix_matches_build_header_prefix():
    # buildHeaderPrefix: "Subject:", "From: Name <addr>", "To:" lines, then a blank line.
    assert chunks.header_prefix(REC) == (
        "Subject: Kitchen tap\nFrom: Bob Smith <bob@example.com>\n"
        "To: me@example.com, you@example.com\n\n"
    )


def test_header_prefix_without_a_name_or_anything():
    assert chunks.header_prefix({"from": "a@example.com"}) == "From: a@example.com\n\n"
    assert chunks.header_prefix({}) == ""


def test_every_chunk_starts_with_the_prefix():
    rec = dict(REC, body="\n\n".join(f"Paragraph {i}. " + "word " * 300 for i in range(10)))
    parts = chunks.message_parts(rec)
    body = [p for p in parts if p.kind == "body"]
    assert len(body) > 1
    prefix = chunks.header_prefix(rec)
    assert all(p.text.startswith(prefix) for p in body)
    assert [p.suffix for p in body] == [str(i) for i in range(len(body))]
    assert parts[-1] == chunks.Part("subject", "Kitchen tap", "subject", 0)


def test_slice_unit_joins_paragraphs_and_paragraph_unit_repeats_overlap():
    body = "\n\n".join(chr(65 + i) + "x" * 999 for i in range(6))  # 6 x 1,000 chars
    slices = chunks.body_chunks(body)
    assert [s[0] for s in (x.split("\n\n")[0] for x in slices)] == ["A", "C"]
    paras = chunks.body_chunks(body, ChunkConfig(unit="paragraph"))
    assert [p[0] for p in paras] == list("ABCD") + list("CDEF")


def test_an_empty_body_still_gets_chunk_zero():
    parts = chunks.message_parts(dict(REC, body="> only a quote"))
    assert [p.suffix for p in parts] == ["0", "subject"]
    assert parts[0].text == chunks.header_prefix(REC)


def test_no_subject_vector_when_off_or_no_subject():
    assert chunks.layout(chunks.message_parts(REC, ChunkConfig(subject_vector=False))) == [1, 0]
    assert chunks.layout(chunks.message_parts(dict(REC, subject=""))) == [1, 0]


def test_keys_follow_the_real_indexer():
    assert chunks.vector_keys("jmap:e1", [3, 1]) == [
        "jmap:e1#0",
        "jmap:e1#1",
        "jmap:e1#2",
        "jmap:e1#subject",
    ]
    assert chunks.doc_key("enron:a/b#c") == "enron:a/b#c#0"
    assert chunks.message_key("enron:a/b#c#12") == "enron:a/b#c"
    assert chunks.message_key("jmap:e1#subject") == "jmap:e1"
    assert chunks.message_key("plain") == "plain"


def test_scheme_names_every_setting():
    assert ChunkConfig().scheme == "chunks1-slice-4000-2-fixed-subj"
    assert ChunkConfig(unit="paragraph", elide="exact").scheme != ChunkConfig().scheme
    with pytest.raises(ValueError):
        ChunkConfig(unit="page")


def test_chunk_metadata_filters_everywhere_but_text_only_on_chunk_zero():
    vecs = [[0.0] * 4] * 3
    got = chunks.entries(REC, [2, 1], vecs, to_vector_metadata)
    assert [e["key"] for e in got] == ["jmap:e1#0", "jmap:e1#1", "jmap:e1#subject"]
    first, second, subject = (e["metadata"] for e in got)
    assert first["body_en"] == REC["body"] and first["chunk"] == 0
    assert not set(NON_FILTERABLE_KEYS) & set(second)
    assert second["chunk"] == 1 and subject["kind"] == "subject"
    for md in (first, second, subject):
        assert md["msg"] == "jmap:e1" and md["labels"] == ["inbox"] and md["from"]


def _r(key, score):
    return {"key": key, "distance": score}


def test_collapse_keeps_each_messages_best_chunk_in_order():
    res = [_r("a#2", 0.1), _r("b#0", 0.2), _r("a#0", 0.3), _r("c#subject", 0.4), _r("b#1", 0.5)]
    got = chunks.collapse(res)
    assert [x["key"] for x in got] == ["a", "b", "c"]
    assert [x["vector_key"] for x in got] == ["a#2", "b#0", "c#subject"]
    assert [x["key"] for x in chunks.collapse(res, 2)] == ["a", "b"]


def test_collapse_ties_are_stable():
    res = [_r("b#1", 0.2), _r("a#0", 0.2), _r("a#1", 0.2), _r("b#0", 0.2)]
    assert [x["key"] for x in chunks.collapse(res)] == ["b", "a"]


def test_first_fetch_is_the_real_over_fetch_within_its_cap():
    assert chunks.first_fetch(10, "vector") == 50
    assert chunks.first_fetch(100, "hybrid") == 300
    assert chunks.first_fetch(1000, "hybrid") == 1000
    assert chunks.first_fetch(10, "text") == 10


def test_excluding_adds_msg_nin_within_the_constraint_limit():
    assert chunks.excluding(None, ["a", "b"]) == {"msg": {"$nin": ["a", "b"]}}
    flt = {"from": {"$in": ["x@e", "y@e"]}}
    assert chunks.excluding(flt, ["a"]) == {"$and": [flt, {"msg": {"$nin": ["a"]}}]}
    assert chunks.excluding(flt, [str(i) for i in range(98)]) is not None
    assert chunks.excluding(flt, [str(i) for i in range(99)]) is None
    assert chunks.excluding(None, []) is None


def test_percentiles():
    assert chunks.percentiles([1, 1, 2, 3, 10]) == {"mean": 3.4, "p50": 2, "p95": 10, "max": 10}
    assert chunks.percentiles([])["mean"] is None
