"""Build the spike's record (one per message) from each source."""

from __future__ import annotations

import hashlib
import re
from datetime import datetime
from typing import Any

from .codes import extract_codes
from .enron import synth_flags
from .mime import ParsedMessage

EMBED_CHARS = 30_000


def _embed_text(subject: str, from_name: str, body_unquoted: str) -> str:
    return f"{subject}\n{from_name}\n{body_unquoted}"[:EMBED_CHARS]


def _base(key: str, set_name: str, p: ParsedMessage) -> dict[str, Any]:
    return {
        "key": key,
        "set": set_name,
        "source": set_name,
        "type": "email",
        "from": p.from_addr,
        "from_name": p.from_name,
        "to": p.to,
        "date": p.date,
        "subject": p.subject,
        "body": p.body,
        "embed_text": _embed_text(p.subject, p.from_name, p.body_unquoted),
        "codes": extract_codes(f"{p.subject}\n{p.body}"),
        "has_attachment": p.has_attachment,
        "bulk": p.bulk,
        "lang": p.language,
        "message_id": p.message_id,
    }


def _epoch(rfc3339: str | None) -> int | None:
    if not rfc3339:
        return None
    return int(datetime.fromisoformat(rfc3339.replace("Z", "+00:00")).timestamp())


def jmap_record(meta: dict[str, Any], p: ParsedMessage) -> dict[str, Any]:
    r = _base(f"jmap:{meta['emailId']}", "jmap", p)
    keywords = meta.get("keywords") or {}
    r.update(
        labels=sorted(k for k, v in (meta.get("mailboxIds") or {}).items() if v),
        read=bool(keywords.get("$seen")),
        flagged=bool(keywords.get("$flagged")),
        threadId=meta.get("threadId") or r["key"],
        date=_epoch(meta.get("receivedAt")) or p.date,
    )
    return r


def enron_thread_id(subject: str, participants: list[str]) -> str:
    norm = re.sub(r"^\s*((re|fw|fwd)\s*:\s*)+", "", subject or "", flags=re.I).strip().lower()
    basis = norm + "|" + ",".join(sorted({a.lower() for a in participants}))
    return "enron-" + hashlib.sha256(basis.encode()).hexdigest()[:16]


def enron_record(
    mailbox: str, folder: str, path: str, p: ParsedMessage, set_name: str
) -> dict[str, Any]:
    rel = path.split("maildir/", 1)[-1].split("/", 1)[-1]
    key = f"enron:{mailbox}/{rel}"
    r = _base(key, set_name, p)
    r.update(synth_flags(key))
    r.update(
        labels=[f"{mailbox}/{folder}"],
        mailbox=mailbox,
        threadId=enron_thread_id(p.subject, [p.from_addr, *p.to]),
    )
    return r


def needle_record(n: dict[str, Any]) -> dict[str, Any]:
    r = {k: v for k, v in n.items() if k not in ("class", "query", "unique")}
    r.update(
        set="needles",
        source="needles",
        needle_class=n["class"],
        needle_query=n["query"],
        unique=n["unique"],
        threadId=n["key"],
        embed_text=_embed_text(n["subject"], n.get("from_name", ""), n["body"]),
        codes=extract_codes(f"{n['subject']}\n{n['body']}"),
        has_attachment=False,
        bulk=False,
    )
    return r
