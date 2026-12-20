"""Turn a raw RFC 5322 message into the text and headers the spike indexes.

Input is untrusted: everything here parses, nothing executes.
"""

from __future__ import annotations

import email
import email.policy
import email.utils
import re
import warnings
from dataclasses import dataclass, field
from email.message import EmailMessage

from bs4 import BeautifulSoup, MarkupResemblesLocatorWarning

warnings.filterwarnings("ignore", category=MarkupResemblesLocatorWarning)

_QUOTE_HEADER = re.compile(
    r"^(On .{0,200}wrote:\s*$|-{2,}\s*Original Message\s*-{2,}|_{10,}\s*$|From: .+\nSent: )",
    re.MULTILINE | re.IGNORECASE,
)
_NOREPLY = re.compile(r"(no-?reply|do-?not-?reply|notifications?@|mailer-daemon)", re.I)


@dataclass
class ParsedMessage:
    subject: str = ""
    from_addr: str = ""
    from_name: str = ""
    to: list[str] = field(default_factory=list)
    date: int | None = None
    message_id: str = ""
    in_reply_to: str = ""
    references: list[str] = field(default_factory=list)
    body: str = ""
    body_unquoted: str = ""
    has_attachment: bool = False
    bulk: bool = False
    language: str = "und"


def _header(msg: EmailMessage, name: str) -> str:
    try:
        value = msg.get(name)
    except Exception:  # malformed header: treat as absent
        return ""
    return str(value).strip() if value is not None else ""


def _addresses(msg: EmailMessage, *names: str) -> list[tuple[str, str]]:
    values: list[str] = []
    for name in names:
        try:
            values += [str(v) for v in msg.get_all(name, [])]
        except Exception:  # noqa: S112 (a malformed header is treated as absent)
            continue
    return [(n, a.lower()) for n, a in email.utils.getaddresses(values) if a and "@" in a]


def _decode_part(part: EmailMessage) -> str:
    payload = part.get_payload(decode=True)
    if payload is None:
        raw = part.get_payload()
        return raw if isinstance(raw, str) else ""
    charset = part.get_content_charset() or "utf-8"
    try:
        return payload.decode(charset, errors="replace")
    except LookupError:
        return payload.decode("latin-1", errors="replace")


def html_to_text(html: str) -> str:
    soup = BeautifulSoup(html, "html.parser")
    for tag in soup(["script", "style", "head", "noscript"]):
        tag.decompose()
    text = soup.get_text("\n")
    return re.sub(r"\n\s*\n+", "\n\n", text).strip()


def strip_quoted(text: str) -> str:
    """Drop quoted replies: '>' lines and everything after a reply header."""
    match = _QUOTE_HEADER.search(text)
    if match:
        text = text[: match.start()]
    lines = [ln for ln in text.splitlines() if not ln.lstrip().startswith(">")]
    return "\n".join(lines).strip()


def _walk(msg: EmailMessage) -> tuple[str, bool]:
    plain: list[str] = []
    html: list[str] = []
    attachment = False
    for part in msg.walk():
        if part.is_multipart():
            continue
        disposition = (part.get_content_disposition() or "").lower()
        ctype = part.get_content_type()
        if disposition == "attachment" or (part.get_filename() and not ctype.startswith("text/")):
            attachment = True
            continue
        if ctype == "text/plain":
            plain.append(_decode_part(part))
        elif ctype == "text/html":
            html.append(html_to_text(_decode_part(part)))
    body = "\n\n".join(plain) if plain else "\n\n".join(html)
    return body.replace("\r\n", "\n").strip(), attachment


_STOPWORDS = {
    "en": [
        "the",
        "and",
        "is",
        "for",
        "to",
        "of",
        "we",
        "will",
        "be",
        "in",
        "it",
        "that",
        "this",
        "are",
        "with",
        "you",
    ],
    "de": [
        "der",
        "die",
        "das",
        "und",
        "ist",
        "nicht",
        "wir",
        "haben",
        "ein",
        "eine",
        "zu",
        "den",
        "mit",
        "sie",
    ],
    "fr": [
        "le",
        "la",
        "les",
        "et",
        "est",
        "nous",
        "avons",
        "une",
        "des",
        "dans",
        "elle",
        "pas",
        "pour",
        "du",
    ],
    "es": [
        "el",
        "la",
        "los",
        "y",
        "es",
        "no",
        "hemos",
        "una",
        "que",
        "en",
        "con",
        "para",
        "por",
        "del",
        "las",
    ],
    "mi": [
        "te",
        "ka",
        "kia",
        "ora",
        "koutou",
        "anō",
        "ki",
        "nei",
        "ngā",
        "he",
        "mō",
        "haere",
        "ake",
        "wiki",
    ],
    "nl": [
        "de",
        "het",
        "een",
        "en",
        "is",
        "niet",
        "wij",
        "hebben",
        "van",
        "dat",
        "met",
        "voor",
        "op",
        "zijn",
    ],
}


def detect_language(text: str) -> str:
    """A crude detector, good enough to stratify a sample and route analyzers."""
    if not text.strip():
        return "und"
    if re.search(r"[\u3040-\u30ff]", text):
        return "ja"
    if re.search(r"[\uac00-\ud7af]", text):
        return "ko"
    if re.search(r"[\u4e00-\u9fff]", text):
        return "zh"
    words = re.findall(r"\w+", text.lower())[:400]
    scores = {lang: sum(w in set(sw) for w in words) for lang, sw in _STOPWORDS.items()}
    best = max(scores, key=lambda k: scores[k])
    return best if scores[best] >= 2 else "und"


def parse_message(raw: bytes) -> ParsedMessage:
    msg = email.message_from_bytes(raw, policy=email.policy.default)
    assert isinstance(msg, EmailMessage)
    body, attachment = _walk(msg)
    senders = _addresses(msg, "From")
    from_name, from_addr = senders[0] if senders else ("", "")
    date = None
    date_header = _header(msg, "Date")
    if date_header:
        try:
            parsed = email.utils.parsedate_to_datetime(date_header)
            date = int(parsed.timestamp()) if parsed else None
        except (TypeError, ValueError, IndexError):
            date = None
    bulk = bool(
        _header(msg, "List-Unsubscribe")
        or _header(msg, "Precedence").lower() in {"bulk", "list", "junk"}
        or _NOREPLY.search(from_addr)
    )
    unquoted = strip_quoted(body)
    subject = _header(msg, "Subject")
    return ParsedMessage(
        subject=subject,
        from_addr=from_addr,
        from_name=from_name,
        to=[a for _, a in _addresses(msg, "To", "Cc", "Bcc")],
        date=date,
        message_id=_header(msg, "Message-ID"),
        in_reply_to=_header(msg, "In-Reply-To"),
        references=_header(msg, "References").split(),
        body=body,
        body_unquoted=unquoted,
        has_attachment=attachment,
        bulk=bulk,
        language=detect_language(subject + "\n" + unquoted[:4000]),
    )
