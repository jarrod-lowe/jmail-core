"""Which threads to use: the parts in config.SAMPLE, with a fixed seed.

A source lists its threads with their size, kind and sender's domain. A limited
number of candidates are then read for the rest, one at a time and in memory, and
only the chosen threads are returned to be saved.
"""

from __future__ import annotations

import random
from collections import Counter
from collections.abc import Callable, Iterable
from concurrent.futures import ThreadPoolExecutor
from typing import Any, NamedTuple, Protocol

from .config import DOMAIN_SHARE, MARK_SETS, MINIMUMS, Part
from .threads import Thread, features

KINDS = ("personal", "transactional", "bulk")
SCAN = 300  # candidates read for each part and kind
# People share these, so there the limit is on each address, not the domain.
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

Row = dict[str, Any]


class Info(NamedTuple):
    size: int
    kind: str
    domain: str


class Source(Protocol):
    def index(self) -> dict[str, Info]: ...
    def load(self, ref: str) -> Thread: ...


def domain_of(sender: str) -> str:
    domain = sender.rpartition("@")[2]
    return sender if domain in PROVIDERS else domain


def length(size: int) -> str:
    return "1" if size == 1 else "2-5" if size <= 5 else "6-10" if size <= 10 else "11+"


def fits(part: Part, size: int) -> bool:
    return part.length == length(size) or (part.length == "2+" and size > 1)


def waterfill(n: int, available: dict[str, int]) -> dict[str, int]:
    """Share n out evenly, passing on what a group can't fill."""
    out = dict.fromkeys(available, 0)
    while n and any(out[k] < available[k] for k in out):
        for k in out:
            if n and out[k] < available[k]:
                out[k] += 1
                n -= 1
    return out


def foreign(row: Row) -> bool:
    return row["lang"] not in ("en", "und")


TESTS: dict[str, Callable[[Row], bool]] = {
    "very long": lambda r: r["very_long"],
    "not English": foreign,
    "action, date or amount": lambda r: r["action"],
}


def _candidates(
    index: dict[str, Info], part: Part, limit: int, scan: int, rng: random.Random
) -> list[Row]:
    """Threads to read for a part: real conversations first where any kind will do,
    and only a few times what one domain may supply."""
    refs = [ref for ref in sorted(index) if fits(part, index[ref].size)]
    rng.shuffle(refs)
    if "any" in part.kinds:
        refs.sort(key=lambda ref: KINDS.index(index[ref].kind))
    read: Counter[str] = Counter()
    domains: Counter[str] = Counter()
    out = []
    for ref in refs:
        info = index[ref]
        kind = "any" if "any" in part.kinds else info.kind
        if read[kind] < scan and domains[info.domain] < 3 * limit:
            read[kind] += 1
            domains[info.domain] += 1
            out.append({"ref": ref, "source": part.source, "part": part.length, "kind": info.kind})
            out[-1]["domain"] = info.domain
    return out


class _Picker:
    def __init__(self, parts: list[Part], rows: list[Row], limit: int) -> None:
        self.parts, self.rows, self.limit = parts, rows, limit
        self.room = {(p.source, p.length, k): n for p in parts for k, n in p.kinds.items()}
        self.any = {(p.source, p.length) for p in parts if "any" in p.kinds}
        self.domains: Counter[str] = Counter()
        self.chosen: dict[tuple[str, str], Row] = {}

    def take(self, wanted: Callable[[Row], bool], need: float) -> None:
        got = sum(wanted(r) for r in self.chosen.values())
        for r in self.rows:
            where = r["source"], r["part"]
            slot = (*where, "any" if where in self.any else r["kind"])
            key = r["source"], r["ref"]
            capped = r["source"] == "mail" and self.domains[r["domain"]] >= self.limit
            if got < need and key not in self.chosen and self.room[slot] and not capped:
                if not wanted(r):
                    continue
                self.chosen[key] = r
                self.room[slot] -= 1
                self.domains[r["domain"]] += r["source"] == "mail"
                got += 1

    def share_out_the_rest(self) -> None:
        """What one kind couldn't fill goes to the part's other kinds."""
        for p in self.parts:
            left = sum(self.room[p.source, p.length, k] for k in p.kinds)
            for k in p.kinds:
                self.room[p.source, p.length, k] = left
                self.take(lambda r: True, len(self.chosen) + left)
                left = self.room[p.source, p.length, k]
                self.room[p.source, p.length, k] = 0


def _spread(rows: Iterable[Row], n: int) -> list[Row]:
    """n of them, evenly by kind."""
    groups: dict[str, list[Row]] = {k: [] for k in KINDS}
    for r in rows:
        groups[r["kind"]].append(r)
    share = waterfill(n, {k: len(v) for k, v in groups.items()})
    return [r for k in KINDS for r in groups[k][: share[k]]]


