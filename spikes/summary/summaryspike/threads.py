"""Threads of parsed mail, and the text of one that a model is given.

The parser is the search spike's, but for the text of the body (visible.py).
Input is untrusted: it is parsed, never run.
"""

from __future__ import annotations

import email
import email.policy
import math
import re
from collections import Counter
from collections.abc import Iterator
from dataclasses import asdict, dataclass, field, replace
from datetime import UTC, datetime
from itertools import islice
from typing import Any

from searchspike.mime import detect_language, parse_message

from .config import THREAD_MAX_TOKENS
from .visible import body_text, strip_invisible

MAX_BODY = 200_000  # characters kept of one message: over twice what a model is sent
CROWD = 25  # this many recipients is a list, whatever the headers say

_TRANSACTIONAL = re.compile(
    r"receipt|invoice|\border\b|booking|reservation|itinerary|confirm|payment|statement|"
    r"deliver|shipped|dispatch|ticket|alert|security|verif|password|your account|\bbill\b",
    re.I,
)
_LISTS = {"bulk", "list", "junk"}
# The parts of a reply header, each as a whole line without "> " and extra spaces.
_FIELD = re.compile(r"(From|Sent|To|Cc|Bcc|Subject|Date|Importance|Reply-To)\s*:", re.I)
_RULE = re.compile(r"-{2,}\s*(Original Message|Forwarded by)\b", re.I)
_WROTE = re.compile(r"On .{0,300}\bwrote:", re.I)
_DATED = re.compile(r"(.*?)\b\d{1,2}/\d{1,2}/\d{2,4},? \d{1,2}:\d\d(:\d\d)?( ?[AP]M)?", re.I)
_MORE = re.compile(r"[@/;,<]|please respond to", re.I)  # a list of people, wrapped
_WRAPPER = re.compile(
    r"[<＜‹〈](\s{0,20}[/／]?\s{0,20}(?:thread|summary|new_message)[^<>]{0,100})(>?)", re.I
)
_MONTH = r"(?:jan|feb|mar|apr|may|jun|jul|aug|sep|oct|nov|dec)[a-z]*"
_ACTION = re.compile(
    rf"[$£€]\s?\d|\b\d{{1,2}}\s+{_MONTH}\b|\b{_MONTH}\s+\d{{1,2}}\b|\b\d{{1,2}}/\d{{1,2}}\b|"
    r"\b(?:please|could you|can you|would you|let me know|deadline|due|rsvp|asap)\b",
    re.I,
)
_ID = re.compile(r"<[^<>\s]+>")


@dataclass(frozen=True)
class Message:
    sender: str
    to: list[str]
    date: int | None
    subject: str
    body: str
    kind: str = "personal"
    sender_name: str = ""
    message_id: str = ""
    refs: list[str] = field(default_factory=list)  # In-Reply-To and References

    @property
    def lang(self) -> str:
        return detect_language(f"{self.subject}\n{self.body[:4000]}")


@dataclass
class Thread:
    messages: list[Message]
    id: str = ""
    skipped: int = 0  # messages after the first that were never fetched

    @property
    def size(self) -> int:
        return len(self.messages) + self.skipped

    def to_json(self) -> dict[str, Any]:
        return asdict(self)

    @classmethod
    def from_json(cls, data: dict[str, Any]) -> Thread:
        return cls([Message(**m) for m in data["messages"]], data["id"], data["skipped"])


def _kind(headers: Any, subject: str, recipients: int, automated: bool) -> str:
    def header(name: str) -> str:
        try:
            return str(headers.get(name) or "")
        except Exception:  # a malformed header is treated as absent
            return ""

    listed = (
        bool(header("List-Unsubscribe") or header("List-Id"))
        or header("Precedence").strip().lower() in _LISTS
        or recipients >= CROWD
    )
    if (listed or automated) and _TRANSACTIONAL.search(subject):
        return "transactional"
    if listed:
        return "bulk"
    return "transactional" if automated else "personal"


def message_from_raw(raw: bytes) -> Message:
    p = parse_message(raw)
    msg = email.message_from_bytes(raw, policy=email.policy.default)
    return Message(
        sender=p.from_addr,
        sender_name=p.from_name,
        to=list(dict.fromkeys(p.to)),
        date=p.date,
        subject=p.subject,
        body=body_text(msg)[:MAX_BODY],
        kind=_kind(msg, p.subject, len(set(p.to)), p.bulk),
        message_id="".join(_ID.findall(p.message_id)[:1]),
        refs=list(dict.fromkeys(_ID.findall(" ".join([p.in_reply_to, *p.references])))),
    )


