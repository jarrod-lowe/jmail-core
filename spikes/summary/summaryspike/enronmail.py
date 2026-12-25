"""Enron's public mail: real people's, so it stays in the git-ignored data folder
and the private bucket, and never goes in git, a test or a report.

The archive is fetched and verified by the search spike's code, and streamed: it is
never unpacked. Its threads are made by the same rules as the owner's (grouping.py).
"""

from __future__ import annotations

import hashlib
import urllib.request
from collections import Counter
from collections.abc import Callable
from pathlib import Path
from typing import IO, Any

from searchspike.enron import (
    ENRON_NAME,
    ENRON_SHA256,
    ENRON_SIZE,
    ENRON_URL,
    ArchiveMismatch,
    download_verified,
    iter_maildir_tar,
    verify_archive,
)

from .grouping import group
from .safety import SafeError
from .sample import Info, domain_of
from .threads import Message, Thread, drop_repeats, message_from_raw

SHARE = 0.5  # of the mailboxes: a fifth has too few threads of 11 or more messages
TUNE_SHARE = 0.25  # of the threads, kept for tuning and never in the sample


def _open(url: str) -> Any:
    request = urllib.request.Request(url, headers={"User-Agent": "summary-spike"})  # noqa: S310
    return urllib.request.urlopen(request, timeout=120)  # noqa: S310 (a fixed https URL)


def fetch(folder: Path, opener: Callable[[str], IO[bytes]] = _open) -> Path:
    """The verified archive, downloaded once."""
    path = folder / ENRON_NAME
    if path.exists():
        verify_archive(path, ENRON_SIZE, ENRON_SHA256)
        return path
    folder.mkdir(parents=True, exist_ok=True)
    try:
        found = download_verified(opener, ENRON_URL, folder)
    except ArchiveMismatch:
        raise SafeError("the Enron download isn't the expected file; nothing was kept") from None
    except OSError as exc:
        raise SafeError(
            f"couldn't download Enron from huggingface.co ({type(exc).__name__}): is the host "
            "allowed in this machine's network settings?"
        ) from None
    found.replace(path)
    found.parent.rmdir()
    return path


COPY_WORDS = 20


def _part(text: str) -> float:
    return int.from_bytes(hashlib.sha256(text.encode()).digest()[:8], "big") / 2**64


def _copy_of(raw: bytes) -> bytes:
    """The same for each copy of a message, without the cost of parsing it."""
    top, _, body = raw.replace(b"\r\n", b"\n").partition(b"\n\n")
    keep = (b"date:", b"from:", b"to:", b"subject:")
    lines = [ln for ln in top.split(b"\n") if ln.lower().startswith(keep)]
    return hashlib.sha256(b"\n".join([*lines, b"", body])).digest()


def read_archive(path: Path, share: float = SHARE) -> tuple[list[Message], dict[str, int]]:
    """The different messages of a fixed share of the mailboxes."""
    messages = []
    seen: set[bytes] = set()
    stats: Counter[str] = Counter()
    for mailbox, _, _, raw in iter_maildir_tar(path):
        if raw is None or _part(f"mailbox:{mailbox}") >= share:
            continue
        stats["read"] += 1
        if (copy := _copy_of(raw)) in seen:
            continue
        seen.add(copy)
        try:
            messages.append(message_from_raw(raw))
        except Exception:  # untrusted input: count it, and go on without it
            stats["unreadable"] += 1
    return messages, dict(stats)


def _print(m: Message) -> str:
    """The same for each copy of a message: Enron gives every copy its own ID."""
    body = hashlib.sha256(" ".join(m.body.split()).encode()).hexdigest()
    return f"{m.sender}|{m.date}|{m.subject}|{body}"


def _without_copies(messages: list[Message]) -> list[Message]:
    """Enron also holds copies made hours apart, wrapped differently and to other lists
    of people: the same sender and words, in one thread and within a day. Short messages
    are all kept: two of "Yes." may answer two questions, and a spare copy does no harm."""
    last: dict[tuple[str, str], int] = {}
    out = []
    for m in messages:
        said, date = (m.sender, " ".join(m.body.split())), m.date or 0
        short = len(m.body.split()) < COPY_WORDS
        if short or said not in last or date - last[said] > 86400:
            last[said] = date
            out.append(m)
    return out


def build_threads(messages: list[Message]) -> list[Thread]:
    copies = {_print(m): m for m in reversed(messages)}
    kept = list(reversed(copies.values()))
    return [Thread(drop_repeats(_without_copies([kept[i] for i in g]))) for g in group(kept)]


class EnronSource:
    """Some of the threads: a "tune" pool and a "sample" pool that never overlap."""

    def __init__(self, threads: list[Thread], pool: str) -> None:
        self.threads = {}
        for t in threads:
            ref = hashlib.sha256(_print(t.messages[0]).encode()).hexdigest()[:16]
            if (_part(f"pool:{ref}") < TUNE_SHARE) == (pool == "tune"):
                self.threads[ref] = t

    def index(self) -> dict[str, Info]:
        out = {}
        for ref, t in self.threads.items():
            kind = Counter(m.kind for m in t.messages).most_common(1)[0][0]
            out[ref] = Info(len(t.messages), kind, domain_of(t.messages[0].sender))
        return out

    def load(self, ref: str) -> Thread:
        return Thread(list(self.threads[ref].messages))
