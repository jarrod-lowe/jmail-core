import io

import pytest
from boto3.dynamodb.types import TypeSerializer
from botocore.exceptions import ClientError

import summaryspike.jmap as jmap
from summaryspike.jmap import MAX_BLOB, MAX_HEAD, JmapSource


class Aws:
    """The old system's table and blobs. Anything but a read is an AttributeError."""

    def __init__(self, items, blobs):
        ser = TypeSerializer()
        self.items = [{k: ser.serialize(v) for k, v in i.items()} for i in items]
        self.blobs, self.gets = blobs, []

    def query(self, **kw):
        pk = kw["ExpressionAttributeValues"][":pk"]["S"]
        mine = [i for i in self.items if i["pk"]["S"] == pk]
        start = int(kw.get("ExclusiveStartKey", {"n": 0})["n"])
        page = {"Items": mine[start : start + 7]}
        return page | ({"LastEvaluatedKey": {"n": start + 7}} if start + 7 < len(mine) else {})

    def scan(self, **kw):
        return {"Items": self.items}

    def get_object(self, Bucket, Key, Range, ExpectedBucketOwner):
        last = int(Range.split("-")[1])
        self.gets.append((Key, last + 1))
        return {"Body": io.BytesIO(self.blobs[Key][: last + 1])}

    def bodies(self):
        return [key for key, size in self.gets if size == MAX_BLOB]


def world(sizes, body="hello"):
    items, blobs = [], {}
    for t, n in enumerate(sizes):
        for i in range(n):
            blob = f"b{t}-{i}"
            # Its own thread ID is wrong, as the old system's often are.
            items.append(
                {
                    "pk": "ACCOUNT#a1",
                    "sk": f"EMAIL#{blob}",
                    "threadId": f"T{blob}",
                    "blobId": blob,
                    "receivedAt": f"2026-01-01T00:{i // 60:02}:{i % 60:02}Z",
                }
            )
            blobs[f"a1/{blob}"] = (
                f"From: a@x.com\nTo: b@x.com\nSubject: s{t}\nMessage-ID: <{blob}@x>\n"
                f"Date: Thu, 01 Jan 2026 00:{i // 60:02}:{i % 60:02} +0000\n"
                f"References: <b{t}-0@x>\n\n{body} number{i} \n"
            ).encode()
    return items, blobs


def source(items, blobs):
    aws = Aws(items, blobs)
    return aws, JmapSource(aws, aws, "table", "bucket", "111122223333")


def sizes(src):
    return sorted(i.size for i in src.index().values())


def test_threads_are_grouped_from_headers_not_the_old_thread_ids():
    aws, src = source(*world([1, 3, 12]))
    assert sizes(src) == [1, 3, 12]
    assert all(size == MAX_HEAD for _, size in aws.gets)
    assert {i.domain for i in src.index().values()} == {"x.com"}
    assert len(aws.gets) == 16  # listed once


def test_incomplete_items_and_other_accounts_are_skipped():
    items, blobs = world([1, 3])
    items += [{"pk": f"ACCOUNT#x{i}", "sk": f"EMAIL#{j}"} for i in range(3) for j in range(9)]
    items.append({"pk": "ACCOUNT#a1", "sk": "EMAIL#z"})
    _, src = source(items, blobs)
    assert sizes(src) == [1, 3] and src.counts["incomplete"] == 1


def test_copies_of_an_email_are_left_out():
    items, blobs = world([2])
    items.append(dict(items[0], blobId="copy", sk="EMAIL#copy"))
    blobs["a1/copy"] = blobs["a1/b0-0"]
    _, src = source(items, blobs)
    assert sizes(src) == [2] and src.counts["copies"] == 1


def test_a_thread_in_date_order():
    _, src = source(*world([3]))
    (ref,) = src.index()
    assert [m.body for m in src.load(ref).messages] == [f"hello number{i}" for i in range(3)]


def test_a_524_message_thread_is_cut_before_it_is_fetched():
    aws, src = source(*world([524], body="word " * 2000))
    (ref,) = src.index()
    t = src.load(ref)
    assert len(aws.bodies()) < 40 and t.size == 524 and t.skipped == 524 - len(t.messages)
    assert "number0" in t.messages[0].body and "number523" in t.messages[-1].body


def test_only_the_start_of_a_huge_email_is_downloaded():
    items, blobs = world([1])
    blobs["a1/b0-0"] += b"word " * 4_000_000
    aws, src = source(items, blobs)
    (ref,) = src.index()
    assert len(src.load(ref).messages[0].body) <= 200_000
    assert aws.bodies() == ["a1/b0-0"]


def test_an_email_that_cannot_be_read_is_skipped_and_counted(monkeypatch):
    _, src = source(*world([2]))
    (ref,) = src.index()
    real, calls = jmap.message_from_raw, []

    def once(raw):
        calls.append(1)
        if len(calls) == 1:
            raise ValueError("CANARY")
        return real(raw)

    monkeypatch.setattr(jmap, "message_from_raw", once)
    assert len(src.load(ref).messages) == 1 and src.counts["unreadable"] == 1


def failing(aws, code, status):
    """The first blob can't be fetched, as S3 says it."""
    real = aws.get_object

    def get_object(**kw):
        if kw["Key"] == "a1/b0-0":
            meta = {"HTTPStatusCode": status}
            raise ClientError({"Error": {"Code": code}, "ResponseMetadata": meta}, "GetObject")
        return real(**kw)

    aws.get_object = get_object


@pytest.mark.parametrize(("code", "status"), [("NoSuchKey", 404), ("InvalidRange", 416)])
def test_a_missing_or_empty_blob_is_counted_and_skipped(code, status):
    aws, src = source(*world([3, 1]))
    failing(aws, code, status)
    assert sizes(src) == [1, 2] and src.counts["unreadable"] == 1


def test_a_blob_that_goes_missing_later_is_skipped():
    aws, src = source(*world([3]))
    (ref,) = src.index()
    failing(aws, "NoSuchKey", 404)
    assert [m.body for m in src.load(ref).messages] == ["hello number1", "hello number2"]


@pytest.mark.parametrize("code", ["AccessDenied", "SlowDown", "ExpiredToken"])
def test_any_other_s3_error_stops_the_run(code):
    aws, src = source(*world([3]))
    failing(aws, code, 403)
    with pytest.raises(ClientError):
        src.index()
