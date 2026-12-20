from searchspike.mime import parse_message
from searchspike.records import enron_record, enron_thread_id, jmap_record, needle_record

RAW = (
    b"From: Sam <sam@example.com>\r\nTo: jo@example.org\r\nSubject: Re: Lease B-213\r\n"
    b"Date: Tue, 04 Mar 2025 10:00:00 +1300\r\n\r\nSee attached.\r\n> old\r\n"
)


def test_jmap_record_maps_keywords_and_mailboxes():
    meta = {
        "emailId": "e1",
        "threadId": "T9",
        "mailboxIds": {"mb-inbox": True, "mb-x": True},
        "keywords": {"$seen": True},
        "receivedAt": "2025-03-04T00:00:00Z",
    }
    r = jmap_record(meta, parse_message(RAW))
    assert r["key"] == "jmap:e1"
    assert r["set"] == "jmap"
    assert r["labels"] == ["mb-inbox", "mb-x"]
    assert r["read"] is True and r["flagged"] is False
    assert r["threadId"] == "T9"
    assert r["date"] == 1741046400  # receivedAt, not Date:
    assert r["from"] == "sam@example.com" and r["to"] == ["jo@example.org"]
    assert "b213" in r["codes"].split()
    assert "old" not in r["embed_text"] and "Sam" in r["embed_text"]


def test_jmap_record_flagged_and_missing_received():
    meta = {"emailId": "e2", "keywords": {"$flagged": True}, "mailboxIds": {}}
    r = jmap_record(meta, parse_message(RAW))
    assert r["flagged"] is True and r["read"] is False
    assert r["date"] == 1741035600  # falls back to Date:


def test_enron_record():
    raw = (
        b"From: phillip.allen@enron.com\r\nTo: tim.belden@enron.com\r\n"
        b"Subject: RE: Gas deal 123456\r\nDate: Mon, 14 May 2001 16:39:00 -0700\r\n\r\nok"
    )
    r = enron_record(
        "allen-p",
        "sent_items",
        "maildir/allen-p/sent_items/1.",
        parse_message(raw),
        set_name="enron-a",
    )
    assert r["key"] == "enron:allen-p/sent_items/1."
    assert r["labels"] == ["allen-p/sent_items"]  # a mailbox's folder is filterable
    assert r["set"] == "enron-a"
    assert r["type"] in ("email", "rss")
    assert r["threadId"] == enron_thread_id(
        "Gas deal 123456", ["tim.belden@enron.com", "phillip.allen@enron.com"]
    )


def test_thread_id_normalises_subject_and_participants():
    assert enron_thread_id("RE: Fwd: Hello", ["b", "a"]) == enron_thread_id("hello", ["a", "b"])


def test_needle_record():
    n = {
        "key": "needle:0001",
        "class": "codes",
        "subject": "Ref B-213",
        "body": "Ref: B-213.",
        "from": "a@example.com",
        "from_name": "A",
        "to": [],
        "date": 1,
        "labels": ["needles"],
        "read": True,
        "flagged": False,
        "lang": "en",
        "type": "email",
        "query": "B-213",
        "unique": "B-213",
    }
    r = needle_record(n)
    assert r["set"] == "needles" and "b213" in r["codes"]
    assert r["threadId"] == "needle:0001"
