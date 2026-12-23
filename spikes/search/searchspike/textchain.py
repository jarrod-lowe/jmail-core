"""A Python port of jmap-service-libs textproc/chain, the text pipeline the real
indexer (jmap-service-email cmd/email-index) runs on every text part before it
embeds it: HTML strip, elide, paragraph chunk, split, combine.

The real chain pulls 1,024-byte blocks through each stage. This port runs each
stage on the whole text at once. The only difference that makes is at block
edges, where the Go stages trim trailing whitespace and so can join two
paragraphs of a long HTML part; that isn't reproduced. Everything else follows
the Go code line by line, and tests/test_textchain.py checks it against the
library's own golden cases (copied to tests/golden/textchain/) and against cases
from its unit tests.

The elider has three modes:

- ``exact`` is the Go code as it is. It checks its quote and signature markers
  ("From:", "To:", "On ... wrote:", ">" and the rest) at every character, not
  only at the start of a line, so a "To:" or ">" mid-sentence drops the rest of
  the line or of the part. It also drops the word after a URL that ends in a
  space, a URL's domain at the very end of the text, and the line break after a
  hex or version string.
- ``fixed`` (the default) is what the code's comments and pull request say it
  should do: markers only at the start of a line, non-words only at a word
  boundary, and URLs reduced to their domain without eating what follows.
- ``off`` keeps everything: quotes, signatures and URLs.
"""

from __future__ import annotations

import re
from html.parser import HTMLParser

# textproc/chain defaults (chain.go): the combiner's slice limit, its overlap in
# paragraphs, and the splitter's limit, which the chain passes as "maxBytes" but
# the splitter applies as characters per paragraph. It is not a cap on the body.
CHAR_LIMIT = 4000
OVERLAP = 2
SPLIT_LIMIT = 100_000
ELIDE_MODES = ("exact", "fixed", "off")

# Go's unicode.IsSpace, for strings.TrimSpace.
_GO_SPACE = (
    "\t\n\v\f\r \x85\xa0\u1680\u2000\u2001\u2002\u2003\u2004\u2005\u2006"
    "\u2007\u2008\u2009\u200a\u2028\u2029\u202f\u205f\u3000"
)


def go_trim(text: str) -> str:
    return text.strip(_GO_SPACE)


# --- htmlstrip ---

_BLOCK_TAGS = {
    "p",
    "div",
    "li",
    "ul",
    "ol",
    "h1",
    "h2",
    "h3",
    "h4",
    "h5",
    "h6",
    "header",
    "footer",
    "table",
    "tr",
}


class _Stripper(HTMLParser):
    def __init__(self) -> None:
        super().__init__(convert_charrefs=True)
        self.out: list[str] = []
        self.skip = ""  # "script" or "style" while inside one

    def handle_data(self, data: str) -> None:
        if not self.skip:  # Go's Tokenizer.Text() turns \r\n and \r into \n
            self.out.append(data.replace("\r\n", "\n").replace("\r", "\n"))

    def _alt(self, attrs: list[tuple[str, str | None]]) -> None:
        for key, value in attrs:
            if key == "alt" and value:
                self.out.append(value)
                return

    def handle_starttag(self, tag: str, attrs: list[tuple[str, str | None]]) -> None:
        if tag in ("script", "style"):
            if not self.skip:
                self.skip = tag
        elif tag == "img":
            self._alt(attrs)

    def handle_startendtag(self, tag: str, attrs: list[tuple[str, str | None]]) -> None:
        if tag == "img":
            self._alt(attrs)
        elif tag in ("br", "hr"):
            self.out.append("\n")

    def handle_endtag(self, tag: str) -> None:
        if tag == self.skip:
            self.skip = ""
        elif tag in ("td", "th"):
            self.out.append("\t")
        elif tag in _BLOCK_TAGS:
            self.out.append("\n")


def html_strip(text: str) -> str:
    """htmlstrip: text nodes and img alt text; script and style dropped; a
    newline after block elements and <br/>, <hr/>; a tab after table cells."""
    p = _Stripper()
    p.feed(text)
    p.close()
    return "".join(p.out).rstrip(" \t\n\r")


# --- elider ---

_UUID = re.compile(r"[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}")
_HEX = re.compile(r"[0-9a-fA-F]{16,}\b", re.ASCII)
_VERSION = re.compile(r"[vV]\d+(?:\.\d+)*\b", re.ASCII)
_MARKERS = ("-----Original Message-----", "From:", "Sent:", "To:", "Subject:", "Cc:")
_WORD = set("0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz_")
# Where a rule can start. Exact: any character a rule begins with. Fixed: "h"
# (a URL), the start of a line, or a hex or version character at a word start.
_CAND_EXACT = re.compile(r"[h>\-OFSTC0-9a-fA-FvV]")
_CAND_FIXED = re.compile(r"h|\A|(?<=\n)|(?<![0-9A-Za-z_])[0-9a-fA-FvV]")
_URL_END = " \t\n\r?#/"
_WS = " \t\n\r"


