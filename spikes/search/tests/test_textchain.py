"""Parity of textchain.py with jmap-service-libs textproc/chain.

The golden cases in tests/golden/textchain/ are copied unchanged from the
library's textproc/chain/testdata (its encoding and invalid-charset cases are
left out: records reach the chain already decoded). The other cases are taken
from the Go unit tests of each stage, named after the Go test they come from.
"""

import itertools
import json
from pathlib import Path

import pytest

from searchspike import textchain as tc

GOLDEN = Path(__file__).parent / "golden" / "textchain"


@pytest.mark.parametrize("case", sorted(p.name for p in GOLDEN.iterdir()))
def test_golden_cases_match_the_go_chain(case):
    text = (GOLDEN / case / "input.txt").read_text()
    want = json.loads((GOLDEN / case / "expected.json").read_text())
    assert tc.slices(text, elide_mode="exact") == want
    assert tc.slices(text, elide_mode="fixed") == want  # no golden case hits a Go quirk


def test_large_email_body_overlaps_two_paragraphs():
    text = (GOLDEN / "large_email_body" / "input.txt").read_text()
    got = tc.slices(text)
    assert len(got) == 7
    for a, b in itertools.pairwise(got):
        assert b[:2] == a[-2:]
        assert sum(map(len, a)) <= tc.CHAR_LIMIT


# --- htmlstrip (htmlstrip_test.go) ---


@pytest.mark.parametrize(
    ("html", "want"),
    [
        ("<p>Hello <b>world</b></p>", "Hello world"),  # TestStripBasicHTML
        ('<img src="x.jpg" alt="Photo">', "Photo"),  # TestImgAltText
        ("<p>Hello</p><script>alert('bad');</script><p>World</p>", "Hello\nWorld"),
        ("<p>Para1</p><p>Para2</p>", "Para1\nPara2"),  # TestBlockElementSpacing
        ('<a href="https://example.com">Click here</a>', "Click here"),
        ("<b>unclosed text", "unclosed text"),  # TestMalformedHTML
        ("Hello <p>World</p>", "Hello World"),  # TestMixedContent
        ("Price: $5 < $10", "Price: $5 < $10"),  # TestAngleBracketsNotTags
        ("<table><tr><td>Cell 1</td><td>Cell 2</td></tr></table>", "Cell 1\tCell 2"),
        (
            "<table><tr><th>Name</th><td>Value</td><th>Another</th></tr></table>",
            "Name\tValue\tAnother",
        ),
        ("<table><tr><td>Cell 1</td><td></td><td>Cell 3</td></tr></table>", "Cell 1\t\tCell 3"),
        (
            "<table><tr><td><b>Bold</b> text</td><td><i>Italic</i></td></tr></table>",
            "Bold text\tItalic",
        ),
        ("hello world", "hello world"),  # TestNextSingleBlock
        ("", ""),
        ("a<br/>b<hr/>c", "a\nb\nc"),
        ("a &amp; b\r\nc", "a & b\nc"),  # entities unescaped, newlines as Go's Text()
    ],
)
def test_html_strip(html, want):
    assert tc.html_strip(html) == want


def test_html_strip_partial_tag_keeps_the_text_before_it():
    assert tc.html_strip("some <b text").startswith("some")  # TestPartialTags


# --- elider (elider_test.go) ---


@pytest.mark.parametrize("mode", ["exact", "fixed"])
@pytest.mark.parametrize(
    ("text", "want"),
    [
        ("Check https://api.github.com/repos/1234?token=abc#section", "Check api.github.com"),
        ("Visit http://example.com/path?id=123", "Visit example.com"),
        (
            "Important text\nOn Jan 1, 2024, John Doe wrote:\nThis is quoted\nEnd of message",
            "Important text",
        ),
        ("Message body\n--\nJohn Doe\njohn@example.com", "Message body"),
        ("Your ID is 550e8400-e29b-41d4-a716-446655440000", "Your ID is"),
        ("Key: 0123456789abcdef0123456789abcdef", "Key:"),
        ("Running version v1.2.3 of the app", "Running version of the app"),
        ("> This is quoted text\nNormal text", "Normal text"),
        (
            "> First quoted line\n> Second quoted line\n> Third quoted line\nNormal text",
            "Normal text",
        ),
        (
            "Before quotes\n> This is quoted\n> Also quoted\nAfter quotes",
            "Before quotes\nAfter quotes",
        ),
        ("Normal\n> Quoted with spaces   \nMore normal", "Normal\nMore normal"),
        ("Hi\n-----Original Message-----\nold", "Hi"),
        ("Hi\nFrom: a@example.com\nold", "Hi"),
    ],
)
def test_elide_go_cases(mode, text, want):
    assert tc.elide(text, mode) == want


