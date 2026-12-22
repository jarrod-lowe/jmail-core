"""Highlighting in our code (plan, M5): Snowball-stemmed token matching."""

from __future__ import annotations

import re
from dataclasses import dataclass, field

import snowballstemmer

from .leakage import STOPWORDS

_STEMMER = snowballstemmer.stemmer("english")
_WORD = re.compile(r"\w+")


@dataclass
class Token:
    text: str
    stem: str
    start: int
    end: int


@dataclass
class Highlight:
    snippet: str
    matches: int
    phrase_matches: int
    marked: set[str] = field(default_factory=set)


def tokens(text: str) -> list[Token]:
    out = []
    for m in _WORD.finditer(text):
        word = m.group(0).lower()
        out.append(Token(m.group(0), _STEMMER.stemWord(word), m.start(), m.end()))
    return out


def stem_set(text: str) -> set[str]:
    """{t.stem for t in tokens(text)}, stemming each distinct word once."""
    return {_STEMMER.stemWord(w) for w in {m.lower() for m in _WORD.findall(text)}}


def parse_query(query: str) -> tuple[list[list[str]], set[str]]:
    phrases = [[t.stem for t in tokens(p)] for p in re.findall(r'"([^"]+)"', query)]
    rest = re.sub(r'"[^"]*"', " ", query)
    terms = {t.stem for t in tokens(rest) if t.text.lower() not in STOPWORDS}
    return [p for p in phrases if p], terms


def highlight(query: str, body: str, window: int = 30) -> Highlight:
    phrases, terms = parse_query(query)
    toks = tokens(body)
    spans: list[tuple[int, int]] = []  # token index ranges [i, j)
    taken: set[int] = set()
    phrase_hits = 0
    for phrase in phrases:
        n = len(phrase)
        for i in range(len(toks) - n + 1):
            if any(k in taken for k in range(i, i + n)):
                continue
            if [t.stem for t in toks[i : i + n]] == phrase:
                spans.append((i, i + n))
                taken.update(range(i, i + n))
                phrase_hits += 1
    for i, t in enumerate(toks):
        if i not in taken and t.stem in terms:
            spans.append((i, i + 1))
            taken.add(i)
    spans.sort()
    if not toks:
        return Highlight("", 0, 0)
    starts = [s for s, _ in spans]
    best_start, best_count = 0, -1
    for s in starts or [0]:
        lo = max(0, s - 3)
        count = sum(1 for a, b in spans if a >= lo and b <= lo + window)
        if count > best_count:
            best_start, best_count = lo, count
    hi = min(len(toks), best_start + window)
    pieces: list[str] = []
    i = best_start
    span_at = {a: b for a, b in spans}
    while i < hi:
        if i in span_at and span_at[i] <= hi:
            j = span_at[i]
            pieces.append("[" + body[toks[i].start : toks[j - 1].end] + "]")
            i = j
        else:
            pieces.append(toks[i].text)
            i += 1
    marked = {toks[k].text.lower() for k in taken}
    return Highlight(" ".join(pieces), len(spans), phrase_hits, marked)
