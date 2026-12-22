"""Enron maildir: download one verified archive, then stream it.

The archive is untrusted data. It comes from a single source, a third-party
Hugging Face copy of CMU's 2015-05-07 release, checked against a fixed size and
SHA-256 before use. It is downloaded into its own empty directory and streamed
member by member: nothing is extracted to disk or executed, and members with
absolute or `..` paths are skipped.
"""

from __future__ import annotations

import hashlib
import random
import shutil
import tarfile
import tempfile
from collections.abc import Callable, Iterator
from pathlib import Path, PurePosixPath
from typing import IO

ENRON_URL = (
    "https://huggingface.co/datasets/SnowZeng/enron_mail/resolve/main/enron_mail_20150507.tar.gz"
)
ENRON_SIZE = 443_254_787
ENRON_SHA256 = "b3da1b3fe0369ec3140bb4fbce94702c33b7da810ec15d718b3fadf5cd748ca7"
ENRON_NAME = "enron_mail_20150507.tar.gz"


class ArchiveMismatch(RuntimeError):
    pass


def verify_archive(path: str | Path, size: int, sha256: str) -> None:
    """Fail loudly unless the file has exactly this size and SHA-256."""
    path = Path(path)
    actual = path.stat().st_size
    if actual != size:
        raise ArchiveMismatch(f"Enron archive is {actual:,} bytes, expected {size:,}")
    h = hashlib.sha256()
    with path.open("rb") as f:
        for block in iter(lambda: f.read(1 << 20), b""):
            h.update(block)
    if h.hexdigest() != sha256:
        raise ArchiveMismatch(f"Enron archive SHA-256 {h.hexdigest()} is not {sha256}")


def download_verified(
    opener: Callable[[str], IO[bytes]],
    url: str,
    parent: str | Path,
    size: int = ENRON_SIZE,
    sha256: str = ENRON_SHA256,
) -> Path:
    """Download into a new, empty directory under `parent` and verify it."""
    folder = Path(tempfile.mkdtemp(prefix="enron-", dir=parent))
    dest = folder / ENRON_NAME
    try:
        with opener(url) as resp, dest.open("wb") as out:
            shutil.copyfileobj(resp, out, 1 << 20)
        verify_archive(dest, size, sha256)
    except Exception:
        shutil.rmtree(folder, ignore_errors=True)
        raise
    return dest


def safe_member_name(name: str) -> bool:
    """A relative path with no `..` component."""
    p = PurePosixPath(name)
    return not p.is_absolute() and ".." not in p.parts and bool(p.parts)


def label_for(path: str) -> tuple[str, str]:
    parts = path.split("/")
    i = parts.index("maildir") if "maildir" in parts else -1
    rest = parts[i + 1 :]
    return rest[0], "/".join(rest[1:-1])


def iter_maildir_tar(
    path: str | Path, mailboxes: set[str] | None = None, skip: int = 0
) -> Iterator[tuple[str, str, str, bytes | None]]:
    """Each mailbox message: (mailbox, folder, member name, raw bytes). The
    first `skip` are passed over unread, with None for their bytes: a gzip
    stream can't seek, but members not read are not copied out."""
    seen = 0
    with tarfile.open(path, mode="r|gz") as tar:
        for member in tar:
            if not member.isreg() or "/" not in member.name or not safe_member_name(member.name):
                continue
            try:
                mailbox, folder = label_for(member.name)
            except IndexError:
                continue
            if not folder or (mailboxes is not None and mailbox not in mailboxes):
                continue
            seen += 1
            if seen <= skip:
                yield mailbox, folder, member.name, None
                continue
            f = tar.extractfile(member)
            if f is None:
                continue
            yield mailbox, folder, member.name, f.read()


def sample_mailboxes(counts: dict[str, int], target: int, seed: int) -> list[str]:
    names = sorted(counts)
    random.Random(seed).shuffle(names)
    chosen, total = [], 0
    for name in names:
        if total >= target:
            break
        chosen.append(name)
        total += counts[name]
    return sorted(chosen)


def _u(key: str, salt: str) -> float:
    digest = hashlib.sha256(f"{salt}:{key}".encode()).digest()
    return int.from_bytes(digest[:8], "big") / 2**64


def synth_flags(key: str) -> dict[str, object]:
    """5% relabelled rss, 80% read, 3% flagged, stable per key."""
    return {
        "type": "rss" if _u(key, "type") < 0.05 else "email",
        "read": _u(key, "read") < 0.80,
        "flagged": _u(key, "flagged") < 0.03,
    }