def _fields(lines: list[str], i: int) -> int:
    """Where the header fields (From, To, Subject...) starting at or just below line i
    end, or 0. Lists of people may wrap; nothing but a field may follow the subject."""
    end = blanks = 0
    names = set()
    for j in range(i, min(i + 60, len(lines))):
        line = lines[j]
        if not line:
            blanks += 1
            if blanks > 2 or "subject" in names:
                break
        elif found := _FIELD.match(line):
            names.add(found[1].lower())
            end, blanks = j + 1, 0
        elif "subject" in names or not _MORE.search(line):
            break
        else:
            blanks = 0
    return end if len(names) > 1 else 0


def _header_end(lines: list[str], i: int) -> int:
    """Where the reply header starting at line i ends, or 0 if none does."""

    def below(j: int) -> int:
        """The first line with text from j, if it is near."""
        return next((k for k in range(j, min(j + 4, len(lines))) if lines[k]), len(lines))

    line = lines[i]
    if _RULE.match(line):
        end = i + 1
        if not line.endswith("--") and end < len(lines) and lines[end].endswith("--"):
            end += 1
        under = below(end)
        nested = under < len(lines) and not _RULE.match(lines[under])
        return (nested and _header_end(lines, under)) or end
    if line.startswith(("On ", "on ")):
        for n in range(1, 4):
            if _WROTE.fullmatch(" ".join(lines[i : i + n])):
                return i + n
    if re.fullmatch(r"_{10,}", line):
        return _fields(lines, below(i + 1))
    if _DATED.fullmatch(line) and (end := _fields(lines, i + 1)):
        return end
    under = i + 1 + (i + 1 < len(lines) and lines[i + 1].lower().startswith("sent by:"))
    if under < len(lines) and (found := _DATED.fullmatch(lines[under])) and not found[1]:
        return _fields(lines, under + 1)  # a name, then a date below it
    return _fields(lines, i) if re.match(r"(From|To)\s*:", line, re.I) else 0


QUOTED_WORDS = 8  # this many in a row, below a reply header, are no coincidence


MAX_PLACES = 200  # looked at for one line: missing some only keeps more text
Place = tuple[str, int, int]  # an earlier message, and where in it something is


def _places(piece: str, earlier: list[str]) -> Iterator[Place]:
    """Where these whole words are in the earlier messages."""
    for text in earlier:
        at = text.find(f" {piece}")
        while at >= 0:
            yield text, at + 1, at + 1 + len(piece)
            at = text.find(f" {piece}", at + 1)


def _new_text(body: str, earlier: list[str], subjects: set[str]) -> str:
    """The body without what it quotes from `earlier`, and the headers of those quotes.
    A quote is a ">" line, or a run of lines somewhere below a reply header; it may be
    wrapped differently. Lines that aren't in an earlier message always stay."""
    raw = body.splitlines()
    lines = [" ".join(ln.lstrip("> \t").split()) for ln in raw]
    marked = [ln.lstrip().startswith(">") for ln in raw]
    header = [0] * len(lines)  # for each line in a header, where that header ends
    i = 0
    while i < len(lines):
        end = _header_end(lines, i) if lines[i] else 0
        if end and end < len(lines) and lines[end - 1].lower().startswith("subject"):
            whole = f"{lines[end - 1].partition(':')[2]} {lines[end]}"
            end += " ".join(whole.lower().split()) in subjects  # a long subject, wrapped
        header[i:end] = [end] * (end - i)
        i = max(end, i + 1)

    first = next((i for i, end in enumerate(header) if end), len(lines))
    gone: set[int] = set()
    i, fresh = 0, False  # fresh: straight below a header
    while i < len(lines):
        if header[i] or not lines[i]:
            fresh = fresh or bool(header[i])
            i += 1
            continue
        run: list[int] = []
        found: list[Place] = []  # where the run so far is
        words = 0
        for j in range(i, len(lines)):
            if not lines[j]:
                continue
            if header[j] or not (marked[j] or i > first):
                break
            piece = f"{lines[j]} "
            if not run:
                places = list(islice(_places(piece, earlier), MAX_PLACES))
            else:
                places = [
                    (e, start, end + len(piece))
                    for e, start, end in places
                    if e.startswith(piece, end)
                ]
            if not places:
                break
            run.append(j)
            found = places
            words += piece.count(" ")
        sure = (
            all(marked[j] for j in run)
            or words >= QUOTED_WORDS
            or (fresh and any(start == 1 for _, start, _ in found))
        )
        if run and sure:
            gone.update(run)
        i = run[-1] + 1 if run and sure else i + 1
        fresh = False
    # A header goes with what it introduced, or if it introduces nothing.
    for i in reversed(range(len(lines))):
        if header[i]:
            under = next((j for j in range(header[i], len(lines)) if lines[j]), None)
            if under is None or under in gone:
                gone.add(i)
    kept = "\n".join(ln.rstrip() if lines[i] else "" for i, ln in enumerate(raw) if i not in gone)
    return re.sub(r"\n{3,}", "\n\n", kept).strip()


