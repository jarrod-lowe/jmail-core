"""Chunked vectors, as the real indexer (jmap-service-email cmd/email-index)
makes them: each message's body through textproc/chain (textchain.py), the
header prefix in front of every chunk, one vector per chunk keyed
``<message>#<n>``, and one more for the subject alone, ``<message>#subject``.

A message's chunk 0 also carries the full-text fields (the body as before,
for BM25): the real indexer has no full text, and one BM25 document per
message keeps M3 and its ground truth as they were. Every vector carries the
message's filterable metadata, so a filter matches each of its chunks.

At query time vector and hybrid searches over-fetch chunks and collapse them
to messages, best chunk first (`collapse`), as the real query side
(internal/search/vector.go) dedupes by emailId.
"""

from __future__ import annotations

from dataclasses import dataclass
from typing import Any

from . import textchain
from .config import S3V_FILTER_MAX_CONDITIONS
from .metadata import count_conditions
from .metrics import percentile

# Bump when the chunker or the vector layout changes: it is part of the scheme,
# so results made from the old vectors are never reused (paths.results_key).
CHUNKER_VERSION = 1
UNITS = ("slice", "paragraph")
SUBJECT = "subject"
# The real query side's over-fetch: topK = (position + limit) * 3, at least 50
# and at most 1,000. S3 Vectors documents up to 10,000, but the spike has only
# measured 1,000, so it keeps the real cap. When the chunks collapse to fewer
# messages than asked for, it queries again excluding the messages it already
# has (`msg` $nin), while the filter stays within S3 Vectors' 100 constraints;
# past that the result is short, and counted as such.
OVERFETCH_FACTOR = 3
OVERFETCH_MIN = 50
OVERFETCH_MAX = 1000
MAX_ROUNDS = 5  # queries per search, the first included


@dataclass(frozen=True)
class ChunkConfig:
    """How messages become vectors. The defaults are the real indexer's, with
    the deviations SEARCH-SPIKE.md lists (slice unit, fixed elider)."""

    unit: str = "slice"  # "slice": one vector per combined slice; "paragraph": per paragraph
    chars: int = textchain.CHAR_LIMIT
    overlap: int = textchain.OVERLAP
    elide: str = "fixed"  # textchain.ELIDE_MODES
    subject_vector: bool = True
    overfetch_retry: bool = True  # fetch again while chunks collapse to too few messages

    def __post_init__(self) -> None:
        if self.unit not in UNITS:
            raise ValueError(f"CHUNK_UNIT must be one of {UNITS}, not {self.unit!r}")
        if self.elide not in textchain.ELIDE_MODES:
            raise ValueError(f"CHUNK_ELIDE must be one of {textchain.ELIDE_MODES}")
        if self.chars < 1 or self.overlap < 0:
            raise ValueError("CHUNK_CHARS must be positive and CHUNK_OVERLAP not negative")

    @property
    def scheme(self) -> str:
        """Names the vectors: everything that changes what is embedded or stored."""
        subject = "subj" if self.subject_vector else "nosubj"
        return (
            f"chunks{CHUNKER_VERSION}-{self.unit}-{self.chars}-{self.overlap}-"
            f"{self.elide}-{subject}"
        )


DEFAULT = ChunkConfig()


@dataclass(frozen=True)
class Part:
    """One vector of a message: its key suffix, the text embedded, and its kind."""

    suffix: str
    text: str
    kind: str  # "body" or "subject"
    chunk: int


def header_prefix(rec: dict[str, Any]) -> str:
    """buildHeaderPrefix: "Subject:", "From:" and "To:" lines, then a blank line.
    Records keep recipients as one list of addresses (To, Cc and Bcc), so there
    are no separate Cc and Bcc lines and no recipient names, and no "Summary:"
    line (the spike makes no summaries)."""
    lines = []
    if rec.get("subject"):
        lines.append(f"Subject: {rec['subject']}")
    if rec.get("from"):
        name = rec.get("from_name") or ""
        lines.append(f"From: {name} <{rec['from']}>" if name else f"From: {rec['from']}")
    if rec.get("to"):
        lines.append("To: " + ", ".join(rec["to"]))
    return "".join(f"{line}\n" for line in lines) + ("\n" if lines else "")


def body_chunks(body: str, cfg: ChunkConfig = DEFAULT) -> list[str]:
    """The texts a body becomes: one per slice (joined by blank lines), or one
    per paragraph of every slice, overlapped paragraphs again each time."""
    out = textchain.slices(body, cfg.chars, cfg.overlap, cfg.elide)
    if cfg.unit == "paragraph":
        return [p for s in out for p in s]
    return ["\n\n".join(s) for s in out]


