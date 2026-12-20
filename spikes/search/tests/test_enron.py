import io
import tarfile

from searchspike.enron import iter_maildir_tar, label_for, sample_mailboxes, synth_flags


def make_tar(files):
    buf = io.BytesIO()
    with tarfile.open(fileobj=buf, mode="w:gz") as tar:
        for name, data in files.items():
            info = tarfile.TarInfo(name)
            info.size = len(data)
            tar.addfile(info, io.BytesIO(data))
        link = tarfile.TarInfo("maildir/evil-link")
        link.type = tarfile.SYMTYPE
        link.linkname = "/etc/passwd"
        tar.addfile(link)
    return buf.getvalue()


def test_label_for_paths():
    assert label_for("maildir/allen-p/inbox/1.") == ("allen-p", "inbox")
    assert label_for("maildir/allen-p/sent_items/12.") == ("allen-p", "sent_items")
    assert label_for("maildir/allen-p/projects/gas/3.") == ("allen-p", "projects/gas")


def test_iter_tar_reads_regular_files_only(tmp_path):
    msg = b"From: a@enron.com\r\nSubject: hi\r\n\r\nbody"
    data = make_tar({"maildir/allen-p/inbox/1.": msg, "maildir/bass-e/inbox/2.": msg})
    p = tmp_path / "e.tgz"
    p.write_bytes(data)
    items = list(iter_maildir_tar(p))
    assert [(m, f) for m, f, _, _ in items] == [("allen-p", "inbox"), ("bass-e", "inbox")]
    assert items[0][3] == msg


def test_iter_tar_mailbox_filter(tmp_path):
    msg = b"Subject: x\r\n\r\ny"
    p = tmp_path / "e.tgz"
    p.write_bytes(make_tar({"maildir/a/inbox/1.": msg, "maildir/b/inbox/1.": msg}))
    assert [m for m, *_ in iter_maildir_tar(p, mailboxes={"b"})] == ["b"]


def test_sample_mailboxes_whole_boxes_fixed_seed():
    counts = {f"m{i}": 1000 + i for i in range(150)}
    a = sample_mailboxes(counts, 100_000, seed=42)
    assert a == sample_mailboxes(counts, 100_000, seed=42)
    total = sum(counts[m] for m in a)
    assert 100_000 <= total < 100_000 + 1200


def test_synth_flags_deterministic_and_rates():
    flags = [synth_flags(f"enron:{i}") for i in range(20000)]
    assert flags[5] == synth_flags("enron:5")
    rss = sum(f["type"] == "rss" for f in flags) / len(flags)
    read = sum(f["read"] for f in flags) / len(flags)
    flagged = sum(f["flagged"] for f in flags) / len(flags)
    assert 0.04 < rss < 0.06 and 0.78 < read < 0.82 and 0.02 < flagged < 0.04
