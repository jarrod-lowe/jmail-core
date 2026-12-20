"""Enron maildir: stream the tarball (never extract or execute it)."""

from __future__ import annotations

import hashlib
import random
import tarfile
from collections.abc import Iterator
from pathlib import Path


def label_for(path: str) -> tuple[str, str]:
    parts = path.split("/")
    i = parts.index("maildir") if "maildir" in parts else -1
    rest = parts[i + 1 :]
    return rest[0], "/".join(rest[1:-1])


def iter_maildir_tar(
    path: str | Path, mailboxes: set[str] | None = None
) -> Iterator[tuple[str, str, str, bytes]]:
    with tarfile.open(path, mode="r|gz") as tar:
        for member in tar:
            if not member.isreg() or "/" not in member.name:
                continue
            try:
                mailbox, folder = label_for(member.name)
            except IndexError:
                continue
            if not folder or (mailboxes is not None and mailbox not in mailboxes):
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
