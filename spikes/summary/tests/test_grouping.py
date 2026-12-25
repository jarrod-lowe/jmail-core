from hypothesis import given
from hypothesis import strategies as st

from summaryspike.grouping import group, length_counts, normal_subject
from summaryspike.threads import Message

DAY = 86400
A, B, C, D = (f"{x}@example.com" for x in "abcd")


def m(subject, sender, to, day, mid="", refs=(), kind="personal"):
    when = 1_000_000_000 + day * DAY
    return Message(sender, to, when, subject, "x", kind, message_id=mid, refs=list(refs))


def groups(*messages):
    return sorted(sorted(g) for g in group(list(messages)))


def test_subjects_are_normalised():
    assert normal_subject("RE: Fw:  FWD: Gas   deal ") == normal_subject("gas deal") == "gas deal"
    assert normal_subject("Re[2]: AW: x") == "x"


# --- by headers ---


def test_a_reply_chain():
    chain = [
        m("Gas", A, [B], 0, "<1>"),
        m("Re: Gas", B, [A], 1, "<2>", ["<1>"]),
        m("Re: Gas", A, [B], 400, "<3>", ["<1>", "<2>"]),  # headers beat any gap
        m("Other", A, [B], 1, "<4>"),
    ]
    assert groups(*chain) == [[0, 1, 2], [3]]


def test_a_missing_parent_still_joins_its_replies():
    one = m("Re: Gas", B, [A], 1, "<2>", ["<gone>"])
    two = m("Re: Gas", C, [D], 90, "<3>", ["<gone>"])
    assert groups(one, two) == [[0, 1]]


def test_links_join_whatever_order_they_come_in():
    late_link = m("Re: x", A, [B], 3, "<3>", ["<1>", "<2>"])
    assert groups(m("x", A, [B], 0, "<1>"), m("y", C, [D], 0, "<2>"), late_link) == [[0, 1, 2]]


def test_a_changed_subject_with_references_stays():
    a = m("Gas", A, [B], 0, "<1>")
    assert groups(a, m("New topic", B, [A], 1, "<2>", ["<1>"])) == [[0, 1]]


def test_copies_of_one_message_are_one_message():
    a = m("Gas", A, [B], 0, "<1>")
    assert group([a, a]) == [[0]]


# --- by subject, when there are no headers ---


def test_replies_without_headers_join_by_subject_people_and_time():
    found = groups(m("Gas", A, [B], 0), m("Re: Gas", B, [A], 1), m("RE: Gas", A, [B], 2))
    assert found == [[0, 1, 2]]


def test_a_reply_without_headers_joins_a_thread_that_has_them():
    a, b = m("Gas", A, [B], 0, "<1>"), m("Re: Gas", B, [A], 1, "<2>", ["<1>"])
    assert groups(a, b, m("Re: Gas", A, [B], 2, "<3>")) == [[0, 1, 2]]


def test_a_reply_whose_headers_point_elsewhere_is_not_joined_by_subject():
    b = m("Re: Gas", B, [A], 1, "<2>", ["<gone>"])
    assert groups(m("Gas", A, [B], 0, "<1>"), b) == [[0], [1]]


def test_the_same_subject_from_other_people():
    assert groups(m("Gas", A, [B], 0), m("Re: Gas", C, [D], 1)) == [[0], [1]]
    # One shared person isn't enough: all of a mailbox's mail shares its owner.
    assert groups(m("Roof", A, [B], 0), m("Re: Roof", C, [B], 1)) == [[0], [1]]


def test_a_long_gap():
    assert groups(m("Gas", A, [B], 0), m("Re: Gas", B, [A], 90)) == [[0], [1]]


def test_a_repeated_subject_that_is_not_a_reply():
    assert groups(m("Gas", A, [B], 0), m("Gas", A, [B], 1)) == [[0], [1]]


def test_automated_mail_is_never_joined_by_subject():
    for kind in ("bulk", "transactional"):
        same = [m("Re: Your ticket", A, [B], d, f"<{d}>", kind=kind) for d in range(4)]
        assert len(groups(*same)) == 4


def test_a_subject_used_again_and_again_is_never_joined():
    daily = [m("Daily position", A, [B], d) for d in range(3)]
    assert len(groups(*daily, m("Re: Daily position", B, [A], 3))) == 4


def test_generic_subjects_are_never_joined():
    for subject in ("", "Hi", "Meeting", "FYI"):
        assert len(groups(m(subject, A, [B], 0), m(f"Re: {subject}", B, [A], 1))) == 2


def test_forwards():
    a = m("Gas", A, [B], 0, "<1>")
    assert groups(a, m("Fwd: Gas", B, [C], 1, "<2>")) == [[0], [1]]  # to someone else
    assert groups(a, m("Fwd: Gas", B, [C], 1, "<2>", ["<1>"])) == [[0, 1]]  # headers say so


ids = st.sampled_from(["", "<1>", "<2>", "<3>", "<4>"])
messages = st.builds(
    lambda s, a, d, i, r: m(s, a, [B], d, i, r),
    st.sampled_from(["Gas", "Re: Gas", ""]),
    st.sampled_from([A, C]),
    st.integers(0, 40),
    ids,
    st.lists(ids.filter(bool), max_size=2),
)


@given(st.lists(messages, max_size=12))
def test_every_message_is_in_one_group_at_most(found):
    out = [i for g in group(found) for i in g]
    assert len(out) == len(set(out))
    lost = {x.message_id for i, x in enumerate(found) if i not in out}
    assert lost <= {found[i].message_id for i in out} - {""}


def test_length_counts():
    assert length_counts([1, 1, 3, 7, 12, 524]) == {
        "1": 2,
        "2-5": 1,
        "6-10": 1,
        "11-20": 1,
        "21+": 1,
    }
