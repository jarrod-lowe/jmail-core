"""Leakage guard for generated queries in the guarded styles (plan, M4).

A query fails if it shares any word 3-gram with the target's subject or body,
if more than 30% of its content words appear in the target, or if it copies a
rare token (one found in fewer than 20 messages).

All tokenising here goes through words(): the guard, the document
frequencies behind "rare" and the sender-name exemption must split text the
same way, or a rare identifier such as AB1234 slips past the rare check.
"""

from __future__ import annotations

import re
from collections import Counter
from collections.abc import Iterable
from dataclasses import dataclass, field

STOPWORDS = set(
    [
        "a",
        "about",
        "above",
        "after",
        "again",
        "all",
        "also",
        "am",
        "an",
        "and",
        "any",
        "are",
        "as",
        "at",
        "be",
        "because",
        "been",
        "before",
        "being",
        "below",
        "between",
        "both",
        "but",
        "by",
        "can",
        "could",
        "did",
        "do",
        "does",
        "doing",
        "down",
        "during",
        "each",
        "few",
        "for",
        "from",
        "further",
        "had",
        "has",
        "have",
        "having",
        "he",
        "her",
        "here",
        "hers",
        "him",
        "his",
        "how",
        "i",
        "if",
        "in",
        "into",
        "is",
        "it",
        "its",
        "just",
        "me",
        "more",
        "most",
        "my",
        "no",
        "nor",
        "not",
        "now",
        "of",
        "off",
        "on",
        "once",
        "only",
        "or",
        "other",
        "our",
        "out",
        "over",
        "own",
        "same",
        "she",
        "should",
        "so",
        "some",
        "such",
        "than",
        "that",
        "the",
        "their",
        "them",
        "then",
        "there",
        "these",
        "they",
        "this",
        "those",
        "through",
        "to",
        "too",
        "under",
        "until",
        "up",
        "very",
        "was",
        "we",
        "were",
        "what",
        "when",
        "where",
        "which",
        "while",
        "who",
        "whom",
        "why",
        "will",
        "with",
        "would",
        "you",
        "your",
        "yours",
        "thing",
        "things",
        "something",
        "one",
    ]
)
MAX_CONTENT_SHARE = 0.30
RARE_BELOW = 20  # a token in fewer messages than this is rare


def words(text: str) -> list[str]:
    return re.findall(r"[\w']+", text.lower())


def doc_freq(texts: Iterable[str]) -> Counter[str]:
    """How many of the texts contain each token, tokenised as the guard does."""
    df: Counter[str] = Counter()
    for text in texts:
        df.update(set(words(text)))
    return df


def rare_tokens(texts: Iterable[str]) -> set[str]:
    """Tokens found in fewer than RARE_BELOW of the texts (one text per message)."""
    return {w for w, n in doc_freq(texts).items() if n < RARE_BELOW}


def content_words(text: str) -> list[str]:
    return [w for w in words(text) if w not in STOPWORDS]


def ngrams(tokens: list[str], n: int) -> set[tuple[str, ...]]:
    return {tuple(tokens[i : i + n]) for i in range(len(tokens) - n + 1)}


@dataclass
class LeakResult:
    ok: bool
    reasons: list[str] = field(default_factory=list)


def check_leakage(
    query: str,
    subject: str,
    body: str,
    rare_tokens: set[str],
    exempt: set[str] | None = None,
) -> LeakResult:
    exempt = {e.lower() for e in exempt or set()}
    reasons: list[str] = []
    q_tokens = [w for w in words(query) if w not in exempt]
    target_tokens = [*words(subject), "\u0000", *words(body)]
    shared = ngrams(q_tokens, 3) & ngrams(target_tokens, 3)
    if shared:
        reasons.append(f"shares 3-gram {' '.join(sorted(shared)[0])!r}")
    target_set = set(target_tokens)
    cw = [w for w in content_words(query) if w not in exempt]
    if cw:
        share = sum(w in target_set for w in cw) / len(cw)
        if share > MAX_CONTENT_SHARE:
            reasons.append(f"{share:.0%} of content words appear in the target")
    copied = sorted({w for w in q_tokens if w in rare_tokens and w in target_set})
    if copied:
        reasons.append(f"copies rare token(s) {copied}")
    return LeakResult(ok=not reasons, reasons=reasons)
