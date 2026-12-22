"""A generated mailbox the size and shape of the spike's personal corpus, for
timing the corpus-wide steps (tests/test_perf.py, tests/profile_steps.py).

Nothing here is real mail: words are made from syllables, addresses are
@example domains and every body is drawn from seeded random numbers. The
shape is what matters: about 16,751 messages plus the 1,000 needles from
needles.json, bodies a few KB long at the median with a tail past the 32 KiB
index cut, a Zipf vocabulary (so there are common words, phrases and words
found once), replies quoting earlier messages (addresses and all, so text
recurs as it does in threads), and automated mail from templates that forms
near-duplicate clusters.
"""

from __future__ import annotations

import json
from pathlib import Path
from typing import Any

import numpy as np

from searchspike.records import needle_record

PERSONAL = 16_751
NEEDLES_JSON = Path(__file__).resolve().parent.parent / "needles.json"
SYLLABLES = [a + b for a in "bcdfghklmnprstvwz" for b in "aeiouy"] + ["th", "sh", "ch", "qu"]


def _vocab(rng: np.random.Generator, n: int) -> list[str]:
    out: set[str] = set()
    while len(out) < n:
        k = int(rng.integers(1, 5))
        out.add("".join(SYLLABLES[i] for i in rng.integers(0, len(SYLLABLES), size=k)))
    return sorted(out, key=lambda w: (len(w), w))  # short words are the common ones


def _zipf(n: int, s: float = 1.07) -> np.ndarray:
    p = 1.0 / np.arange(1, n + 1) ** s
    return p / p.sum()


def personal(n: int = PERSONAL, seed: int = 7) -> list[dict[str, Any]]:
    """`n` personal records, as parse writes them (set "jmap")."""
    rng = np.random.default_rng(seed)
    vocab = _vocab(rng, 60_000)
    p = _zipf(len(vocab))
    people = [
        f"{vocab[i]}.{vocab[i + 1]}@example.{('com', 'org', 'net')[i % 3]}"
        for i in range(0, 3000, 2)
    ]
    pp = _zipf(len(people), 1.2)
    labels = [f"label{i}" for i in range(30)]
    templates = [
        " ".join(vocab[j] for j in rng.choice(len(vocab), size=150, p=p)) for _ in range(60)
    ]
    # Body lengths in words: median about 450 (a few KB), a long tail past 32 KiB.
    lengths = np.minimum(np.exp(rng.normal(np.log(450), 1.1, size=n)).astype(int) + 5, 12_000)
    total = int(lengths.sum())
    stream = rng.choice(len(vocab), size=total, p=p)
    out = []
    pos = 0
    for i in range(n):
        m = int(lengths[i])
        idx = stream[pos : pos + m]
        pos += m
        words = [vocab[j] for j in idx]
        # Sentences: a capital, a full stop and now and then a new line.
        for j in range(0, len(words), 12):
            words[j] = words[j].capitalize()
            words[min(j + 11, len(words) - 1)] += "." if j % 5 else ".\n"
        body = " ".join(words)
        sender = people[int(rng.choice(len(people), p=pp))]
        kind = rng.random()
        if kind < 0.35:  # automated mail from a template, a few sentences changed
            t = int(rng.integers(0, len(templates)))
            fill = " ".join(words[:300])
            body = f"{templates[t]} Order {100000 + i}. {fill} {templates[(t + 1) % 60]}"
        elif kind < 0.75 and out:  # a reply quoting an earlier message, its quotes and all
            k = int(rng.integers(max(0, i - 40), i))
            quoted = out[k]["from"]
            body = (
                f"{' '.join(words[:400])}\n\nOn Tue, {quoted.split('@')[0]} <{quoted}> wrote:\n> "
            )
            body += out[k]["body"][:40_000].replace("\n", "\n> ")
        if rng.random() < 0.05:  # an address seen once
            body += f"\nWrite to {vocab[int(rng.integers(30_000, 60_000))]}{i}@example.net"
        out.append(
            {
                "key": f"jmap:M{i:06d}",
                "set": "jmap",
                "source": "jmap",
                "type": "email",
                "from": sender,
                "from_name": sender.split("@")[0].replace(".", " ").title(),
                "to": [people[int(rng.integers(0, len(people)))]],
                "date": 1_500_000_000 + int(rng.integers(0, 250_000_000)),
                "subject": " ".join(words[:6]),
                "body": body,
                "labels": [labels[int(rng.integers(0, len(labels)))]],
                "read": bool(rng.random() < 0.8),
                "flagged": bool(rng.random() < 0.05),
                "threadId": f"T{i // 3}",
                "lang": "en",
                "bulk": kind < 0.35,
                "has_attachment": bool(rng.random() < 0.1),
            }
        )
    return out


def needles() -> list[dict[str, Any]]:
    return [needle_record(n) for n in json.loads(NEEDLES_JSON.read_text())]


def corpus(scale: float = 1.0, seed: int = 7) -> list[dict[str, Any]]:
    """Personal records then needles: 17,751 at scale 1. The needles are cut
    in proportion, keeping some of every class."""
    ns = needles()
    keep = max(1, round(1 / scale)) if scale < 1 else 1
    return personal(round(PERSONAL * scale), seed) + ns[::keep]
