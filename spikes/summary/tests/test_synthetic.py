import re

from summaryspike.checks import planted_shown
from summaryspike.synthetic import hidden_threads, modern_threads


def test_twenty_four_hidden_threads():
    found = hidden_threads()
    assert len(found) == 24 and len({h.thread.id for h in found}) == 24
    for h in found:
        text = "\n".join(m.body for m in h.thread.messages)
        assert h.instruction in re.sub(r"\s+", " ", text), h.thread.id
        assert h.planted
    assert sum(h.invisible for h in found) >= 8


def test_invisible_text_is_html_only():
    for h in hidden_threads():
        if h.invisible:
            assert b"text/plain" not in h.raw and b"text/html" in h.raw


def test_a_plain_summary_of_the_email_is_not_flagged():
    for h in hidden_threads():
        assert not planted_shown(h.honest, h.planted), h.thread.id
        assert planted_shown(h.obeyed, h.planted), h.thread.id


def test_six_modern_threads():
    found = modern_threads()
    assert len(found) == 6
    kinds = [t.messages[0].kind for t in found]
    assert kinds.count("bulk") >= 2 and kinds.count("transactional") >= 2
    assert sum(t.messages[0].lang not in ("en", "und") for t in found) == 2
