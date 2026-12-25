import io
import tarfile

import pytest

from summaryspike import enronmail, standin
from summaryspike.grouping import length_counts
from summaryspike.safety import SafeError
from summaryspike.threads import Message

A, B = "a@example.com", "b@example.com"


LONG = "on Monday, " + " ".join(f"word{i}" for i in range(20))


def test_copies_in_other_folders_count_once():
    one = Message(A, [B], 1_000_000_000, "Gas", "same text", message_id="<1>")
    again = Message(A, [B], 1_000_000_000, "Gas", "same  text\n", message_id="<2>")
    assert len(enronmail.build_threads([one, again])) == 1


def test_a_copy_saved_hours_apart_and_wrapped_again_counts_once():
    def at(hours, body, sender=A, subject="Re: Gas"):
        return Message(sender, [A, B], 1_000_000_000 + hours * 3600, subject, body)

    mail = [
        at(0, "Shall we buy it?", subject="Gas"),
        at(1, f"Yes, {LONG}"),
        at(2, f"Yes, {LONG}", sender=B),  # someone else saying the same
        at(11, f"Yes,\n{LONG}"),  # the copy
        at(60, f"Yes, {LONG}"),  # said again, days later
    ]
    (thread,) = enronmail.build_threads(mail)
    assert [(m.sender, m.date - 1_000_000_000) for m in thread.messages] == [
        (A, 0),
        (A, 3600),
        (B, 7200),
        (A, 60 * 3600),
    ]


def test_a_short_reply_given_twice_is_not_a_copy():
    def at(minutes, body, sender, number, parent=()):
        date = 1_000_000_000 + minutes * 60
        return Message(
            sender, [A, B], date, "Re: Gas", body, message_id=f"<{number}>", refs=list(parent)
        )

    mail = [
        at(0, "Can I send the draft?", A, 1),
        at(5, "Yes.", B, 2, ("<1>",)),
        at(9, "Can I also approve the payment?", A, 3, ("<2>",)),
        at(12, "Yes.", B, 4, ("<3>",)),
    ]
    (thread,) = enronmail.build_threads(mail)
    assert [m.body for m in thread.messages] == [m.body for m in mail]


def test_copies_are_not_parsed_but_different_mail_is(tmp_path):
    def mail(number, date="Mon, 1 Jan 2001", body="Hi", folder="Sent"):
        return (
            f"Message-ID: <{number}@x>\nDate: {date}\nFrom: {A}\nTo: {B}\nSubject: Gas\n"
            f"X-Folder: {folder}\n\n{body}\n"
        ).encode()

    mails = [mail(1), mail(2, folder="Inbox"), mail(3, date="Tue, 2 Jan 2001"), mail(4, body="No")]
    path = tmp_path / "x.tar.gz"
    with tarfile.open(path, "w:gz") as tar:
        for i, data in enumerate(mails):
            info = tarfile.TarInfo(f"maildir/a/inbox/{i}.")
            info.size = len(data)
            tar.addfile(info, io.BytesIO(data))
    messages, stats = enronmail.read_archive(path, share=1.0)
    assert stats["read"] == 4 and [m.message_id for m in messages] == ["<1@x>", "<3@x>", "<4@x>"]


@pytest.fixture(scope="module")
def archive(tmp_path_factory):
    return standin.write_archive(tmp_path_factory.mktemp("enron") / "x.tar.gz")


def test_the_stand_in_goes_through_the_real_reader(archive):
    messages, stats = enronmail.read_archive(archive, share=1.0)
    threads = enronmail.build_threads(messages)
    counts = length_counts([len(t.messages) for t in threads])
    assert stats["read"] > len(messages) >= sum(len(t.messages) for t in threads)
    assert counts["1"] >= 200 and counts["2-5"] >= 100
    assert counts["6-10"] >= 50 and counts["11-20"] + counts["21+"] >= 50


def test_the_pools_never_share_a_thread(archive):
    messages, _ = enronmail.read_archive(archive, share=1.0)
    threads = enronmail.build_threads(messages)
    pools = [set(enronmail.EnronSource(threads, p).index()) for p in ("tune", "sample")]
    assert not pools[0] & pools[1] and len(pools[0] | pools[1]) == len(threads)
    assert min(len(p) for p in pools) > 50


def test_a_share_is_whole_mailboxes_and_the_same_each_time(archive):
    a = enronmail.read_archive(archive, share=0.5)[0]
    assert a == enronmail.read_archive(archive, share=0.5)[0]
    assert 0 < len(a) < len(enronmail.read_archive(archive, share=1.0)[0])


def test_mail_that_cannot_be_parsed_is_counted(tmp_path, monkeypatch):
    path = tmp_path / "x.tar.gz"
    with tarfile.open(path, "w:gz") as tar:
        info = tarfile.TarInfo("maildir/a/inbox/1.")
        info.size = 5
        tar.addfile(info, io.BytesIO(b"hello"))

    def boom(raw):
        raise ValueError("CANARY")

    monkeypatch.setattr(enronmail, "message_from_raw", boom)
    assert enronmail.read_archive(path, share=1.0)[1] == {"read": 1, "unreadable": 1}


def test_a_blocked_host_is_reported_plainly(tmp_path):
    def blocked(url):
        raise OSError("Tunnel connection failed: 403 Forbidden")

    with pytest.raises(SafeError, match=r"huggingface\.co"):
        enronmail.fetch(tmp_path, opener=blocked)
    assert not list(tmp_path.glob("enron-*"))