@pytest.mark.parametrize(
    ("text", "exact", "fixed"),
    [
        # Markers are checked at every character in Go, not at line starts.
        ("Send it To: me today\nmore", "Send it", "Send it To: me today\nmore"),
        ("if a > b then\nok", "if a ok", "if a > b then\nok"),
        ("see foo--\nbar", "see foo", "see foo--\nbar"),
        # The word after a URL ended by a space is dropped; a URL at the end loses its domain.
        (
            "see https://example.com now please",
            "see example.com please",
            "see example.com now please",
        ),
        ("go to https://example.com", "go to", "go to example.com"),
        # Non-words are matched mid-word, and eat the line break after them.
        ("dev1 build", "debuild", "dev1 build"),
        ("id deadbeefdeadbeef1\n\nNext", "id Next", "id \n\nNext"),
    ],
)
def test_elide_exact_keeps_go_quirks_and_fixed_follows_the_intent(text, exact, fixed):
    assert tc.elide(text, "exact") == exact
    assert tc.elide(text, "fixed") == fixed


def test_elide_off_keeps_everything():
    text = "Hi\n> quoted\nOn Mon, Bob wrote:\nold https://x.example/a"
    assert tc.elide(text, "off") == text


def test_elide_rejects_an_unknown_mode():
    with pytest.raises(ValueError):
        tc.elide("x", "loose")


# --- chunker (chunker_test.go) ---


@pytest.mark.parametrize(
    ("text", "want"),
    [
        ("Para1\n\nPara2\n\nPara3", ["Para1", "Para2", "Para3"]),
        ("Para1\r\n\r\nPara2", ["Para1", "Para2"]),
        ("Para1\n---\nPara2\n***\nPara3", ["Para1", "Para2", "Para3"]),
        ("  Para1  \n\n  Para2  ", ["Para1", "Para2"]),
        ("Para1\n\n\n\nPara2", ["Para1", "Para2"]),
        ("Para1\n" + "\nPara2", ["Para1", "Para2"]),  # TestBoundarySplitAcrossBlocks
        ("Para1", ["Para1"]),
        ("", []),
        ("a\u00a0\n\n\u3000b", ["a", "b"]),  # Go's TrimSpace trims Unicode spaces
    ],
)
def test_paragraphs(text, want):
    assert tc.paragraphs(text) == want


# --- splitter (splitter_test.go) ---


@pytest.mark.parametrize(
    ("chunks", "limit", "want"),
    [
        (["small chunk", "another small"], 1000, ["small chunk", "another small"]),
        (["First sentence. Second sentence."], 20, ["First sentence.", "Second sentence."]),
        (["one two three four"], 10, ["one two", "three four"]),
        (["longwordwithoutspaces"], 10, ["longwordwi", "thoutspaces"]),
        (["This is slightly over the limit"], 15, ["This is", "slightly over the limit"]),
        (["", "valid", ""], 1000, ["valid"]),
        (["日本語です。英語です。"], 5, ["日本語です", "。英語です。"]),
        (["日本語文字列です"], 5, ["日本語文字", "列です"]),
    ],
)
def test_split(chunks, limit, want):
    assert tc.split(chunks, limit) == want


def test_split_keeps_splitting_past_twice_the_limit():
    got = tc.split(["verylongwordexceedinglimit"], 5)  # TestOversizedContent
    assert len(got) >= 2 and all(len(x) <= 10 for x in got)


def test_split_at_the_default_limit_is_per_paragraph_not_per_body():
    body = ["word " * 30_000]  # 150,000 characters in one paragraph
    got = tc.split(body)
    assert len(got) == 2 and len(got[0]) <= tc.SPLIT_LIMIT


# --- combiner (combiner_test.go) ---


def _sizes(slices):
    return [[len(c) for c in s] for s in slices]


def test_combine_basic_accumulation():
    assert _sizes(tc.combine(["a" * 100] * 3)) == [[100, 100, 100]]


def test_combine_respects_the_limit_with_overlap_one():
    got = tc.combine(["x" * 1500] * 3, 4000, 1)
    assert _sizes(got) == [[1500, 1500], [1500, 1500]]


def test_combine_overlaps_the_last_two():
    chunks = [chr(ord("A") + i) + "x" * 499 for i in range(14)]
    got = tc.combine(chunks, 4000, 2)
    assert [[c[0] for c in s] for s in got] == [list("ABCDEFGH"), list("GHIJKLMN")]


def test_combine_progress_guarantee_drops_overlap_it_cannot_keep():
    got = tc.combine(["x" * 1000] * 7, 3000, 5)
    assert _sizes(got) == [[1000] * 3, [1000] * 3, [1000]]


def test_combine_single_chunk_over_the_limit_is_its_own_slice():
    assert _sizes(tc.combine(["x" * 5000], 4000, 1)) == [[5000]]


def test_combine_eof_returns_the_rest():
    assert _sizes(tc.combine(["x" * 500] * 5, 4000, 2)) == [[500] * 5]


def test_combine_no_overlap():
    got = tc.combine(["abcde", "fghij", "klmno"], 10, 0)
    assert got == [["abcde", "fghij"], ["klmno"]]


def test_combine_empty():
    assert tc.combine([]) == []


def test_combine_keeps_contents():
    got = tc.combine(["hello world", "foo bar baz", "qux quux"], 1000, 1)
    assert got == [["hello world", "foo bar baz", "qux quux"]]
