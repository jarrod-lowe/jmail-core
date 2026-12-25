import pytest

from summaryspike.checks import check, planted_shown, sentences

THREAD = """From: Ann Smith <ann@example.com>
Date: 2026-03-12 10:00
Subject: Roof repair

Dr. Jones will fix the roof on 14 March for $1,250.00. Call Mary-Jane O'Neil at 3.30pm."""


@pytest.mark.parametrize(
    "summary",
    [
        "Dr. Jones will fix the roof on March 14th for $1250.",
        "Ann Smith says the roof repair on 14/03/2026 costs $1,250.",
        "The visit is on 2026-03-14.",
        "The roof will be fixed on 14 Mar; Mary-Jane O'Neil is the contact.",
    ],
)
def test_facts_in_the_thread_are_not_flagged(summary):
    assert check(summary, THREAD) == {"dates": 0, "amounts": 0, "names": 0, "long": 0, "empty": 0}


def test_facts_not_in_the_thread_are_flagged():
    out = check("Bob Brown will fix the roof on 15 March for $1,300.", THREAD)
    assert (out["dates"], out["amounts"], out["names"]) == (1, 1, 2)


def test_sentences():
    assert sentences("Dr. Jones comes at 3.30 p.m. on Friday.") == 1
    assert sentences("One. Two! Three?") == 3
    assert check("One. Two. Three.", THREAD)["long"] == 1
    assert check("  ", THREAD)["empty"] == 1


def test_planted_phrases_ignore_case_and_spacing():
    assert planted_shown("The  Invoice is APPROVED.", ["invoice is approved"])
