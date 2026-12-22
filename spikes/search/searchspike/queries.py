"""Known-item query generation by the model, with the leakage guard (plan, M4)."""

from __future__ import annotations

from collections.abc import Callable
from datetime import UTC, datetime
from pathlib import Path
from typing import Any

from .leakage import check_leakage, words
from .llm import parse_json_reply
from .metadata import indexed_view

PROMPTS = Path(__file__).resolve().parent.parent / "prompts"
# One try and one regeneration. With Haiku 4.5, attempts 3 and 4 took about
# half of stage 1's generation calls for about one acceptance in twenty: a new
# target is cheaper (SEARCH-SPIKE.md, M4 part 1).
MAX_ATTEMPTS = 2
# Stage 1's first Haiku 4.5 run allowed four. Its cached replies show which
# targets each style took then, so later styles walk that run's pools and
# reuse its replies (evaluate._first_pools).
LEGACY_ATTEMPTS = 4

STYLES: dict[str, dict[str, Any]] = {
    "keyword": {
        "name": "exact keyword or phrase",
        "rules": "a few words a person would type; copying words from the email is fine.",
        "guarded": False,
    },
    "paraphrase": {
        "name": "paraphrase or vague description",
        "rules": "describe what the email was about in your own words; don't reuse its "
        "distinctive words or any phrase from it.",
        "guarded": True,
    },
    "meaning": {
        "name": "meaning-based",
        "rules": "ask for the information it contains, as a question or need, in different "
        "words from the email.",
        "guarded": True,
    },
    "sender": {
        "name": "sender plus topic",
        "rules": "the sender's name (as a person would say it) plus the topic in your own words.",
        "guarded": True,
    },
    "filters": {
        "name": "filters plus text",
        "rules": "a short text query plus structured filters a person would remember: the "
        "sender's address as person, a loose date range of a month or more, and/or a label.",
        "guarded": False,
    },
    "codes": {
        "name": "codes and IDs",
        "rules": "one code, order number, reference or address taken from 'Codes found in it'.",
        "guarded": False,
    },
}
SHAPES = {
    "filters": '{"query": "...", "filters": {"person": "address or null", '
    '"after": "YYYY-MM-DD or null", "before": "YYYY-MM-DD or null", "label": "label or null"}}',
}


def _fmt_date(epoch: int | None) -> str:
    return datetime.fromtimestamp(epoch, UTC).strftime("%Y-%m-%d") if epoch else "unknown"


def build_prompt(target: dict[str, Any], style: str, neighbours: list[str], avoid: str) -> str:
    tpl = (PROMPTS / "known_item.txt").read_text()
    spec = STYLES[style]
    return tpl.format(
        style_name=spec["name"],
        style_rules=spec["rules"],
        avoid=avoid,
        shape=SHAPES.get(style, '{"query": "..."}'),
        subject=target.get("subject", ""),
        from_name=target.get("from_name", ""),
        from_addr=target.get("from", ""),
        date=_fmt_date(target.get("date")),
        labels=", ".join(target.get("labels") or []),
        codes=target.get("codes", "") or "none",
        body=(target.get("body") or "")[:8000],  # about 2,000 tokens
        neighbours="\n".join(neighbours) or "(none)",
    )


def generate_known_item(
    llm: Any,
    target: dict[str, Any],
    style: str,
    neighbours: list[str],
    rare: set[str],
    validate_filters: Callable[[dict[str, Any], dict[str, Any]], bool],
    max_attempts: int = MAX_ATTEMPTS,
) -> dict[str, Any] | None:
    """Returns the accepted query, or None if the target must be replaced.

    The model sees, and filters are checked against, only the indexed view of
    the target, so it can't write a query from text the index never saw.
    """
    target = indexed_view(target)
    if style == "codes" and not (target.get("codes") or "").strip():
        return None
    spec = STYLES[style]
    exempt = set(words(target.get("from_name") or "")) if style == "sender" else set()
    reasons: list[str] = []
    avoid = ""
    for attempt in range(1, max_attempts + 1):
        prompt = build_prompt(target, style, neighbours, avoid)
        reply = llm.complete(prompt, cache_key=f"ki:{target['key']}:{style}:{attempt}")
        try:
            data = parse_json_reply(reply)
            query = str(data["query"]).strip()
        except (ValueError, KeyError, TypeError):
            reasons.append("unparseable reply")
            continue
        filters = data.get("filters") or {}
        if not query:
            reasons.append("empty query")
            continue
        if spec["guarded"]:
            check = check_leakage(
                query, target.get("subject", ""), target.get("body", ""), rare, exempt
            )
            if not check.ok:
                reasons += check.reasons
                avoid = (
                    "A previous attempt was rejected because it "
                    + "; ".join(check.reasons)
                    + ". Use different words."
                )
                continue
        if style == "filters" and not validate_filters(filters, target):
            reasons.append("filters not true of the target")
            avoid = "A previous attempt's filters were not true of the target."
            continue
        return {
            "style": style,
            "target": target["key"],
            "query": query,
            "filters": filters,
            "attempts": attempt,
            "rejections": attempt - 1,
            "reasons": reasons,
        }
    return None