def elide(text: str, mode: str = "fixed") -> str:
    """elider: URLs cut to their domain; ">" lines dropped; everything after a
    signature ("--" line) or a reply header dropped; UUIDs, long hex strings and
    version strings dropped. See the module docstring for the modes."""
    if mode not in ELIDE_MODES:
        raise ValueError(f"unknown elide mode {mode!r}")
    if mode == "off":
        return text.rstrip(" \t\n\r")
    exact = mode == "exact"
    cand = _CAND_EXACT if exact else _CAND_FIXED
    skip_ws = _WS if exact else " \t"
    out: list[str] = []
    i, n = 0, len(text)
    while i < n:
        m = cand.search(text, i)
        if m is None:
            out.append(text[i:])
            break
        j = m.start()
        out.append(text[i:j])
        i = j
        line_start = i == 0 or text[i - 1] == "\n"
        word_start = i == 0 or text[i - 1] not in _WORD
        if text.startswith("http://", i) or text.startswith("https://", i):
            start = i + (7 if text.startswith("http://", i) else 8)
            k = start
            while k < n and text[k] not in _URL_END:
                k += 1
            if k >= n:  # the URL runs to the end
                if not exact:  # Go never flushes the domain it was collecting
                    out.append(text[start:k])
                break
            out.append(text[start:k])
            if not exact and text[k] in _WS:
                i = k  # the URL ended at a space: keep the space and what follows
                continue
            k += 1  # Go drops the character that ended the URL ...
            while k < n and text[k] not in _WS:
                k += 1  # ... and the rest of the URL, up to whitespace
            i = k
            continue
        markers = exact or line_start
        if markers:
            if text.startswith("--\n", i):
                break  # signature: the rest is elided
            if text[i] == ">":
                nl = text.find("\n", i)
                if nl < 0:
                    break
                i = nl + 1
                continue
            if text.startswith("On ", i):
                w = text.find(" wrote:", i)
                if w > i and len(text[i:w].encode()) < 200:
                    break  # a reply header: the rest is quoted
            if any(text.startswith(mk, i) for mk in _MARKERS):
                break
        if exact or word_start:
            hit = _UUID.match(text, i) or _HEX.match(text, i) or _VERSION.match(text, i)
            if hit:
                i = hit.end()
                while i < n and text[i] in skip_ws:
                    i += 1
                continue
        out.append(text[i])
        i += 1
    return "".join(out).rstrip(" \t\n\r")


# --- chunker ---

_BOUNDARY = re.compile(r"\n\n|\r\n\r\n|\n---\n|\n\*\*\*\n")


def paragraphs(text: str) -> list[str]:
    """chunker: split at blank lines and horizontal rules; trim; skip empties."""
    out = []
    pos = 0
    for m in _BOUNDARY.finditer(text):
        para = go_trim(text[pos : m.start()])
        if para:
            out.append(para)
        pos = m.end()
    tail = go_trim(text[pos:])
    if tail:
        out.append(tail)
    return out


# --- splitter ---

_SENTENCE = re.compile(r"[.!?。][\t\n\f\r ]+")


def _trim_leading(s: str) -> str:
    return s.lstrip(" \t\n")


def _trim_trailing(s: str) -> str:
    return s.rstrip(" \t\n")


def _split_once(chunk: str, limit: int) -> tuple[str, str]:
    """splitChunk: a sentence boundary, else a word boundary, else characters."""
    for m in _SENTENCE.finditer(chunk):
        end = m.start() + 1
        if limit // 4 <= end <= limit:
            return _trim_trailing(chunk[:end]), chunk[end:]
    for i in range(min(limit, len(chunk)) - 1, -1, -1):
        if chunk[i] in " \t\n":
            return _trim_trailing(chunk[: i + 1]), chunk[i + 1 :]
    pos = min(limit, len(chunk))
    if pos > 0:
        return chunk[:pos], chunk[pos:]
    return chunk, ""


def split(paras: list[str], limit: int = SPLIT_LIMIT) -> list[str]:
    """splitter: paragraphs over `limit` characters cut into pieces; a remainder
    up to twice the limit is kept whole."""
    out = []
    for chunk in paras:
        chunk = _trim_leading(chunk)
        if not chunk:
            continue
        if len(chunk) <= limit:
            out.append(chunk)
            continue
        piece, rest = _split_once(chunk, limit)
        out.append(piece)
        while rest:
            r = _trim_leading(rest)
            if not r:
                break
            if len(r) <= 2 * limit:
                out.append(r)
                break
            piece, rest = _split_once(r, limit)
            out.append(piece)
    return out


# --- combiner ---


def combine(chunks: list[str], limit: int = CHAR_LIMIT, overlap: int = OVERLAP) -> list[list[str]]:
    """combiner: paragraphs gathered into slices of up to `limit` characters,
    each slice after the first starting with the last `overlap` paragraphs of
    the one before. Ported statement for statement: a slice of `overlap` or
    fewer paragraphs carries no overlap, and a single paragraph over the limit
    is a slice on its own."""
    src = iter(chunks)
    buffer: list[str] = []
    count = 0
    exhausted = False
    pending = ""
    out: list[list[str]] = []
    while True:
        if exhausted and not buffer and not pending:
            return out
        if len(buffer) > overlap:
            buffer = buffer[len(buffer) - overlap :]
            count = sum(map(len, buffer))
            while count > limit and buffer:
                buffer = buffer[1:]
                count = sum(map(len, buffer))
        if pending:
            buffer.append(pending)
            count += len(pending)
            pending = ""
        alone = None
        while True:
            chunk = next(src, None)
            if chunk is None:
                exhausted = True
                break
            if count + len(chunk) > limit:
                if not buffer:
                    alone = [chunk]
                    break
                pending = chunk
                break
            buffer.append(chunk)
            count += len(chunk)
        if alone is not None:
            out.append(alone)
            continue
        if not buffer:
            return out
        out.append(list(buffer))
        if exhausted:
            buffer, count = [], 0
        else:
            buffer = buffer[len(buffer) - overlap :] if len(buffer) > overlap else []
            count = sum(map(len, buffer))


def slices(
    text: str, limit: int = CHAR_LIMIT, overlap: int = OVERLAP, elide_mode: str = "fixed"
) -> list[list[str]]:
    """The whole chain on one text part: what chain.Next() returns, in order."""
    stripped = html_strip(text or "")
    return combine(split(paragraphs(elide(stripped, elide_mode))), limit, overlap)
