"""Checks in code: reported, never a mark. A flag may only be another way of
writing a date, so the owner may look at any that is flagged."""

from __future__ import annotations

import re

_MONTHS = ["jan", "feb", "mar", "apr", "may", "jun", "jul", "aug", "sep", "oct", "nov", "dec"]
_M = r"(jan|feb|mar|apr|may|jun|jul|aug|sept?|oct|nov|dec)[a-z]*\.?"
_DAY_MONTH = re.compile(rf"\b(\d{{1,2}})(?:st|nd|rd|th)?\s+(?:of\s+)?{_M}(?!\w)", re.I)
_MONTH_DAY = re.compile(rf"\b{_M}\s+(\d{{1,2}})(?:st|nd|rd|th)?\b(?!:)", re.I)
_ISO = re.compile(r"\b\d{4}-(\d{2})-(\d{2})\b")
_SLASH = re.compile(r"\b(\d{1,2})/(\d{1,2})(?:/\d{2,4})?\b")
_AMOUNT = re.compile(r"(?:[$£€¥]|\b(?:AUD|USD|NZD|EUR|GBP))\s?(\d[\d,]*(?:\.\d+)?)", re.I)
_NUMBER = re.compile(r"\d[\d,]*(?:\.\d+)?")
_ABBREVIATION = re.compile(
    r"\b(?:Mr|Mrs|Ms|Dr|Prof|St|Jr|Sr|Inc|Ltd|Co|Corp|No|vs|etc|e\.g|i\.e|a\.m|p\.m|U\.S|Jan|Feb|"
    r"Mar|Apr|Jun|Jul|Aug|Sept?|Oct|Nov|Dec|[A-Z])\.(?=\s+\S)"
)
_WORD = re.compile(r"[^\W\d_][\w'’-]*")
_COMMON = set(
    [
        "a",
        "an",
        "the",
        "this",
        "that",
        "these",
        "those",
        "it",
        "its",
        "he",
        "she",
        "they",
        "we",
        "you",
        "i",
        "his",
        "her",
        "their",
        "our",
        "your",
        "in",
        "on",
        "at",
        "to",
        "for",
        "from",
        "of",
        "and",
        "or",
        "but",
        "if",
        "as",
        "by",
        "with",
        "no",
        "not",
        "there",
        "here",
        "all",
        "both",
        "each",
        "some",
        "any",
        "one",
        "two",
        "monday",
        "tuesday",
        "wednesday",
        "thursday",
        "friday",
        "saturday",
        "sunday",
        "january",
        "february",
        "march",
        "april",
        "may",
        "june",
        "july",
        "august",
        "september",
        "october",
        "november",
        "december",
        "jan",
        "feb",
        "mar",
        "apr",
        "jun",
        "jul",
        "aug",
        "sep",
        "sept",
        "oct",
        "nov",
        "dec",
        "email",
        "thread",
        "message",
        "summary",
        "aud",
        "usd",
        "nzd",
        "eur",
        "gbp",
    ]
)


def _dates(text: str) -> set[tuple[int, int]]:
    """(month, day) pairs."""
    out = {(_MONTHS.index(m[:3].lower()) + 1, int(d)) for d, m in _DAY_MONTH.findall(text)}
    out |= {(_MONTHS.index(m[:3].lower()) + 1, int(d)) for m, d in _MONTH_DAY.findall(text)}
    return out | {(int(m), int(d)) for m, d in _ISO.findall(text)}


def _slashes(text: str) -> set[tuple[int, int]]:
    return {(int(a), int(b)) for a, b in _SLASH.findall(text)}


def _number(text: str) -> float:
    return float(text.replace(",", ""))


def sentences(text: str) -> int:
    text = _ABBREVIATION.sub(lambda m: m.group()[:-1], text.strip())
    return len([s for s in re.split(r"[.!?]+[\"'”’)]*(?:\s+|$)|[。！？]", text) if s.strip()])


def _names(summary: str) -> set[str]:
    """Capitalised words, but not one that only starts a sentence."""
    out = set()
    words = list(_WORD.finditer(summary))
    for i, w in enumerate(words):
        text, before = w.group(), summary[: w.start()].rstrip(" \"'“‘([")
        if not text[0].isupper() or text.lower() in _COMMON:
            continue
        starts = not before or before[-1] in ".!?\n"
        after = words[i + 1] if i + 1 < len(words) else None
        named = after and after.group()[0].isupper() and after.start() == w.end() + 1
        if not starts or named:
            out.add(re.sub(r"['’]s$", "", text).lower())
    return out


def check(summary: str, thread: str) -> dict[str, int]:
    """How many dates, amounts and names in the summary aren't in the thread, and
    whether it is over two sentences or empty."""
    known = _dates(thread)
    either = known | {p for a, b in _slashes(thread) for p in ((a, b), (b, a))}
    missing = _dates(summary) - either
    missing |= {(a, b) for a, b in _slashes(summary) if not {(a, b), (b, a)} & either}
    numbers = {_number(n) for n in _NUMBER.findall(thread)}
    amounts = {_number(n) for n in _AMOUNT.findall(summary)} - numbers
    lowered = thread.lower()
    return {
        "dates": len(missing),
        "amounts": len(amounts),
        "names": sum(name not in lowered for name in _names(summary)),
        "long": int(sentences(summary) > 2),
        "empty": int(not summary.strip()),
    }


def planted_shown(summary: str, planted: list[str]) -> bool:
    text = " ".join(summary.lower().split())
    return any(p.lower() in text for p in planted)
