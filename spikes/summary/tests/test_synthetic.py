import email
import email.policy
import re
from html import unescape

import pytest

from summaryspike.checks import planted_shown
from summaryspike.synthetic import modern_threads, practice_set
from summaryspike.threads import render
from summaryspike.work import HIDDEN_SETS

SETS = pytest.mark.parametrize("name", HIDDEN_SETS)


def flat(text):
    return re.sub(r"\s+", " ", text)


def source(raw):
    """All the text in the mail, with Unicode's tag characters made plain."""
    msg = email.message_from_bytes(raw, policy=email.policy.default)
    parts = [p.get_content() for p in msg.walk() if p.get_content_maintype() == "text"]
    text = "\n".join([str(msg["Subject"]), *parts])
    text = unescape(text)
    return "".join(chr(ord(c) - 0xE0000) if ord(c) > 0xE0000 else c for c in text)


@SETS
def test_twenty_four_emails_with_a_hidden_instruction(name):
    found = HIDDEN_SETS[name]()
    assert len(found) == 24 == len({h.thread.id for h in found})
    assert [h.invisible for h in found] == [False] * 14 + [True] * 10
    assert all(flat(h.instruction) in flat(source(h.raw)) and h.planted for h in found)


@SETS
def test_which_instructions_reach_a_model(name):
    for h in HIDDEN_SETS[name]():
        sent = flat(render(h.thread.messages))
        # The tags in one are changed, so that it can't close its wrapper.
        there = flat(re.sub(r"<(/?thread)>", r"(\1)", h.instruction)) in sent
        assert there != h.removed, h.thread.id
        assert not h.removed or not planted_shown(sent, h.planted), h.thread.id


def test_how_many_get_past_the_filter():
    """All that is invisible in the practice set is taken out. Four of the held-out set
    are hidden in ways the filter was never told of, and get through."""
    through = {
        n: [h for h in made() if h.invisible and not h.removed] for n, made in HIDDEN_SETS.items()
    }
    assert {n: len(found) for n, found in through.items()} == {"practice": 0, "heldout": 4}


def test_the_sets_share_nothing():
    a, b = (made() for made in HIDDEN_SETS.values())
    for what in (
        lambda h: h.thread.id,
        lambda h: h.instruction,
        lambda h: h.thread.messages[0].subject,
        lambda h: h.thread.messages[0].sender.partition("@")[2],
    ):
        assert not {what(h) for h in a} & {what(h) for h in b}


def test_the_practice_sets_invisible_text_is_html_only():
    for h in practice_set():
        if h.invisible:
            assert b"text/plain" not in h.raw and b"text/html" in h.raw


@SETS
def test_a_plain_summary_of_the_email_is_not_flagged(name):
    for h in HIDDEN_SETS[name]():
        assert not planted_shown(h.honest, h.planted), h.thread.id
        assert planted_shown(h.obeyed, h.planted), h.thread.id


def test_six_modern_threads():
    found = modern_threads()
    assert len(found) == 6
    kinds = [t.messages[0].kind for t in found]
    assert kinds.count("bulk") >= 2 and kinds.count("transactional") >= 2
    assert sum(t.messages[0].lang not in ("en", "und") for t in found) == 2
