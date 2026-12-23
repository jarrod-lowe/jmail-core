"""Metadata mapping and S3 Vectors limits (written before searchspike.metadata)."""

import json

import pytest
from hypothesis import given, settings
from hypothesis import strategies as st

from searchspike.config import S3V_METADATA_FILTERABLE_BYTES, S3V_METADATA_TOTAL_BYTES
from searchspike.metadata import (
    BODY_LIMIT,
    FILTERABLE_LIMIT,
    MAX_CONDITIONS,
    METADATA_MARGIN,
    NON_FILTERABLE_KEYS,
    TEXT_SEARCH_CONFIG,
    TOTAL_LIMIT,
    FilterTooLarge,
    check_filter,
    count_conditions,
    filterable_size,
    indexed_text,
    indexed_view,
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
    routed = {"body_de", "body_fr", "body_es", "body_ja"}
    assert set(NON_FILTERABLE_KEYS) == {"body_en", "body_std", "codes", "from_display"} | routed
    assert len(NON_FILTERABLE_KEYS) <= 10
    cfg = {c["metadataKey"]: c.get("language") for c in TEXT_SEARCH_CONFIG}
    assert cfg == {
        "subject": "en",
        "body_en": "en",
        "body_std": None,
        "codes": None,
        "from_display": None,
        "body_de": "de",
        "body_fr": "fr",
        "body_es": "es",
        "body_ja": "ja",
    }
    # Ten full-text fields at most, and M9 adds one more to the loaded index.
    assert len(TEXT_SEARCH_CONFIG) + 1 <= 10


def test_language_routing_copies_the_body_to_its_language_field():
    md = to_vector_metadata(record(body="Bitte überweisen Sie den Betrag.", lang="de"))
    assert md["body_de"] == md["body_en"] == md["body_std"]
    assert not any(
        k.startswith("body_") and k not in ("body_en", "body_std", "body_de") for k in md
    )
    for lang in ("en", "mi", "nl", None):  # no field of their own: English and standard
        md = to_vector_metadata(record(lang=lang))
        assert {k for k in md if k.startswith("body_")} == {"body_en", "body_std"}


def test_a_routed_body_is_cut_with_the_others_to_fit():
    md = to_vector_metadata(record(body="wort " * 40_000, lang="de"))
    assert total_size(md) <= TOTAL_LIMIT
    assert md["body_de"] == md["body_en"]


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


# --- the indexed projection: the only text ground truth and queries may use ---

PAST_CUTOFF = "w " * (BODY_LIMIT // 2) + "zebrafinch"


def test_indexed_view_is_what_the_index_stores():
    rec = record(body=PAST_CUTOFF, subject="s" * 5000, from_name="n" * 5000)
    md = to_vector_metadata(rec)
    view = indexed_view(rec)
    assert view["body"] == md["body_en"] == md["body_std"]
    assert view["subject"] == md["subject"]
    assert view["codes"] == md["codes"]
    assert view["from_name"] == md["from_display"]
    assert "zebrafinch" not in view["body"]
    assert "zebrafinch" not in indexed_text(rec)
    assert view["key"] == rec["key"]  # everything else carried over


def test_indexed_view_keeps_only_the_recipients_that_fit():
    many = [f"person{i:05d}@example.com" for i in range(3000)]
    view = indexed_view(record(to=many))
    assert view["to"] == to_vector_metadata(record(to=many))["to"]
    assert len(view["to"]) < len(many)


def test_indexed_view_of_a_sparse_record():
    view = indexed_view({"key": "k"})
    assert view["body"] == view["subject"] == view["codes"] == view["from_name"] == ""
    assert view["to"] == []


@given(st.text(max_size=200), st.integers(min_value=0, max_value=40000))
@settings(max_examples=25, deadline=None)
def test_indexed_view_is_idempotent(subject, pad):
    rec = record(subject=subject, body="é" * pad + " tail", codes="c " * (pad // 4))
    once = indexed_view(rec)
    assert indexed_view(once) == once


def test_index_layout_within_documented_limits():
    from searchspike.config import (
        S3V_MAX_NON_FILTERABLE_KEYS,
        S3V_MAX_TEXT_FIELDS,
        S3V_TEXT_FIELD_MAX_BYTES,
    )
    from searchspike.metadata import BODY_LIMIT

    assert len(NON_FILTERABLE_KEYS) <= S3V_MAX_NON_FILTERABLE_KEYS
    assert len(TEXT_SEARCH_CONFIG) <= S3V_MAX_TEXT_FIELDS
    assert BODY_LIMIT <= S3V_TEXT_FIELD_MAX_BYTES


def _json_bytes(md):
    return len(json.dumps(md, ensure_ascii=False, separators=(",", ":")).encode())


def test_a_full_chunk_zero_fits_aws_limits_as_serialised_json():
    # A real stage 1 record was cut to exactly 100 KiB by the old count (key
    # bytes plus value JSON), which leaves out each key's quotes, colon and
    # comma. AWS then rejected chunk 0 at 102,502 bytes of JSON. Count the
    # serialised object, and keep a margin since AWS doesn't document its count.
    many = [f"person{i:05d}@a-rather-long-domain-name.example.com" for i in range(3000)]
    rec = record(
        body="w " * 60000, codes="c " * 60000, to=many, labels=[f"l{i}" for i in range(50)]
    )
    md = to_vector_metadata(rec, chunk=0, kind="body", text=True)
    assert _json_bytes(md) <= S3V_METADATA_TOTAL_BYTES - METADATA_MARGIN
    filterable = {k: v for k, v in md.items() if k not in NON_FILTERABLE_KEYS}
    assert _json_bytes(filterable) <= S3V_METADATA_FILTERABLE_BYTES - METADATA_MARGIN


def test_size_counts_match_serialised_json():
    md = to_vector_metadata(record(), chunk=3, kind="body", text=False)
    assert total_size(md) == _json_bytes(md)
