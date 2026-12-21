from searchspike.sampling import near_duplicate_clusters, stratified_sample, stratum


def rec(i, **kw):
    r = {
        "key": f"k{i}",
        "date": 1_600_000_000 + i * 86400 * 30,
        "bulk": i % 3 == 0,
        "body": "word " * (10 + i * 7),
        "lang": "en",
        "has_attachment": False,
    }
    r.update(kw)
    return r


def test_stratum_fields():
    s = stratum(rec(1), terciles=(50, 100))
    assert s == ("2020", "person", "short", "en", "noatt")


def test_sample_is_repeatable_and_sized():
    recs = [rec(i) for i in range(300)] + [rec(1000 + i, lang="de") for i in range(5)]
    a = stratified_sample(recs, 60, seed=7)
    b = stratified_sample(recs, 60, seed=7)
    assert [r["key"] for r in a] == [r["key"] for r in b]
    assert len(a) == 60
    assert len({r["key"] for r in a}) == 60


def test_rare_strata_get_minimum():
    recs = [rec(i) for i in range(500)] + [rec(1000 + i, lang="mi") for i in range(3)]
    s = stratified_sample(recs, 50, seed=1, minimum=2)
    assert sum(r["lang"] == "mi" for r in s) >= 2


def test_skips_almost_empty_messages():
    recs = [rec(i) for i in range(50)] + [rec(999, body="hi")]
    assert all(r["key"] != "k999" for r in stratified_sample(recs, 51, seed=1))


def test_exclude_keys():
    recs = [rec(i) for i in range(40)]
    s = stratified_sample(recs, 10, seed=1, exclude={"k1", "k2"})
    assert not {"k1", "k2"} & {r["key"] for r in s}


def test_near_duplicate_clusters():
    base = " ".join(f"w{i}" for i in range(200))
    recs = [
        {"key": "a", "body": base},
        {"key": "b", "body": base + " extra"},
        {"key": "c", "body": " ".join(f"z{i}" for i in range(200))},
    ]
    clusters = near_duplicate_clusters(recs)
    assert clusters["a"] == clusters["b"] == {"a", "b"}
    assert clusters["c"] == {"c"}


def test_enron_targets_are_spread_across_mailboxes():
    recs = [
        {
            "key": f"enron:{box}/{i}",
            "set": "enron-a",
            "mailbox": box,
            "date": 1_000_000_000,
            "body": "word " * 50,
        }
        for box, n in (("big", 400), ("b", 10), ("c", 10), ("d", 10))
        for i in range(n)
    ]
    picked = stratified_sample(recs, 8, seed=1)
    assert {r["mailbox"] for r in picked} == {"big", "b", "c", "d"}
