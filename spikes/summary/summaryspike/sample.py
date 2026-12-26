"""Which threads to use, with a fixed seed: Enron's for tuning, and five of the
owner's own for them to look at. Only the chosen threads are returned to be saved.
"""

from __future__ import annotations

import random
from collections import Counter
from typing import Any, NamedTuple, Protocol

from .safety import SafeError
from .threads import Thread

KINDS = ("personal", "transactional", "bulk")
# Five of the owner's: single emails of each kind, and a longer thread.
LOOK = {"conversation": 1, "personal": 1, "bulk": 1, "transactional": 2}
TRIES = 12  # threads read for one place, at most
ENOUGH = 100  # characters of text, not counting spaces: less is hardly worth a summary
# Many people share these, so an address stands for the domain when threads are counted.
PROVIDERS = set(
    [
        "gmail.com",
        "googlemail.com",
        "outlook.com",
        "hotmail.com",
        "live.com",
        "yahoo.com",
        "icloud.com",
        "me.com",
        "bigpond.com",
        "aol.com",
        "protonmail.com",
        "proton.me",
        "xtra.co.nz",
    ]
)


class Info(NamedTuple):
    size: int
    kind: str
    domain: str
    senders: int = 1


class Source(Protocol):
    def index(self) -> dict[str, Info]: ...
    def load(self, ref: str) -> Thread: ...


def domain_of(sender: str) -> str:
    domain = sender.rpartition("@")[2]
    return sender if domain in PROVIDERS else domain


def length(size: int) -> str:
    return "1" if size == 1 else "2-5" if size <= 5 else "6-10" if size <= 10 else "11+"


def _keep(threads: dict[str, Thread], thread: Thread, tid: str) -> None:
    thread.id = tid
    threads[tid] = thread


def draw(
    source: Source, lengths: dict[str, int], seed: int
) -> tuple[dict[str, Any], dict[str, Thread]]:
    """The tuning threads: so many of each length, real conversations first."""
    rng, index = random.Random(seed), source.index()
    chosen, short = [], {}
    for part, n in lengths.items():
        refs = [ref for ref in sorted(index) if length(index[ref].size) == part]
        rng.shuffle(refs)
        refs.sort(key=lambda ref: KINDS.index(index[ref].kind))
        found: list[tuple[str, str, Thread]] = []
        for ref in refs:
            if len(found) == n:
                break
            thread = source.load(ref)
            if any(m.body.strip() for m in thread.messages):
                found.append((part, index[ref].kind, thread))
        chosen += found
        if len(found) < n:
            short[part] = n - len(found)
    rng.shuffle(chosen)
    rows, threads = [], {}
    for i, (part, kind, thread) in enumerate(chosen, 1):
        rows.append({"id": f"u{i:03}", "part": part, "kind": kind})
        _keep(threads, thread, rows[-1]["id"])
    return {"seed": seed, "threads": rows, "short": short}, threads


def _between_people(info: Info) -> bool:
    return info.kind == "personal" and info.senders > 1


def _worth_a_look(thread: Thread, size: int) -> bool:
    said = [n for m in thread.messages if (n := len("".join(m.body.split())))]
    return sum(said) >= ENOUGH and (size == 1 or len(said) > 1)


def choose(source: Source, seed: int) -> tuple[dict[str, Any], dict[str, Thread]]:
    """Five of the owner's threads, from five senders' domains, and what they are
    short of. Threads are read one at a time, until one will do."""
    rng, index = random.Random(seed), source.index()
    groups: dict[str, list[str]] = {name: [] for name in LOOK}
    for ref in sorted(index):
        groups["conversation" if index[ref].size > 1 else index[ref].kind].append(ref)
    for refs in groups.values():
        rng.shuffle(refs)
    # Between people first, then other personal mail, then notifications.
    groups["conversation"].sort(
        key=lambda ref: (not _between_people(index[ref]), index[ref].kind != "personal")
    )
    rows: list[dict[str, Any]] = []
    threads: dict[str, Thread] = {}
    domains: set[str] = set()
    tried: set[str] = set()

    def take(name: str) -> bool:
        tries = 0
        for ref in groups[name]:
            info = index[ref]
            domain = info.domain.rpartition("@")[2]
            if ref in tried or domain in domains:
                continue
            if tries == TRIES:
                break
            tries += 1
            tried.add(ref)
            thread = source.load(ref)
            if _worth_a_look(thread, info.size):
                domains.add(domain)
                tid = f"s{seed}-{len(rows) + 1}"
                people = info.size == 1 or _between_people(info)
                rows.append({"id": tid, "part": name, "people": people})
                _keep(threads, thread, tid)
                return True
        return False

    short: Counter[str] = Counter()
    for name, n in LOOK.items():
        short[name] = n - sum(take(name) for _ in range(n))
    for _ in range(short.total()):  # what a group can't fill comes from another
        if not any(take(name) for name in LOOK):
            break
    if not rows:
        raise SafeError("no thread in the old mail will do")
    short["conversation between people"] = sum(not r["people"] for r in rows)
    short["threads in all"] = sum(LOOK.values()) - len(rows)
    rng.shuffle(rows)
    return {"seed": seed, "threads": rows, "short": dict(+short)}, threads
