"""Metadata mapping and S3 Vectors limits (written before searchspike.metadata)."""

import pytest

from searchspike.metadata import (
    FILTERABLE_LIMIT,
    MAX_CONDITIONS,
    NON_FILTERABLE_KEYS,
    TEXT_SEARCH_CONFIG,
    TOTAL_LIMIT,
    FilterTooLarge,
    check_filter,
    count_conditions,
    filterable_size,
    person_filter,
    to_vector_metadata,
    total_size,
)


def record(**kw):
    base = {
        "key": "jmap:e1",
        "type": "email",
        "from": "sam@example.com",
        "from_name": "Sam",
        "to": ["jo@example.org"],
        "date": 1741035600,
        "labels": ["inbox"],
        "read": True,
        "flagged": False,
        "threadId": "t1",
        "subject": "Plumber quote",
        "body": "The quote is $250.",
        "codes": "250 25000",
    }
    base.update(kw)
    return base


def test_mapping_matches_plan_table():
    md = to_vector_metadata(record())
    assert md["type"] == "email"
    assert md["from"] == "sam@example.com"
    assert md["to"] == ["jo@example.org"]
    assert md["date"] == 1741035600
    assert md["labels"] == ["inbox"]
    assert md["read"] is True and md["flagged"] is False
    assert md["threadId"] == "t1"
    assert md["subject"] == "Plumber quote"
    assert md["body_en"] == md["body_std"] == "The quote is $250."
    assert md["codes"] == "250 25000"
    assert md["from_display"] == "Sam"


def test_non_filterable_and_text_config():
    assert set(NON_FILTERABLE_KEYS) == {"body_en", "body_std", "codes", "from_display"}
    assert len(NON_FILTERABLE_KEYS) <= 10
    cfg = {c["metadataKey"]: c.get("language") for c in TEXT_SEARCH_CONFIG}
    assert cfg == {
        "subject": "en",
        "body_en": "en",
        "body_std": None,
        "codes": None,
        "from_display": None,
    }
    assert len(TEXT_SEARCH_CONFIG) <= 10


def test_empty_values_are_omitted_not_sent_empty():
    md = to_vector_metadata(record(to=[], labels=[], codes="", from_name="", date=None))
    for k in ("to", "labels", "codes", "from_display", "date"):
        assert k not in md


def test_body_truncated_to_32kb_on_utf8_boundary():
    md = to_vector_metadata(record(body="é" * 40000))
    assert len(md["body_en"].encode()) <= 32 * 1024
    md["body_en"].encode().decode()  # still valid


def test_long_subject_capped_at_2kb():
    md = to_vector_metadata(record(subject="x" * 5000))
    assert len(md["subject"].encode()) <= 2048


def test_huge_recipient_list_trimmed_to_40kb_filterable():
    many = [f"person{i:05d}@a-rather-long-domain-name.example.com" for i in range(3000)]
    md = to_vector_metadata(record(to=many))
    assert filterable_size(md) <= FILTERABLE_LIMIT
    assert 0 < len(md["to"]) < 3000
    assert md["to"] == many[: len(md["to"])]


def test_total_size_under_100kb():
    md = to_vector_metadata(record(body="w " * 60000, codes="c " * 60000))
    assert total_size(md) <= TOTAL_LIMIT


def test_count_conditions_by_operator_and_by_value():
    f = {"$and": [{"from": {"$in": ["a", "b", "c"]}}, {"date": {"$gte": 1, "$lt": 2}}]}
    assert count_conditions(f, mode="operator") == 3
    assert count_conditions(f, mode="value") == 5


def test_check_filter_limit():
    ok = {"from": {"$in": [f"a{i}" for i in range(100)]}}
    check_filter(ok, mode="value")
    with pytest.raises(FilterTooLarge):
        check_filter({"from": {"$in": [f"a{i}" for i in range(MAX_CONDITIONS + 1)]}}, mode="value")


def test_person_filter_matches_from_or_to_across_types():
    f = person_filter(["sam@example.com", "feed:sam-blog"])
    assert f == {
        "$or": [
            {"from": {"$in": ["sam@example.com", "feed:sam-blog"]}},
            {"to": {"$in": ["sam@example.com", "feed:sam-blog"]}},
        ]
    }


def test_forty_address_person_fits():
    addrs = [f"a{i}@x.com" for i in range(40)]
    check_filter(person_filter(addrs), mode="operator")
    check_filter(person_filter(addrs), mode="value")
