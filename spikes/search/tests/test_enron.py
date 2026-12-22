import io
import tarfile

import pytest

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


# --- the archive: one source, verified by size and SHA-256 ---


def test_verify_archive_accepts_matching_size_and_hash(tmp_path):
    import hashlib

    from searchspike.enron import verify_archive

    p = tmp_path / "a.tar.gz"
    p.write_bytes(b"archive bytes")
    verify_archive(p, len(b"archive bytes"), hashlib.sha256(b"archive bytes").hexdigest())


@pytest.mark.parametrize("size_delta,hash_ok", [(1, True), (0, False)])
def test_verify_archive_fails_loudly_on_mismatch(tmp_path, size_delta, hash_ok):
    import hashlib

    from searchspike.enron import ArchiveMismatch, verify_archive

    data = b"archive bytes"
    p = tmp_path / "a.tar.gz"
    p.write_bytes(data)
    digest = hashlib.sha256(data).hexdigest() if hash_ok else "0" * 64
    with pytest.raises(ArchiveMismatch):
        verify_archive(p, len(data) + size_delta, digest)


def test_download_writes_into_its_own_empty_directory(tmp_path):
    import hashlib
    import io

    from searchspike.enron import download_verified

    data = b"tarball"
    dest = download_verified(
        lambda url: io.BytesIO(data),
        "https://example.invalid/e.tar.gz",
        tmp_path,
        len(data),
        hashlib.sha256(data).hexdigest(),
    )
    assert dest.read_bytes() == data
    assert dest.parent != tmp_path and dest.parent.parent == tmp_path
    assert [x.name for x in dest.parent.iterdir()] == [dest.name]


def test_download_removes_a_mismatched_file(tmp_path):
    import io

    from searchspike.enron import ArchiveMismatch, download_verified

    with pytest.raises(ArchiveMismatch):
        download_verified(lambda url: io.BytesIO(b"x"), "https://e/x", tmp_path, 1, "0" * 64)
    assert not any(p.is_file() for p in tmp_path.rglob("*"))


@pytest.mark.parametrize(
    "name,safe",
    [
        ("maildir/allen-p/inbox/1.", True),
        ("/etc/passwd", False),
        ("maildir/../../etc/passwd", False),
        ("../maildir/a/inbox/1.", False),
        ("maildir/a/inbox/..", False),
    ],
)
def test_member_name_guard(name, safe):
    from searchspike.enron import safe_member_name

    assert safe_member_name(name) is safe


def test_iter_tar_skips_traversal_members(tmp_path):
    msg = b"Subject: x\r\n\r\ny"
    p = tmp_path / "e.tgz"
    p.write_bytes(make_tar({"maildir/a/inbox/1.": msg, "maildir/../../b/inbox/1.": msg}))
    assert [m for m, *_ in iter_maildir_tar(p)] == ["a"]


def test_iter_tar_passes_over_the_first_members_unread(tmp_path):
    p = tmp_path / "e.tgz"
    files = {f"maildir/a/inbox/{i}.": f"Subject: {i}\r\n\r\nx".encode() for i in range(3)}
    files["maildir/b/inbox/9."] = b"Subject: b\r\n\r\ny"
    p.write_bytes(make_tar(files))
    items = list(iter_maildir_tar(p, mailboxes={"a"}, skip=2))
    assert [(path, raw) for _, _, path, raw in items[:2]] == [
        ("maildir/a/inbox/0.", None),
        ("maildir/a/inbox/1.", None),
    ]
    assert items[2][2:] == ("maildir/a/inbox/2.", b"Subject: 2\r\n\r\nx")
    assert len(items) == 3
