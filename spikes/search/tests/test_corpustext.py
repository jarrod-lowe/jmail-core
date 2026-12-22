"""The near-linear M3 case builder finds exactly what the old scans found:
the same cases, holders and hits, in the same order (tests/legacy_m3.py is
the old code)."""

from types import SimpleNamespace

import pytest
from datasketch import MinHash

from searchspike import evaluate, sampling
from searchspike.corpustext import CorpusText
from searchspike.highlight import stem_set, tokens
from searchspike.metadata import indexed_view
from tests import legacy_m3, synthcorpus


def ctx(seed):
    return SimpleNamespace(cfg=SimpleNamespace(seed=seed))


@pytest.fixture(scope="module")
def small():
    return [indexed_view(r) for r in synthcorpus.personal(200, seed=3) + synthcorpus.needles()]


@pytest.mark.parametrize("seed", [1, 2])
def test_m3_cases_match_the_old_scans_on_a_generated_corpus(small, seed):
    want = dict(evaluate.M3_WANT)
    new = evaluate.m3_cases(ctx(seed), small, want, set(), seed_offset=3)
    assert new == legacy_m3.m3_cases(ctx(seed), small, want, set(), seed_offset=3)
    assert {c: len(v) for c, v in new.items()} == want  # every class was exercised


def test_m3_cases_match_with_targets_excluded(small):
    first = evaluate.m3_cases(ctx(1), small, dict(evaluate.M3_WANT), set(), seed_offset=3)
    used = {c["target"] for items in first.values() for c in items}
    want = {"rare_word": 50, "phrase": 30, "email": 30}
    new = evaluate.m3_cases(ctx(1), small, want, used, seed_offset=4)
    assert new == legacy_m3.m3_cases(ctx(1), small, want, used, seed_offset=4)
    assert not used & {c["target"] for items in new.values() for c in items}


def rec(i, body, subject="note"):
    return {
        "key": f"jmap:{i}",
        "set": "jmap",
        "subject": subject,
        "body": body,
        "from": "a@example.com",
        "date": 1_700_000_000,
    }


COMMON = " ".join(["alpha beta gamma delta"] * 5)


def edge_corpus():
    """Phrases and addresses found only as substrings, across word edges."""
    bodies = [
        f"{COMMON} sigma omega. Write to bob@mail.example.com today.",
        f"{COMMON} xsigma omegax, see com@mail.example.org and jimbob@mail.example.com.",
        f"{COMMON} sigma omegas from Bob@Mail.example.com and x@y.com@mail.example.com",
        f"{COMMON} other words; bob@mail.example.co and bob@mail-example.com",
        f"{COMMON} sigmaomega, sigma-omega and Sigma Omega and kiwizzle",
        f"{COMMON} quantumfoo stuff and kiwizzle again",
        *(f"{COMMON} common phrase {i} sigma omega text" for i in range(25)),
    ]
    return [rec(i, b) for i, b in enumerate(bodies)]


def test_phrase_holders_are_found_as_substrings_of_the_joined_words():
    recs = edge_corpus()
    text = CorpusText(recs, [])
    joined = [" ".join(evaluate._words(r["body"])) for r in recs]
    for a, b in [("sigma", "omega"), ("delta", "sigma"), ("delta", "alpha"), ("text", "alpha")]:
        if a not in text.vocab or b not in text.vocab:
            continue
        holders = [r["key"] for r, j in zip(recs, joined, strict=True) if f"{a} {b}" in j]
        got = text.phrase_holders(a, b, most=len(recs))
        assert got == holders
        assert text.phrase_holders(a, b, most=0) == (None if holders else [])


@pytest.mark.parametrize(
    "addr",
    [
        "bob@mail.example.com",
        "com@mail.example.org",
        "x@y.com",
        "bob@mail.example.co",
        "b@mail.example.c",
        "ob@mail-example.com",
        "nobody@nowhere.example",
    ],
)
def test_address_holders_are_found_as_substrings_of_the_body(addr):
    recs = edge_corpus()
    text = CorpusText(recs, [])
    assert text.address_holders(addr) == [r["key"] for r in recs if addr in r["body"]]


def test_doc_freq_and_unique_words_match_the_plain_counts():
    recs = edge_corpus()
    needles = [rec(99, "kiwizzle quantumfoo", subject="needle")]
    text = CorpusText(recs, needles)
    df = legacy_m3.doc_freq(recs + needles)
    assert {w: text.df(w) for w in df} == dict(df)
    assert text.df("absent") == 0
    for i, r in enumerate(recs):
        words = set(evaluate._words(r["subject"] + " " + r["body"]))
        assert text.unique_words(i, longer_than=4) == sorted(
            w for w in words if df[w] == 1 and len(w) > 4
        )
        assert all(text.has(i, w) for w in words)
        assert not text.has(i, "absent")


def test_minhash_batches_hash_as_single_updates_did(small):
    for r in small[:20]:
        one = MinHash(num_perm=128, seed=1)
        for sh in sampling._shingles(r["body"]):
            one.update(sh.encode())
        batch = MinHash(num_perm=128, seed=1)
        batch.update_batch([sh.encode() for sh in sampling._shingles(r["body"])])
        assert (one.hashvalues == batch.hashvalues).all()


def test_stem_set_is_the_highlighters_stems(small):
    for r in small[:20]:
        assert stem_set(r["body"]) == {t.stem for t in tokens(r["body"])}


@pytest.mark.parametrize("seed", [1, 2, 3])
def test_m3_cases_match_the_old_scans_on_the_edge_cases(seed):
    recs = [indexed_view(r) for r in edge_corpus()]
    want = {"rare_word": 5, "phrase": 5, "email": 12}
    new = evaluate.m3_cases(ctx(seed), recs, want, set(), seed_offset=3)
    assert new == legacy_m3.m3_cases(ctx(seed), recs, want, set(), seed_offset=3)
    assert new["email"] and new["phrase"] and new["rare_word"]
