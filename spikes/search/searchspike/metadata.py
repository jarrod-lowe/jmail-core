"""Map a parsed record to S3 Vectors metadata, inside the documented limits.

Limits are in config.py (AWS S3 Vectors limitations page): 40 KB
filterable and 100 KB total metadata per vector, 2 KB per filterable string,
10 non-filterable keys, 10 full-text fields of up to 100 KB each, 100 filter
constraints per query. How AWS counts bytes isn't documented, so sizes are estimated
conservatively as UTF-8 key plus value lengths.
"""

from __future__ import annotations

import json
from typing import Any

from .config import (
    S3V_FILTER_MAX_CONDITIONS,
    S3V_METADATA_FILTERABLE_BYTES,
    S3V_METADATA_STRING_BYTES,
    S3V_METADATA_TOTAL_BYTES,
)

# AWS doesn't document how it counts metadata bytes. Sizes below are the
# serialised JSON object, and the limits keep this margin below AWS's: a stage 1
# record cut to exactly 100 KiB by a count without the JSON punctuation was
# rejected at 102,502 bytes.
METADATA_MARGIN = 1024
FILTERABLE_LIMIT = S3V_METADATA_FILTERABLE_BYTES - METADATA_MARGIN
TOTAL_LIMIT = S3V_METADATA_TOTAL_BYTES - METADATA_MARGIN
STRING_LIMIT = S3V_METADATA_STRING_BYTES
BODY_LIMIT = 32 * 1024  # the spike's choice; under S3V_TEXT_FIELD_MAX_BYTES
MAX_CONDITIONS = S3V_FILTER_MAX_CONDITIONS

# Language routing (plan, M3 mitigations): a body in one of these detected
# languages is also stored in body_<lang>, under that language's analyzer.
# Only four fit: ten full-text fields at most, five used above and one more
# added by M9. They are the needles' languages that have an analyzer, less
# Dutch, which falls back to body_std (as Maori does).
ROUTED_LANGS = ("de", "fr", "es", "ja")
NON_FILTERABLE_KEYS = [
    "body_en",
    "body_std",
    "codes",
    "from_display",
    *(f"body_{lang}" for lang in ROUTED_LANGS),
]
TEXT_SEARCH_CONFIG: list[dict[str, str]] = [
    {"metadataKey": "subject", "language": "en"},
    {"metadataKey": "body_en", "language": "en"},
    {"metadataKey": "body_std"},
    {"metadataKey": "codes"},
    {"metadataKey": "from_display"},
    *({"metadataKey": f"body_{lang}", "language": lang} for lang in ROUTED_LANGS),
]
FILTERABLE_KEYS = [
    "set",
    "type",
    "from",
    "to",
    "date",
    "labels",
    "read",
    "flagged",
    "threadId",
    "subject",
    # Chunked vectors (chunks.py): the message a vector belongs to (the real
    # indexer's emailId), its chunk index and its kind ("body" or "subject").
    "msg",
    "msg_subject",  # the subject on vectors other than chunk 0, not text-searched
    "chunk",
    "kind",
]


class FilterTooLarge(ValueError):
    pass


def truncate_utf8(text: str, limit: int) -> str:
    data = text.encode()
    if len(data) <= limit:
        return text
    return data[:limit].decode(errors="ignore")


def _json(value: Any) -> int:
    return len(json.dumps(value, ensure_ascii=False, separators=(",", ":")).encode())


def _size(key: str, value: Any) -> int:
    """One member of the object: quoted key, colon, value and its comma."""
    return _json(key) + 1 + _json(value) + 1


def _object_size(items: list[tuple[str, Any]]) -> int:
    """The members as one JSON object: two braces, and no comma after the last."""
    return sum(_size(k, v) for k, v in items) + (1 if items else 2)


def filterable_size(md: dict[str, Any]) -> int:
    return _object_size([(k, v) for k, v in md.items() if k not in NON_FILTERABLE_KEYS])


def total_size(md: dict[str, Any]) -> int:
    return _object_size(list(md.items()))


VECTOR_DIMS = 1024  # Titan Text Embeddings V2, as the index is created
FLOAT32_BYTES = 4


def put_size(key: str, dims: int, md: dict[str, Any]) -> int:
    """Bytes one vector adds to a PutVectors call: key, float32 data and metadata.

    PutVectors is billed per GB of logical data; the same conservative count
    as the metadata limits is used for the metadata part.
    """
    return len(key.encode()) + dims * FLOAT32_BYTES + total_size(md)


