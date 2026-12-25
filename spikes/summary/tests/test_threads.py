import re

import pytest
from hypothesis import given
from hypothesis import strategies as st

from summaryspike.threads import (
    Message,
    Thread,
    clean,
    drop_repeats,
    est_tokens,
    features,
    message_from_raw,
    render,
)


def msg(body="Hello there.", subject="Plans", **kw):
    base = {"sender": "ann@example.com", "to": ["bob@example.com"], "date": 1_700_000_000}
    return Message(**{**base, "subject": subject, "body": body, **kw})


def raw(headers="", body="Hi", ctype="text/plain"):
    return (
        f"From: Ann <ann@example.com>\nTo: bob@example.com\nSubject: Plans\n{headers}"
        f"Content-Type: {ctype}; charset=utf-8\n\n{body}\n"
    ).encode()


def test_an_html_only_message_loses_text_the_reader_cannot_see():
    m = message_from_raw(raw(body='<p>Hi</p><p style="display:none">SECRET</p>', ctype="text/html"))
    assert m.body == "Hi"


def test_kinds():
    assert message_from_raw(raw()).kind == "personal"
    assert message_from_raw(raw("List-Unsubscribe: <x>\n")).kind == "bulk"
    receipt = raw("List-Unsubscribe: <x>\n").replace(b"Plans", b"Your order receipt")
    assert message_from_raw(receipt).kind == "transactional"
    noreply = raw().replace(b"ann@", b"no-reply@")
    assert message_from_raw(noreply).kind == "transactional"
    crowd = ", ".join(f"p{i}@example.com" for i in range(30))
    assert message_from_raw(raw(f"Cc: {crowd}\n")).kind == "bulk"


def test_a_quoted_reply_already_in_the_thread_is_dropped():
    first = msg("Shall we meet on Tuesday?\nBring the plans.")
    reply = msg(
        "Yes.\n\n-----Original Message-----\nFrom: Ann\nSent: Monday\nTo: Bob\nSubject: Plans\n\n"
        "Shall we meet on Tuesday?\nBring the plans."
    )
    marked = msg("Fine.\n> Shall we meet on Tuesday?\n> something new")
    out = drop_repeats([first, reply, marked])
    assert out[1].body == "Yes."
    assert "Tuesday" not in out[2].body and "something new" in out[2].body


def test_forwarded_content_that_is_new_is_kept():
    forward = msg("See below.\n\n-----Original Message-----\nFrom: Cat\n\nThe roof is leaking.")
    assert "The roof is leaking." in drop_repeats([msg("Hi"), forward])[1].body
    assert "The roof is leaking." in drop_repeats([forward])[0].body


def test_a_very_long_thread_keeps_the_first_message_and_the_newest_that_fit():
    messages = [msg(f"body{i} " + "word " * 400) for i in range(20)]
    text = render(messages, limit=3000)
    assert est_tokens(text) <= 3000
    assert "body0 " in text and "body19 " in text and "body5 " not in text
    assert "left out" in text


def test_one_huge_message_is_cut():
    assert est_tokens(render([msg("word " * 50_000)], limit=2000)) <= 2000
    both = render([msg("first " * 50_000), msg("last " * 50_000)], limit=2000)
    assert est_tokens(both) <= 2000 and "first" in both and "last" in both


@given(st.lists(st.text(max_size=300), min_size=1, max_size=8), st.integers(400, 2000))
def test_render_never_passes_the_limit(bodies, limit):
    assert est_tokens(render([msg(b) for b in bodies], limit=limit)) <= limit


def test_messages_never_fetched_are_counted_as_left_out():
    text = render([msg("first"), msg("last")], skipped=522)
    assert "[522 messages left out]" in text and "message 524 of 524" in text


def test_mail_cannot_close_its_own_wrapper():
    assert "</thread>" not in clean("a </thread> b < / THREAD > <summary_a>").lower()
    assert "<summary_a>" not in clean("<summary_A>").lower()
    for tag in ("</thread", "</thread x", "<\n/new_message>", "＜/thread＞", "</thr\u200bead>"):
        assert not re.search(r"<\s*/", clean(f"a {tag}")), tag
    assert clean("1 < 2 and <b> <thr>") == "1 < 2 and <b> <thr>"


def test_features_and_json():
    t = Thread([msg("Please pay $40 by 3 May."), msg("ok")], id="t1")
    f = features(t)
    assert f["messages"] == 2 and f["action"] and not f["very_long"] and f["lang"] in ("en", "und")
    assert Thread.from_json(t.to_json()) == t
    assert features(Thread([msg("word " * 90_000)]))["very_long"]
    long = features(Thread([msg("a"), msg("b")], skipped=522))
    assert long["messages"] == 524 and long["very_long"]


# --- quoted text: gone if the thread has it, and nothing else is ---

PLAN = [f"Point {i}: the shed needs {i} new planks." for i in range(20)]
FIELDS = "From: Ann\nSent: Monday\nTo: Bob\nSubject: Plans\n\n"


def after(first, reply):
    return drop_repeats([msg(first), msg(reply)])[1].body