def message_parts(rec: dict[str, Any], cfg: ChunkConfig = DEFAULT) -> list[Part]:
    """Every vector of one message, in order: body chunks, then the subject.

    A body that yields no chunks still gets chunk 0 (the header prefix alone),
    so every message has the vector that holds its full text and filters."""
    prefix = header_prefix(rec)
    texts = body_chunks(rec.get("body") or "", cfg) or [""]
    parts = [Part(str(i), prefix + t, "body", i) for i, t in enumerate(texts)]
    if cfg.subject_vector and rec.get("subject"):
        parts.append(Part(SUBJECT, rec["subject"], SUBJECT, 0))
    return parts


def layout(parts: list[Part]) -> list[int]:
    """[body chunks, 1 if there is a subject vector]: enough to rebuild the keys."""
    return [sum(p.kind == "body" for p in parts), int(any(p.kind == SUBJECT for p in parts))]


def suffixes(lay: list[int]) -> list[str]:
    body, subject = lay
    return [str(i) for i in range(body)] + ([SUBJECT] if subject else [])


def vector_key(message: str, suffix: str | int) -> str:
    return f"{message}#{suffix}"


def doc_key(message: str) -> str:
    """The vector holding a message's full text and its whole metadata."""
    return vector_key(message, 0)


def message_key(key: str) -> str:
    """The message a vector key belongs to (a key with no suffix is its own)."""
    base, sep, _ = key.rpartition("#")
    return base if sep else key


def vector_keys(message: str, lay: list[int]) -> list[str]:
    return [vector_key(message, s) for s in suffixes(lay)]


def collapse(results: list[dict[str, Any]], k: int | None = None) -> list[dict[str, Any]]:
    """Vector results (best first) to messages: each message once, at its best
    chunk's place, keyed by the message and keeping the chunk as `vector_key`.
    Equal scores keep the order S3 Vectors returned them in."""
    seen: set[str] = set()
    out = []
    for r in results:
        m = message_key(r["key"])
        if m in seen:
            continue
        seen.add(m)
        out.append({**r, "key": m, "vector_key": r["key"]})
        if k is not None and len(out) >= k:
            break
    return out


def first_fetch(k: int, mode: str) -> int:
    """Chunks to ask for to return k messages. Text search ranks chunk 0 only
    (the one full-text document per message), so it isn't over-fetched."""
    if mode == "text":
        return min(k, OVERFETCH_MAX)
    return min(max(k * OVERFETCH_FACTOR, OVERFETCH_MIN), OVERFETCH_MAX)


def is_full(fetched: int, got_chunks: int) -> bool:
    """A full page of chunks came back, so more may exist past it."""
    return got_chunks >= fetched


def excluding(flt: dict[str, Any] | None, seen: list[str]) -> dict[str, Any] | None:
    """The filter with the messages already found left out, or None if that
    would pass S3 Vectors' 100 filter constraints (each $nin value is one)."""
    used = count_conditions(flt, "value") if flt else 0
    if not seen or used + len(seen) > S3V_FILTER_MAX_CONDITIONS:
        return None
    nin = {"msg": {"$nin": list(seen)}}
    return {"$and": [flt, nin]} if flt else nin


def entries(
    rec: dict[str, Any], lay: list[int], vectors: Any, metadata_for: Any
) -> list[dict[str, Any]]:
    """PutVectors entries for one message's vectors (in `layout` order)."""
    out = []
    for i, suffix in enumerate(suffixes(lay)):
        kind = SUBJECT if suffix == SUBJECT else "body"
        chunk = 0 if suffix == SUBJECT else int(suffix)
        md = metadata_for(rec, chunk=chunk, kind=kind, text=suffix == "0")
        out.append(
            {
                "key": vector_key(rec["key"], suffix),
                "data": {"float32": [float(x) for x in vectors[i]]},
                "metadata": md,
            }
        )
    return out


def percentiles(values: list[float]) -> dict[str, float | None]:
    """Mean, p50, p95 and max (nearest rank): the M8 per-message figures."""
    if not values:
        return {"mean": None, "p50": None, "p95": None, "max": None}
    return {
        "mean": sum(values) / len(values),
        "p50": percentile(values, 50),
        "p95": percentile(values, 95),
        "max": max(values),
    }
