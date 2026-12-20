import pytest

from searchspike.groundtruth import GroundTruth, filter_to_sql


def recs():
    return [
        {
            "key": "a",
            "type": "email",
            "from": "sam@x.com",
            "to": ["jo@x.com"],
            "date": 100,
            "labels": ["inbox"],
            "read": True,
            "flagged": False,
            "threadId": "t1",
            "subject": "s",
        },
        {
            "key": "b",
            "type": "rss",
            "from": "feed:blog",
            "to": [],
            "date": 200,
            "labels": ["feeds"],
            "read": False,
            "flagged": True,
            "threadId": "t2",
            "subject": "s",
        },
        {
            "key": "c",
            "type": "email",
            "from": "jo@x.com",
            "to": ["sam@x.com", "z@x.com"],
            "date": 300,
            "labels": ["inbox", "work"],
            "read": False,
            "flagged": False,
            "threadId": "t1",
            "subject": "s",
        },
    ]


@pytest.fixture
def gt():
    g = GroundTruth()
    g.load(recs())
    return g


@pytest.mark.parametrize(
    "flt,expected",
    [
        ({"type": "rss"}, {"b"}),
        ({"type": {"$eq": "email"}}, {"a", "c"}),
        ({"type": {"$ne": "email"}}, {"b"}),
        ({"from": {"$in": ["sam@x.com", "feed:blog"]}}, {"a", "b"}),
        ({"from": {"$nin": ["sam@x.com"]}}, {"b", "c"}),
        ({"to": "sam@x.com"}, {"c"}),
        ({"to": {"$in": ["jo@x.com", "z@x.com"]}}, {"a", "c"}),
        ({"labels": "work"}, {"c"}),
        ({"date": {"$gte": 200, "$lt": 300}}, {"b"}),
        ({"date": {"$gt": 100, "$lte": 300}}, {"b", "c"}),
        ({"read": False, "flagged": True}, {"b"}),
        ({"$and": [{"type": "email"}, {"read": False}]}, {"c"}),
        ({"$or": [{"from": {"$in": ["jo@x.com"]}}, {"to": {"$in": ["jo@x.com"]}}]}, {"a", "c"}),
        ({"labels": {"$exists": True}}, {"a", "b", "c"}),
    ],
)
def test_filters(gt, flt, expected):
    assert gt.matching(flt) == expected


def test_rejects_unknown_key_and_operator():
    with pytest.raises(ValueError):
        filter_to_sql({"nope; drop": 1})
    with pytest.raises(ValueError):
        filter_to_sql({"date": {"$regex": "x"}})


def test_satisfies(gt):
    assert gt.satisfies("a", {"labels": "inbox"})
    assert not gt.satisfies("b", {"labels": "inbox"})
