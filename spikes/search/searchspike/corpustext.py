"""The personal corpus tokenised once, for building M3 cases in near-linear time.

evaluate.m3_cases once re-tokenised every body for every candidate phrase of
every target and scanned every body for every address, which is quadratic:
about an hour at 17,751 messages, past a build's limit. Here each body is
tokenised once and the questions M3 asks are answered from indexes. Every
answer is exactly what the plain scan gives (tests/test_corpustext.py checks
this against a copy of the old code):

- document frequencies: `_words(subject + " " + body)`, one count per message;
- the messages holding a phrase: `phrase in " ".join(_words(body))`, which is
  a substring test, so `"ab cd"` is also found in `"xab cde"`. A phrase of two
  words `a b` is found exactly where some word ending in `a` is followed by
  one starting with `b`, so candidates come from those words' postings and
  each is confirmed with the same substring test;
- the messages holding an address: `addr in body`. Wherever an address occurs,
  the run of `[\\w-]` right after its `@` is exactly its domain's first part
  (what follows it in the address, a dot, ends the run), so candidates are
  the messages with that run after an `@`, each confirmed with the same test.
"""

from __future__ import annotations

import bisect
import re
from collections.abc import Callable
from typing import Any

import numpy as np

_WORD = re.compile(r"[a-zà-ÿ]{3,}")
_AFTER_AT = re.compile(r"[\w-]*")


def words(text: str) -> list[str]:
    """Plain words for M3 cases (evaluate._words)."""
    return _WORD.findall((text or "").lower())


class Postings:
    """For each token id, the ascending indexes of the documents holding it."""

    def __init__(self, docs: list[np.ndarray], n_tokens: int) -> None:
        sizes = np.fromiter((len(d) for d in docs), dtype=np.int64, count=len(docs))
        tokens = np.concatenate(docs) if docs else np.empty(0, dtype=np.int32)
        owner = np.repeat(np.arange(len(docs), dtype=np.int32), sizes)
        order = np.argsort(tokens, kind="stable")  # stable: documents stay ascending
        self.docs = owner[order]
        self.start = np.zeros(n_tokens + 1, dtype=np.int64)
        np.cumsum(np.bincount(tokens, minlength=n_tokens), out=self.start[1:])

    def get(self, token: int) -> np.ndarray:
        return self.docs[self.start[token] : self.start[token + 1]]

    def union(self, tokens: list[int]) -> np.ndarray:
        if not tokens:
            return np.empty(0, dtype=np.int32)
        return np.unique(np.concatenate([self.get(t) for t in tokens]))


