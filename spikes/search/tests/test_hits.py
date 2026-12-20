"""M4: which near-duplicate cluster members count as a hit (plan, M4 sampling)."""

import time

import pytest

from searchspike.hits import accepted_hits, identifying_parts


def epoch(d):
    return int(time.mktime(time.strptime(d, "%Y-%m-%d")))


def receipt(key, order, sender="orders@shop.example", date="2025-03-10", labels=("inbox",)):
    return {
        "key": key,
        "subject": "Your order has shipped",
        "body": f"Thanks for shopping. Order {order} is on its way to you.",
        "from": sender,
        "to": ["me@example.com"],
        "date": epoch(date),
        "labels": list(labels),
    }


CLUSTER = [
    receipt("t", "113-4829301-2217465"),
    receipt("a", "113-0000001-1111111"),
    receipt("b", "113-4829301-2217465"),  # same order number (a resend)
]


@pytest.mark.parametrize(
    "query,parts",
    [
        ("order 113-4829301-2217465", ["113-4829301-2217465"]),
        ("flight NZ0103 tomorrow", ["nz0103"]),
        ("jane.doe+billing@example.co.nz invoice", ["jane.doe+billing@example.co.nz"]),
        ('"kitchen tap" quote', ["kitchen tap"]),
        ("$1,250.00 refund", ["1,250.00"]),
        ("plumber quote kitchen", []),
    ],
)
def test_identifying_parts(query, parts):
    assert identifying_parts(query) == parts


def test_templated_receipts_differing_by_order_number():
    q = {"query": "shipped order 113-4829301-2217465", "style": "keyword", "target": "t"}
    assert accepted_hits(q, CLUSTER) == ["b", "t"]


def test_codes_style_counts_only_the_target():
    q = {"query": "113-4829301-2217465", "style": "codes", "target": "t"}
    assert accepted_hits(q, CLUSTER) == ["t"]


def test_code_matches_across_separators():
    q = {"query": "order 11348293012217465", "style": "keyword", "target": "t"}
    assert accepted_hits(q, CLUSTER) == ["b", "t"]


def test_no_identifying_parts_accepts_the_whole_cluster():
    q = {"query": "shop delivery update", "style": "paraphrase", "target": "t"}
    assert accepted_hits(q, CLUSTER) == ["a", "b", "t"]


def test_quoted_phrase_must_appear():
    cluster = [dict(CLUSTER[0], body="the kitchen tap"), dict(CLUSTER[1], body="the bath tap")]
    q = {"query": '"kitchen tap"', "style": "keyword", "target": "t"}
    assert accepted_hits(q, cluster) == ["t"]


@pytest.mark.parametrize(
    "member,accepted",
    [
        (receipt("m", "x"), True),
        (receipt("m", "x", sender="other@shop.example"), False),
        (receipt("m", "x", date="2025-06-01"), False),
        (receipt("m", "x", labels=("archive",)), False),
    ],
)
def test_structured_filters_must_hold(member, accepted):
    q = {
        "query": "shipped",
        "style": "filters",
        "target": "t",
        "filters": {
            "person": "orders@shop.example",
            "after": "2025-02-01",
            "before": "2025-04-30",
            "label": "inbox",
        },
    }
    got = accepted_hits(q, [CLUSTER[0], member])
    assert ("m" in got) is accepted
    assert "t" in got


def test_target_always_counts_even_if_check_is_strict():
    q = {"query": "order 999", "style": "keyword", "target": "t"}
    assert accepted_hits(q, CLUSTER) == ["t"]


def test_cluster_member_matching_only_past_the_indexed_cutoff_is_not_a_hit():
    from searchspike.metadata import BODY_LIMIT

    member = receipt("b", "000")
    member["body"] = "w " * (BODY_LIMIT // 2) + "Order 113-4829301-2217465"
    q = {"query": "order 113-4829301-2217465", "style": "keyword", "target": "t"}
    assert accepted_hits(q, [CLUSTER[0], member]) == ["t"]
