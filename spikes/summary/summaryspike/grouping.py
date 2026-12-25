"""Which messages belong together. The old system's own threads can't be trusted
(it never had a good thread finder) and Enron has none, so both are grouped here.

1. By headers: a message joins every message its In-Reply-To and References name.
   Two replies to a message we don't hold still join each other.
2. By subject, only for a reply with neither header: the same subject, at least two
   of the same people, and not long after. Automated mail, generic subjects and
   subjects used again and again never join this way: a thread split in two costs
   the test less than two threads made one.
"""

from __future__ import annotations

import re
from collections import Counter, defaultdict

from .threads import Message

GAP_DAYS = 14
REPEATED = 3  # a subject starting this many threads says nothing about any of them
GENERIC = set(
    [
        "",
        "hi",
        "hello",
        "hey",
        "meeting",
        "lunch",
        "dinner",
        "update",
        "question",
        "questions",
        "fyi",
        "thanks",
        "thank you",
        "test",
        "info",
        "information",
        "help",
        "news",
        "report",
        "call",
        "today",
        "tomorrow",
        "tonight",
        "yes",
        "no",
        "ok",
        "no subject",
        "(no subject)",
        "document",
        "documents",
        "file",
        "photo",
        "photos",
        "schedule",
        "reminder",
        "invoice",
        "receipt",
        "order",
    ]
)
_PREFIX = re.compile(r"^\s*(re|fw|fwd|aw|wg|sv|tr)\s*(\[\d+\]|\(\d+\))?\s*:\s*", re.I)


def normal_subject(subject: str) -> str:
    while found := _PREFIX.match(subject):
        subject = subject[found.end() :]
    return " ".join(subject.lower().split())


def _people(m: Message) -> set[str]:
    return {m.sender, *m.to} - {""}


def group(messages: list[Message]) -> list[list[int]]:
    """Positions in `messages`, a list for each thread, in date order. A second copy
    of a message (the same Message-ID) is left out."""
    parent: dict[str | int, str | int] = {}

    def find(x: str | int) -> str | int:
        parent.setdefault(x, x)
        while parent[x] != x:
            parent[x] = parent[parent[x]]
            x = parent[x]
        return x

    order = sorted(range(len(messages)), key=lambda i: (messages[i].date or 0, i))
    kept, seen = [], set()
    for i in order:
        m = messages[i]
        if m.message_id and m.message_id in seen:
            continue
        seen.add(m.message_id)
        kept.append(i)
        for link in (m.message_id, *m.refs):
            if link:
                parent[find(link)] = find(i)

    subjects = {i: normal_subject(messages[i].subject) for i in kept}
    starts = Counter(s for i, s in subjects.items() if not _PREFIX.match(messages[i].subject))
    earlier: dict[str, list[int]] = defaultdict(list)
    for i in kept:
        m, subject = messages[i], subjects[i]
        if subject in GENERIC or m.kind != "personal" or starts[subject] >= REPEATED or not m.date:
            continue
        if not m.refs and _PREFIX.match(m.subject):
            for j in reversed(earlier[subject]):
                other = messages[j]
                if m.date - (other.date or 0) > GAP_DAYS * 86400:
                    break
                if len(_people(m) & _people(other)) >= 2:
                    parent[find(i)] = find(j)
                    break
        earlier[subject].append(i)

    threads: dict[str | int, list[int]] = defaultdict(list)
    for i in kept:
        threads[find(i)].append(i)
    return list(threads.values())


def length_counts(sizes: list[int]) -> dict[str, int]:
    out = {"1": 0, "2-5": 0, "6-10": 0, "11-20": 0, "21+": 0}
    for n in sizes:
        out[next((k for k, top in zip(out, (1, 5, 10, 20), strict=False) if n <= top), "21+")] += 1
    return out