def _incremental(rows: list[Row], parts: list[Part]) -> list[Row]:
    usable = sorted((r for r in rows if r["messages"] >= 3), key=lambda r: r["very_long"])
    out = []
    for p in parts:
        mine = [r for r in usable if (r["source"], r["part"]) == (p.source, p.length)]
        out += _spread(mine, p.incremental)
    rest = [r for r in usable if r not in out]
    rest.sort(key=lambda r: r["source"] != "enron")
    return out + rest[: sum(p.incremental for p in parts) - len(out)]


def _marking(rows: list[Row], incremental: list[Row], parts: list[Part]) -> list[dict[str, str]]:
    """The sets the owner marks, with no very long threads."""
    usable = [r for r in rows if not r["very_long"]]
    steps = {r["id"] for r in incremental}
    out: list[dict[str, str]] = []

    def add(mode: str, n: int, wanted: Callable[[Row], bool]) -> None:
        used = {x["id"] for x in out}
        found = [r for r in usable if r["id"] not in used and wanted(r)]
        if mode == "incremental":
            found = [r for r in found if r["id"] in steps]
        else:
            found.sort(key=lambda r: r["id"] in steps)
        out.extend({"id": r["id"], "mode": mode} for r in _spread(found, n))

    modes = {"incremental": "mark_incremental", "whole": "mark_whole"}
    for mode, name in modes.items():
        for p in parts:
            here = (p.source, p.length)
            add(mode, getattr(p, name), lambda r, h=here: (r["source"], r["part"]) == h)
    for mode, name in modes.items():  # make up what a part was short of
        have = sum(x["mode"] == mode for x in out)
        add(mode, sum(getattr(p, name) for p in parts) - have, lambda r: True)
    add("whole", min(MARK_SETS, sum(p.mark_whole for p in parts) * 2) - len(out), lambda r: True)
    return out


def draw(
    sources: dict[str, Source],
    parts: list[Part],
    seed: int,
    scan: int = SCAN,
    prefix: str = "t",
    minimums: dict[str, int] = MINIMUMS,
    spy: Callable[[Any], None] = lambda rows: None,
) -> tuple[dict[str, Any], dict[str, Thread]]:
    """The sample (which says nothing of the mail) and the chosen threads."""
    rng = random.Random(seed)
    index = {name: src.index() for name, src in sources.items()}
    own = sum(sum(p.kinds.values()) for p in parts if p.source == "mail")
    limit = max(1, int(own * DOMAIN_SHARE))
    found = []
    for p in parts:
        most = limit if p.source == "mail" else 10**9
        found += _candidates(index[p.source], p, most, scan, rng)

    def look(row: Row) -> Row | None:
        thread = sources[row["source"]].load(row["ref"])
        if not any(m.body.strip() for m in thread.messages):
            return None
        size = index[row["source"]][row["ref"]].size
        return {**features(thread), **row, "messages": size}

    with ThreadPoolExecutor(8) as pool:
        rows = [r for r in pool.map(look, found) if r]
    picker = _Picker(parts, rows, limit)
    for name, need in minimums.items():
        picker.take(TESTS[name], need)
    picker.take(lambda r: True, float("inf"))
    picker.share_out_the_rest()
    chosen = list(picker.chosen.values())
    spy([dict(r) for r in chosen])

    shown: list[Row] = []
    for p in parts:
        taken = {(r["source"], r["ref"]) for r in (*chosen, *shown)}
        left = [
            r
            for r in rows
            if (r["source"], r["part"]) == (p.source, p.length)
            and (r["source"], r["ref"]) not in taken
            and not r["very_long"]
        ]
        shown += _spread(left, p.screen)
    rng.shuffle(chosen)

    threads: dict[str, Thread] = {}
    for i, row in enumerate([*chosen, *shown], 1):
        row["id"] = f"{prefix}{i:03}"
        del row["domain"]
        thread = sources[row["source"]].load(row.pop("ref"))
        thread.id = row["id"]
        threads[row["id"]] = thread

    have = Counter((r["source"], r["part"]) for r in chosen)
    short = {
        f"{p.source} {p.length}": n
        for p in parts
        if (n := sum(p.kinds.values()) - have[p.source, p.length]) > 0
    }
    for name, need in minimums.items():
        if (n := need - sum(TESTS[name](r) for r in chosen)) > 0:
            short[name] = n
    incremental = _incremental(chosen, parts)
    mine = index.get("mail", {}).values()
    sample = {
        "seed": seed,
        "threads": chosen,
        "screen": [r["id"] for r in shown],
        "screen_sources": [r["source"] for r in shown],
        "incremental": [r["id"] for r in incremental],
        "marking": _marking(chosen, incremental, parts),
        # The owner's real mix, to weight costs by.
        "mailbox": {
            "threads": len(mine),
            "messages": sum(i.size for i in mine),
            "mix": dict(Counter(f"{length(i.size)}|{i.kind}" for i in mine)),
        },
        "short": short,
    }
    return sample, threads