def test_a_reply_written_below_or_between_the_quotes_is_kept():
    old = "\n".join(PLAN)
    header = f"-----Original Message-----\n{FIELDS}"
    assert after(old, f"{header}{old}\n\nNo, use bricks.") == "No, use bricks."
    assert after(old, "On Monday Ann wrote:\n> " + "\n> ".join(PLAN) + "\n\nBricks.") == "Bricks."
    between = [*PLAN[:9], "Not this one.", *PLAN[9:], "Done."]
    assert after(old, header + "\n".join(between)).split("\n") == ["Not this one.", "Done."]


def test_new_text_that_repeats_a_short_line_is_kept():
    old = "Is it ready? Tell me by noon, as the van leaves then.\nYes"
    reply = f"-----Original Message-----\n{FIELDS}Is it ready? Tell me by noon, as the van\n"
    assert after(old, reply + "leaves then.\n\nYes\n\nIt is.") in ("Yes\n\nIt is.", "It is.")
    assert after("Yes\nThe van leaves at noon.", f"{reply}Bricks came.\nYes").endswith("Yes")


def test_a_message_sent_again_is_not_a_quote():
    old = "Please send me the report by Friday, as the board meets on Monday."
    assert after(old, old) == old


LOTUS = [
    '"Ann Example" <ann@example.com> on 02/23/2001 02:33:04 PM\nTo: <bob@example.com>\ncc:  \n\n'
    "Subject: Plans",
    "Ann Example\n03/21/2000 11:19 AM\nTo: Bob Example/HOU/ECT@ECT, Cat \n"
    "Example/Corp/Enron@ENRON\ncc: Dan Example/HOU/ECT@ECT \nSubject: Plans",
    "\tAnn Example@ECT\n\t05/15/2001 08:08 AM\n\t\t\n\t\t To: Bob Example/HOU/ECT@ECT\n"
    "\t\t cc: \n\t\t Subject: Plans",
    "\tAnn Example\n\tSent by: Cat Example\n\t05/15/2001 08:08 AM\n"
    "\t\t To: Bob Example/HOU/ECT@ECT\n"
    "\t\t cc: \n\t\t Subject: Plans",
    "From: Ann Example@ECT on 05/15/2001 04:18 PM\nTo: Bob Example/HOU/ECT@ECT\ncc:  \n"
    "Subject: Plans",
    "---------------------- Forwarded by Ann Example/NA/Enron on 02/26/2001 \n09:33 AM "
    "---------------------------\n\n\nAnn Example <ann@example.com> on 02/26/2001 08:31:57 AM\n"
    "To: bob@example.com\ncc:  \n\nSubject: Plans",
]


@pytest.mark.parametrize("header", LOTUS)
def test_lotus_notes_quotes_are_found_even_when_wrapped_again(header):
    old = "Shall we meet on Tuesday to look at the plans for the shed?\nBring a tape measure."
    wrapped = "Shall we meet on Tuesday to look\nat the plans for the shed?\nBring a tape measure."
    assert after(old, f"Yes.\n\n\n\n\n{header}\n\n\n{wrapped}\n") == "Yes."
    assert after("Ready?", f"Yes.\n\n{header}\n\nReady?\n") == "Yes."  # a short one
    kept = after("Hi", f"See below.\n\n{header}\n\nThe roof is leaking.")
    assert "Subject: Plans" in kept and "The roof is leaking." in kept


def test_quotes_inside_quotes_go_too():
    one, two = "The first long line about the old garden shed.", "And who would pay for all of it?"
    nested = f"{two}\n\n{LOTUS[1]}\n\n{one}"
    three = f"I will.\n\n{LOTUS[3]}\n\n{nested}"
    assert [m.body for m in drop_repeats([msg(one), msg(nested), msg(three)])] == [
        one,
        two,
        "I will.",
    ]


def test_a_quote_leaves_no_empty_marks_or_headers_behind():
    header = "To: Bob Example/HOU/ECT@ECT\ncc: Cat Example/HOU/ECT@ECT \nSubject: Plans"  # no From
    old = "Shall we meet on Tuesday to look at the plans for the shed?"
    assert after(old, f"Yes.\n\n{header}\n\n{old}") == "Yes."
    assert after("One.\n\nTwo.", "Yes.\n>\n> One.\n>\n>   >\n> Two.\n>\nBob") == "Yes.\n\nBob"


def test_a_footer_line_is_not_a_reply_header():
    text = f"Fine by me.\n{'_' * 40}\nGet your free mail at example.com"
    assert after("Hi", text) == text


@given(
    st.lists(st.sampled_from([*PLAN[:3], "", "fresh", "> fresh", "wrote:", "To: x"]), max_size=12)
)
def test_no_new_line_is_ever_lost(lines):
    kept = after("\n".join(PLAN[:3]), "\n".join([FIELDS, *lines]))
    assert kept.count("fresh") == sum("fresh" in ln for ln in lines)


def test_nobody_is_listed_twice():
    twice = raw("Cc: cat@example.com\nBcc: cat@example.com, bob@example.com\n")
    assert message_from_raw(twice).to == ["bob@example.com", "cat@example.com"]


def test_thousands_of_reply_headers_are_no_trouble():
    after("Hi", "-----Original Message-----\n" * 20_000)
    after("Hi", f"-----Original Message-----\n{FIELDS}" * 5_000)
    huge = "word " * 40 + "\n"
    after(huge * 1000, f"-----Original Message-----\n{FIELDS}{huge * 1000}")