class CorpusText:
    """`jmap` (indexed views with a body) tokenised once; `needles` count only
    towards document frequencies, as in evaluate.doc_freq(jmap + needles).

    `check` is called now and then during the build (chain.check, so a build
    past its deadline stops here rather than run on)."""

    def __init__(
        self,
        jmap: list[dict[str, Any]],
        needles: list[dict[str, Any]],
        check: Callable[[str], None] = lambda what: None,
    ) -> None:
        self.jmap = jmap
        self.keys = [x["key"] for x in jmap]
        self.vocab: dict[str, int] = {}
        self.joined: list[str] = []  # " ".join(_words(body)), per jmap message
        jmap_ids: list[np.ndarray] = []
        needle_ids: list[np.ndarray] = []
        for n, r in enumerate([*jmap, *needles]):
            if n % 1000 == 0:
                check(f"tokenising message {n + 1} for M3 cases")
            body = words(r.get("body", ""))
            ids = self._ids({*words(r.get("subject", "")), *body})
            if n < len(jmap):
                self.joined.append(" ".join(body))
                jmap_ids.append(ids)
            else:
                needle_ids.append(ids)
        self.ids = jmap_ids  # each message's token ids, ascending
        self.words = list(self.vocab)
        n_tokens = len(self.words)
        everyone = [*jmap_ids, *needle_ids]
        self.df_by_id = (
            np.bincount(np.concatenate(everyone), minlength=n_tokens)
            if everyone
            else np.zeros(0, dtype=np.int64)
        )
        self.lengths = np.fromiter((len(w) for w in self.words), dtype=np.int64, count=n_tokens)
        self.postings = Postings(jmap_ids, n_tokens)
        self.position: dict[str, list[int]] = {}
        for i, k in enumerate(self.keys):
            self.position.setdefault(k, []).append(i)
        self._prefixes: list[str] | None = None  # the vocabulary, sorted
        self._suffixes: list[str] | None = None  # each word reversed, sorted
        self._domains: dict[str, list[int]] | None = None

    def _ids(self, tokens: set[str]) -> np.ndarray:
        vocab = self.vocab
        out = np.fromiter(
            (vocab.setdefault(t, len(vocab)) for t in tokens), dtype=np.int32, count=len(tokens)
        )
        out.sort()
        return out

    # --- document frequencies ---

    def df(self, word: str) -> int:
        """evaluate.doc_freq(jmap + needles)[word]."""
        t = self.vocab.get(word)
        return 0 if t is None else int(self.df_by_id[t])

    def has(self, i: int, word: str) -> bool:
        """Whether jmap message i's subject or body holds the word."""
        t = self.vocab.get(word)
        if t is None:
            return False
        ids = self.ids[i]
        p = int(np.searchsorted(ids, t))
        return p < len(ids) and int(ids[p]) == t

    def unique_words(self, i: int, longer_than: int) -> list[str]:
        """Message i's words found in no other message (jmap or needle) and
        longer than `longer_than` characters, sorted."""
        ids = self.ids[i]
        mask = (self.df_by_id[ids] == 1) & (self.lengths[ids] > longer_than)
        return sorted(self.words[t] for t in ids[mask])

    # --- phrases ---

    def _affixed(self, part: str, suffix: bool) -> list[int]:
        """Ids of the words ending (suffix) or starting with `part`."""
        if suffix:
            if self._suffixes is None:
                self._suffixes = sorted(w[::-1] for w in self.vocab)
            table, key = self._suffixes, part[::-1]
        else:
            if self._prefixes is None:
                self._prefixes = sorted(self.vocab)
            table, key = self._prefixes, part
        out = []
        for n in range(bisect.bisect_left(table, key), len(table)):
            w = table[n]
            if not w.startswith(key):
                break
            out.append(self.vocab[w[::-1] if suffix else w])
        return out

    def phrase_holders(self, a: str, b: str, most: int) -> list[str] | None:
        """The keys of the jmap messages whose body holds the phrase `a b`
        (as `"a b" in " ".join(_words(body))`), in corpus order; None if more
        than `most` do. Both words must be in the vocabulary."""
        phrase = f"{a} {b}"
        joined = self.joined
        # Messages holding both words whole: a cheap first look that settles
        # most phrases, which are too common.
        both = np.intersect1d(self.postings.get(self.vocab[a]), self.postings.get(self.vocab[b]))
        found = 0
        for j in both.tolist():
            if phrase in joined[j]:
                found += 1
                if found > most:
                    return None
        ends = self.postings.union(self._affixed(a, suffix=True))
        starts = self.postings.union(self._affixed(b, suffix=False))
        out = [self.keys[j] for j in np.intersect1d(ends, starts).tolist() if phrase in joined[j]]
        return None if len(out) > most else out

    # --- addresses ---

    def address_holders(self, addr: str) -> list[str]:
        """The keys of the jmap messages whose body holds `addr` (an address as
        evaluate's pattern finds it: local@domain.tld), in corpus order."""
        if self._domains is None:
            self._domains = {}
            for j, x in enumerate(self.jmap):
                body = x["body"]
                seen: set[str] = set()
                k = body.find("@")
                while k >= 0:
                    seen.add(_AFTER_AT.match(body, k + 1).group())  # type: ignore[union-attr]
                    k = body.find("@", k + 1)
                for d in seen:
                    self._domains.setdefault(d, []).append(j)
        domain = _AFTER_AT.match(addr.partition("@")[2]).group()  # type: ignore[union-attr]
        cands = self._domains.get(domain, [])
        return [self.keys[j] for j in cands if addr in self.jmap[j]["body"]]
