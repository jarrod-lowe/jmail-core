import json
from collections import Counter
from pathlib import Path

from searchspike.codes import extract_codes
from searchspike.needles import generate_needles

ROOT = Path(__file__).resolve().parent.parent


def test_deterministic_and_sized():
    a = generate_needles(seed=1)
    assert a == generate_needles(seed=1)
    assert 950 <= len(a) <= 1050
    assert len({n["key"] for n in a}) == len(a)


def test_classes_cover_m3_and_m2():
    counts = Counter(n["class"] for n in generate_needles(seed=1))
    assert counts["codes"] >= 50
    assert counts["email"] >= 30
    assert counts["non_english"] >= 30
    assert counts["stemming"] >= 20
    assert counts["person_rss"] >= 2
    langs = {n["lang"] for n in generate_needles(seed=1) if n["class"] == "non_english"}
    assert {"mi", "de", "ja", "fr"} <= langs


def test_each_needle_has_a_query_found_in_its_text():
    for n in generate_needles(seed=1):
        text = (n["subject"] + " " + n["body"]).lower()
        if n["class"] == "stemming":
            assert n["query"].lower() not in text.split()
        elif n["class"] in ("codes", "email"):
            assert n["query"].lower() in text or n["query"].lower() in extract_codes(text)
        else:
            assert n["query"].lower() in text, n


def test_needles_have_only_reserved_domains():
    for n in generate_needles(seed=1):
        for addr in [n["from"], *n["to"]]:
            assert addr.startswith("feed:") or addr.endswith(
                (".example", "example.com", "example.org", "example.net", "example.co.nz")
            ), addr


def test_committed_file_matches_generator():
    committed = json.loads((ROOT / "needles.json").read_text())
    assert committed == generate_needles(seed=20261221)


def test_no_needle_holds_another_needles_unique_string():
    """A needle's unique word, code or address appears in no other needle, so
    a wrong needle can't answer its query. Shared senders are allowed: the
    person check (M2) compares exact keys and its ground truth, and the
    committed needle:0664 is an ordinary needle from the person's address."""
    committed = json.loads((ROOT / "needles.json").read_text())
    text = {n["key"]: f"{n['subject']} {n['body']}".lower() for n in committed}
    for n in committed:
        u = n["unique"].lower()
        assert [k for k, t in text.items() if u in t] == [n["key"]], n["key"]