def drop_repeats(messages: list[Message]) -> list[Message]:
    """Without quoted text that is already in the thread. Quoted text that isn't
    (a forward, or a reply to a message we don't have) stays."""
    earlier: list[str] = []
    subjects: set[str] = set()
    out = []
    for m in messages:
        subjects.add(" ".join(m.subject.lower().split()))
        out.append(replace(m, body=_new_text(m.body, earlier, subjects)))
        words = " ".join(" ".join(ln.lstrip("> \t").split()) for ln in m.body.splitlines())
        earlier.append(f" {' '.join(words.split())} ")
    return out


def est_tokens(text: str) -> int:
    """About how many tokens: 4 ASCII characters, or 1 of any other, each."""
    ascii_chars = len(text.encode("ascii", "ignore"))
    return math.ceil(ascii_chars / 4 + (len(text) - ascii_chars))


def head(text: str, tokens: int) -> str:
    """The start of the text, in at most this many tokens."""
    used = 0.0
    for i, c in enumerate(text):
        used += 0.25 if c < "\x80" else 1
        if used > tokens:
            return text[:i]
    return text


def clean(text: str) -> str:
    """Without characters that show nothing. Mail can't close, or imitate, the tags
    that wrap it in a prompt, even with a tag it never ends."""
    return _WRAPPER.sub(lambda m: f"({m[1]}{')' if m[2] else ''}", strip_invisible(text))


def show(m: Message, number: int, total: int) -> str:
    when = datetime.fromtimestamp(m.date, UTC).strftime("%A %d %B %Y %H:%M") if m.date else "?"
    to = ", ".join(m.to[:5]) + (f" and {len(m.to) - 5} more" if len(m.to) > 5 else "")
    return clean(
        f"--- message {number} of {total}\nFrom: {m.sender_name[:80]} <{m.sender[:80]}>\n"
        f"To: {to[:300]}\nDate: {when}\nSubject: {m.subject[:300]}\n\n{m.body}\n"
    )


def render(messages: list[Message], skipped: int = 0, limit: int = THREAD_MAX_TOKENS) -> str:
    """The thread as text of at most `limit` tokens: the first message, then the
    newest that fit. `skipped` messages after the first were never fetched."""
    total = len(messages) + skipped
    numbers = [1, *range(2 + skipped, total + 1)]
    texts = [show(m, n, total) for m, n in zip(messages, numbers, strict=True)]
    room = limit - 10  # for the note and rounding
    if len(texts) == 1:
        return head(texts[0], room)
    if not skipped and est_tokens("\n".join(texts)) <= room:
        return "\n".join(texts)
    # The newest message is always there, so the first gets at most half.
    first = head(texts[0], max(room // 2, room - est_tokens(texts[-1]) - 1))
    room -= est_tokens(first) + 1
    newest: list[str] = []
    for text in reversed(texts[1:]):
        if not newest:
            text = head(text, room - 1)
        cost = est_tokens(text) + 1
        if cost > room:
            break
        newest.insert(0, text)
        room -= cost
    left = total - 1 - len(newest)
    note = [f"[{left} messages left out]"] if left else []
    return "\n".join([first, *note, *newest])


def features(t: Thread) -> dict[str, Any]:
    """What sampling needs to know of a thread, and nothing that says what is in it."""
    text = "\n".join(f"{m.subject}\n{m.body[:20_000]}" for m in t.messages)
    tokens = sum(est_tokens(show(m, 1, 1)) for m in t.messages)
    return {
        "messages": t.size,
        "kind": Counter(m.kind for m in t.messages).most_common(1)[0][0],
        "lang": detect_language(text[:8000]),
        "action": bool(_ACTION.search(text)),
        "very_long": bool(t.skipped) or tokens > THREAD_MAX_TOKENS,
    }