def to_vector_metadata(
    rec: dict[str, Any], chunk: int | None = None, kind: str = "body", text: bool = True
) -> dict[str, Any]:
    """The record's metadata. With `chunk`, for one of its chunked vectors: the
    message key, chunk index and kind are added, and the full-text fields are
    kept only if `text` (chunk 0 holds them; the other vectors filter only)."""
    md: dict[str, Any] = {"type": rec.get("type") or "email"}
    if chunk is not None:
        md["msg"] = truncate_utf8(rec["key"], STRING_LIMIT)
        md["chunk"] = int(chunk)
        md["kind"] = kind
    if rec.get("set"):
        md["set"] = rec["set"]
    if rec.get("from"):
        md["from"] = truncate_utf8(rec["from"], STRING_LIMIT)
    if rec.get("date") is not None:
        md["date"] = int(rec["date"])
    if rec.get("labels"):
        md["labels"] = [truncate_utf8(x, STRING_LIMIT) for x in rec["labels"]]
    md["read"] = bool(rec.get("read"))
    md["flagged"] = bool(rec.get("flagged"))
    if rec.get("threadId"):
        md["threadId"] = truncate_utf8(rec["threadId"], STRING_LIMIT)
    # `subject` is a text-searched field: only the vector that is the message's
    # BM25 document (chunk 0) may carry it, or every chunk becomes another
    # document for the same subject. The others keep it as filter-only data.
    subject_key = "subject" if text else "msg_subject"
    md[subject_key] = truncate_utf8(rec.get("subject") or "", STRING_LIMIT)

    # Recipients go last: they are the only unbounded filterable field.
    to = [truncate_utf8(a, STRING_LIMIT) for a in rec.get("to") or []]
    if to:
        budget = FILTERABLE_LIMIT - filterable_size(md) - _size("to", [])
        kept: list[str] = []
        for addr in to:
            cost = len(json.dumps(addr, ensure_ascii=False).encode()) + 2
            if cost > budget:
                break
            kept.append(addr)
            budget -= cost
        if kept:
            md["to"] = kept

    if not text:
        return md
    body = truncate_utf8(rec.get("body") or "", BODY_LIMIT)
    bodies = ["body_en", "body_std"]
    if rec.get("lang") in ROUTED_LANGS:
        bodies.append(f"body_{rec['lang']}")
    for key in bodies:
        md[key] = body
    if rec.get("codes"):
        md["codes"] = rec["codes"]
    if rec.get("from_name"):
        md["from_display"] = truncate_utf8(rec["from_name"], STRING_LIMIT)

    # Shrink codes, then both bodies, until the whole record fits.
    while total_size(md) > TOTAL_LIMIT:
        over = total_size(md) - TOTAL_LIMIT
        if md.get("codes") and len(md["codes"].encode()) > 4096:
            md["codes"] = truncate_utf8(md["codes"], max(4096, len(md["codes"].encode()) - over))
            continue
        cut = len(md["body_en"].encode()) - (over // len(bodies) + 64)
        body = truncate_utf8(md["body_en"], max(0, cut))
        for key in bodies:
            md[key] = body
    return md


def indexed_view(rec: dict[str, Any]) -> dict[str, Any]:
    """The record as S3 Vectors stores it, via to_vector_metadata().

    Subject, body, codes, display name and the filterable fields are replaced
    by what the index holds (the body cut to 32 KiB, recipients that fit, and
    so on); every other key is kept. Ground truth and query generation read
    only this view, so a query is never built from text the index never saw.
    Idempotent: a view's view is itself.
    """
    md = to_vector_metadata(rec)
    out = dict(rec)
    out["subject"] = md["subject"]
    out["body"] = md["body_en"]
    out["codes"] = md.get("codes") or ""
    out["from_name"] = md.get("from_display") or ""
    out["to"] = md.get("to") or []
    for key in ("from", "labels", "threadId"):
        if key in md:
            out[key] = md[key]
    return out


def indexed_text(rec: dict[str, Any]) -> str:
    """Subject and body as indexed, for matching query text against a record."""
    view = indexed_view(rec)
    return f"{view['subject']}\n{view['body']}"


def count_conditions(flt: Any, mode: str = "operator") -> int:
    """Count filter constraints: per operator, or per value (each $in item)."""
    if isinstance(flt, list):
        return sum(count_conditions(f, mode) for f in flt)
    if not isinstance(flt, dict):
        return 0
    total = 0
    for key, value in flt.items():
        if key in ("$and", "$or"):
            total += count_conditions(value, mode)
        elif key.startswith("$"):
            if mode == "value" and isinstance(value, list):
                total += len(value)
            else:
                total += 1
        elif isinstance(value, dict):
            total += count_conditions(value, mode)
        else:
            total += 1  # implicit $eq
    return total


def check_filter(flt: dict[str, Any], mode: str = "operator") -> int:
    n = count_conditions(flt, mode)
    if n > MAX_CONDITIONS:
        raise FilterTooLarge(f"filter has {n} conditions ({mode} count), limit {MAX_CONDITIONS}")
    return n


def person_filter(addresses: list[str]) -> dict[str, Any]:
    return {"$or": [{"from": {"$in": list(addresses)}}, {"to": {"$in": list(addresses)}}]}
