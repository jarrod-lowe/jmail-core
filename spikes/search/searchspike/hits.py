"""Which members of a target's near-duplicate cluster count as a hit (plan, M4).

Another cluster member counts only if it also satisfies everything identifying
in the query: each code, ID, number, email address or quoted phrase in the
query text, and each structured filter (sender, date range, label). Templated
mail (receipts differing only in an order number) clusters together but
answers different queries, so for the codes/IDs style only the target counts.
"""

from __future__ import annotations

import re
import time
from typing import Any

from .metadata import indexed_text

_QUOTED = re.compile(r'"([^"]+)"')
_EMAIL = re.compile(r"[\w.+-]+@[\w-]+(?:\.[\w-]+)+")
_NUMBERISH = re.compile(r"[\w.,+/-]*\d[\w.,+/-]*")


def identifying_parts(query: str) -> list[str]:
    """Quoted phrases, email addresses and tokens with a digit, lower-cased."""
    text = query.lower()
    parts = [p.strip() for p in _QUOTED.findall(text) if p.strip()]
    text = _QUOTED.sub(" ", text)
    parts += _EMAIL.findall(text)
    text = _EMAIL.sub(" ", text)
    parts += [t.strip(".,/+-") for t in _NUMBERISH.findall(text) if t.strip(".,/+-")]
    return parts


def _alnum(text: str) -> str:
    return re.sub(r"[^0-9a-z]", "", text.lower())


def _contains(text: str, part: str) -> bool:
    low = text.lower()
    if part in low:
        return True
    squashed = _alnum(part)
    return bool(squashed) and any(ch.isdigit() for ch in squashed) and squashed in _alnum(text)


def _day(d: str) -> int:
    return int(time.mktime(time.strptime(d, "%Y-%m-%d")))


def satisfies_filters(rec: dict[str, Any], f: dict[str, Any] | None) -> bool:
    if not f:
        return True
    person = (f.get("person") or "").lower()
    if person and person not in {rec.get("from", ""), *(rec.get("to") or [])}:
        return False
    if f.get("label") and f["label"] not in (rec.get("labels") or []):
        return False
    date = rec.get("date") or 0
    if f.get("after") and date < _day(f["after"]):
        return False
    return not (f.get("before") and date > _day(f["before"]) + 86399)


def accepted_hits(query: dict[str, Any], cluster: list[dict[str, Any]]) -> list[str]:
    """Keys that count as finding the target: the target, plus qualifying cluster members."""
    target = query["target"]
    if query["style"] == "codes":
        return [target]
    parts = identifying_parts(query["query"])
    flt = query.get("filters") if query["style"] == "filters" else None
    out = {target}
    for rec in cluster:
        text = indexed_text(rec)  # only what the index holds can match
        if all(_contains(text, p) for p in parts) and satisfies_filters(rec, flt):
            out.add(rec["key"])
    return sorted(out)
