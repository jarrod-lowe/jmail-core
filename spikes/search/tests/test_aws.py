"""S3VIndex and TitanEmbedder against fake clients: every call stays inside
the documented request limits (config.py), and permanent errors fail fast."""

import io
import json

import pytest
from botocore.exceptions import ClientError

from searchspike import aws
from searchspike.config import (
    EMBED_MAX_CHARS,
    S3V_PUT_BATCH_BYTES,
    S3V_PUT_MAX_VECTORS,
    S3V_QUERY_MAX_TOP_K,
)
from searchspike.metadata import BODY_LIMIT, ROUTED_LANGS
from searchspike.throttle import TokenRateLimiter


def client_error(code, status, msg="nope"):
    return ClientError(
        {"Error": {"Code": code, "Message": msg}, "ResponseMetadata": {"HTTPStatusCode": status}},
        "Op",
    )


class FakeS3V:
    def __init__(self, fail=None):
        self.puts = []
        self.queries = []
        self.fail = fail

    def put_vectors(self, vectorBucketName, indexName, vectors):
        if self.fail:
            raise self.fail
        self.puts.append(vectors)

    def query_vectors(self, **kw):
        self.queries.append(kw)
        return {"vectors": []}


def long_rec(i, lang="ja"):
    # 32 KiB of non-ASCII body, stored in body_en, body_std and body_ja: the
    # SDK's JSON escapes each character to six bytes.
    body = "日本語のメール本文" * (BODY_LIMIT // 27 + 1)
    return {"key": f"k{i:05d}", "subject": "s", "body": body, "lang": lang}


def vec():
    return [0.123456789] * 1024


def request_bytes(batch):
    return len(json.dumps({"vectorBucketName": "b", "indexName": "i", "vectors": batch}))


def test_long_bodies_split_by_payload_size():
    assert "ja" in ROUTED_LANGS
    recs = [long_rec(i) for i in range(S3V_PUT_MAX_VECTORS)]
    s3v = FakeS3V()
    stats = aws.S3VIndex(s3v, "b", "i").put_records(recs, [vec() for _ in recs])
    assert len(s3v.puts) > 1
    assert stats.calls == len(s3v.puts)
    assert all(request_bytes(b) <= S3V_PUT_BATCH_BYTES for b in s3v.puts)
    assert [v["key"] for b in s3v.puts for v in b] == [r["key"] for r in recs]


def test_short_records_split_by_count():
    recs = [{"key": f"k{i}", "subject": "s", "body": "hi"} for i in range(1201)]
    s3v = FakeS3V()
    aws.S3VIndex(s3v, "b", "i").put_records(recs, [[0.0] * 4 for _ in recs])
    assert [len(b) for b in s3v.puts] == [500, 500, 201]


def test_put_raw_split_by_payload_size():
    big = {"body_en": "x" * (90 * 1024)}
    vectors = [{"key": f"k{i}", "data": {"float32": vec()}, "metadata": big} for i in range(400)]
    s3v = FakeS3V()
    aws.S3VIndex(s3v, "b", "i").put_raw(vectors)
    assert len(s3v.puts) > 1
    assert all(request_bytes(b) <= S3V_PUT_BATCH_BYTES for b in s3v.puts)


def test_single_vector_over_the_limit_fails_with_its_key():
    huge = {"key": "too-big", "data": {"float32": vec()}, "metadata": {"x": "y" * (19 << 20)}}
    s3v = FakeS3V()
    with pytest.raises(aws.PayloadTooLarge, match="too-big"):
        aws.S3VIndex(s3v, "b", "i").put_raw([huge])
    assert s3v.puts == []


def test_put_validation_error_is_permanent():
    s3v = FakeS3V(fail=client_error("ValidationException", 400, "bad metadata"))
    with pytest.raises(aws.PermanentAwsError, match=r"ValidationException.*bad metadata"):
        aws.S3VIndex(s3v, "b", "i").put_records([{"key": "k", "body": "x"}], [[0.0]])


@pytest.mark.parametrize(
    ("code", "status"),
    [
        ("ValidationException", 400),
        ("RequestEntityTooLargeException", 413),
        ("AccessDeniedException", 403),
        ("ServiceQuotaExceededException", 402),
    ],
)
def test_permanent_errors(code, status):
    assert aws.is_permanent(client_error(code, status))


@pytest.mark.parametrize(
    ("code", "status"),
    [
        ("ThrottlingException", 400),
        ("TooManyRequestsException", 429),
        ("ServiceUnavailableException", 503),
        ("InternalServerException", 500),
        ("RequestTimeoutException", 408),
    ],
)
def test_transient_errors_are_left_to_botocore(code, status):
    err = client_error(code, status)
    assert not aws.is_permanent(err)

    def boom():
        raise err

    with pytest.raises(ClientError) as info:
        aws.call("op", boom)
    assert not isinstance(info.value, aws.PermanentAwsError)


def test_query_top_k_over_the_limit_fails_before_calling():
    s3v = FakeS3V()
    with pytest.raises(ValueError, match="10,000"):
        aws.S3VIndex(s3v, "b", "i").query(vector=[0.0], top_k=S3V_QUERY_MAX_TOP_K + 1)
    assert s3v.queries == []


def test_query_text_fields_and_length_capped():
    s3v = FakeS3V()
    idx = aws.S3VIndex(s3v, "b", "i")
    idx.query(text="q" * 5000, top_k=10)
    texts = s3v.queries[0]["queryTexts"]
    assert len(texts) <= 10
    assert all(len(t["text"]) <= 1024 for t in texts)
    with pytest.raises(ValueError, match="10 full-text"):
        idx.query(text="q", fields=[f"f{i}" for i in range(11)], top_k=10)


class FakeTitan:
    """Rejects input over max_chars as Titan rejects input over 8,192 tokens."""

    def __init__(self, max_chars=None, error=None):
        self.max_chars = max_chars
        self.error = error
        self.sent = []

    def invoke_model(self, modelId, body, **kw):
        text = json.loads(body)["inputText"]
        self.sent.append(text)
        if self.error:
            raise self.error
        if self.max_chars is not None and len(text) > self.max_chars:
            raise client_error(
                "ValidationException",
                400,
                "400 Bad Request: Too many input tokens. Max input tokens: 8192, "
                f"request input token count: {len(text)}",
            )
        out = {"embedding": [0.0] * 4, "inputTextTokenCount": len(text)}
        return {"body": io.BytesIO(json.dumps(out).encode())}


def embedder(client):
    return aws.TitanEmbedder(client, "titan", TokenRateLimiter(10**9))


def test_embed_caps_characters():
    t = FakeTitan()
    embedder(t).embed("a" * 60_000)
    assert len(t.sent[0]) == EMBED_MAX_CHARS


def test_embed_halves_text_titan_rejects_for_tokens_and_counts_it():
    t = FakeTitan(max_chars=9000)
    e = embedder(t)
    assert e.embed("語" * 30_000) == [0.0] * 4
    assert len(t.sent[-1]) <= 9000
    assert e.shortened == 1


def test_embed_other_validation_errors_fail_fast():
    t = FakeTitan(error=client_error("ValidationException", 400, "Malformed input request"))
    with pytest.raises(aws.PermanentAwsError, match="Malformed"):
        embedder(t).embed("hello")
    assert len(t.sent) == 1


def test_embed_never_shortens_below_the_floor():
    t = FakeTitan(max_chars=10)
    with pytest.raises(aws.PermanentAwsError, match="Too many input tokens"):
        embedder(t).embed("語" * 30_000)
