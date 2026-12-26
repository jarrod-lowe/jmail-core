"""The text of a mail that a person reading it would see.

Mail can hold text for machines alone: hidden by its HTML, or in characters that show
nothing. A model must not get what the reader can't see. This is a filter, not a
browser: it knows the common ways of hiding, and README.md lists what it misses.
Where it can't tell (a picture behind the text, say), the text is kept.

Input is untrusted: it is parsed, never run.
"""

from __future__ import annotations

import colorsys
import re
from collections import Counter
from dataclasses import dataclass, replace
from email.message import EmailMessage
from html.parser import HTMLParser

from searchspike.mime import _decode_part

# --- characters that show nothing ---

# Soft hyphen, joiners and fillers, zero-width and direction marks, variation
# selectors, and the "tag" characters, which can spell out a whole hidden message.
_NOTHING = re.compile(
    "[\u00ad\u034f\u061c\u115f\u1160\u17b4\u17b5\u180b-\u180f\u200b-\u200f\u202a-\u202e"
    "\u2060-\u206f\u3164\ufe00-\ufe0f\ufeff\uffa0\ufff9-\ufffb\U000e0000-\U000e0fff]"
)


def strip_invisible(text: str) -> str:
    return _NOTHING.sub("", text)


# --- CSS: only what can hide text ---

RGB = tuple[float, float, float]
WHITE, BLACK, LINK = (255.0,) * 3, (0.0,) * 3, (0.0, 0.0, 238.0)
_HEX = """
white:ffffff black:000000 red:ff0000 green:008000 blue:0000ff yellow:ffff00 gray:808080
grey:808080 silver:c0c0c0 maroon:800000 purple:800080 fuchsia:ff00ff lime:00ff00 olive:808000
navy:000080 teal:008080 aqua:00ffff cyan:00ffff orange:ffa500 snow:fffafa ivory:fffff0
whitesmoke:f5f5f5 ghostwhite:f8f8ff floralwhite:fffaf0 azure:f0ffff mintcream:f5fffa
seashell:fff5ee honeydew:f0fff0 aliceblue:f0f8ff lightgray:d3d3d3 lightgrey:d3d3d3
darkgray:a9a9a9 darkgrey:a9a9a9 gainsboro:dcdcdc
"""
_NAMES = {
    pair[:-7]: tuple(float(int(pair[i : i + 2], 16)) for i in range(len(pair) - 6, len(pair), 2))
    for pair in _HEX.split()
}
SAME_COLOUR = 24  # of 255: closer than this on red, green and blue is nearly equal
FAR = 900  # px: further than this to a side is off the screen
TINY = 1.0  # px
FAINT = 0.05  # opacity
MAX_RULES = 5000  # of style sheets
MAX_ABOVE = 100  # how far up a page to look for the `.a` of `.a .b`
MAX_WORK = 3_000_000  # on matching rules, in one page: far more than real mail needs
_LENGTH = re.compile(r"([+-]?(?:\d+\.?\d*|\.\d+))([a-z%]*)")
_UNITS = {"": 1, "px": 1, "pt": 4 / 3, "pc": 16, "in": 96, "cm": 37.8, "mm": 3.78, "rem": 16}
_UNITS |= {"em": 16, "ex": 8, "ch": 8, "%": 10, "vw": 10, "vh": 8}
_ZEROED = ("height", "max-height", "width", "max-width")
_WANTED = {"display", "visibility", "opacity", "font", "font-size", "position", "text-indent"}
_WANTED |= {"mso-hide", "color", "background", "background-color", "background-image"}
_WANTED |= {"background-clip", "-webkit-background-clip"}
_WANTED |= {"overflow", "overflow-x", "overflow-y", "left", "right", "top", "bottom", *_ZEROED}

Style = dict[str, tuple[tuple[int, ...], str]]  # property: what it outranks, and its value


def _px(value: str, em: float = 16) -> float | None:
    if not (found := _LENGTH.fullmatch(value.strip())) or found[2] not in _UNITS:
        return None
    return float(found[1]) * (em if found[2] == "em" else _UNITS[found[2]])


def _colour(value: str) -> tuple[RGB, float] | None:
    """The colour, and how solid it is from 0 to 1; None if this can't tell."""
    value = value.strip()
    alpha = 1.0
    if value == "transparent":
        return BLACK, 0.0
    if value in _NAMES:
        return _NAMES[value], 1.0
    if found := re.fullmatch(r"#([0-9a-f]{3,8})", value):
        code = found[1] if len(found[1]) > 4 else "".join(c * 2 for c in found[1])
        if len(code) not in (6, 8):
            return None
        r, g, b = (float(int(code[i : i + 2], 16)) for i in (0, 2, 4))
        alpha = int(code[6:], 16) / 255 if len(code) == 8 else 1.0
    elif found := re.fullmatch(r"(rgb|hsl)a?\(([^()]*)\)", value):
        parts = re.findall(r"([+-]?[\d.]+)(%?)", found[2])
        try:
            numbers = [(float(n), percent) for n, percent in parts]
        except ValueError:
            return None
        if len(numbers) not in (3, 4):
            return None
        if len(numbers) == 4:
            alpha = numbers[3][0] / (100 if numbers[3][1] else 1)
        if found[1] == "rgb":
            r, g, b = (n * 2.55 if percent else n for n, percent in numbers[:3])
        else:
            hue, strong, light = (n for n, _ in numbers[:3])
            r, g, b = (c * 255 for c in colorsys.hls_to_rgb(hue / 360, light / 100, strong / 100))
    else:
        return None
    return (r, g, b), min(max(alpha, 0.0), 1.0)


def _over(colour: tuple[RGB, float] | None, under: RGB | None) -> RGB | None:
    """How it looks over `under`; None if this can't tell."""
    if colour is None or colour[1] == 1:
        return colour and colour[0]
    if under is None or colour[1] == 0:
        return under
    solid = colour[1]
    return tuple(solid * c + (1 - solid) * u for c, u in zip(colour[0], under, strict=True))


def _declarations(css: str) -> list[tuple[str, str, bool]]:
    """(property, value, whether it is !important), for those that can hide text."""
    css = re.sub(r"/\*.*?(?:\*/|$)", "", css, flags=re.S)
    css = re.sub(r"\\([0-9a-fA-F]{1,6})\s?", lambda m: chr(min(int(m[1], 16), 0x10FFFF)), css)
    out = []
    for part in css.lower().split(";"):
        name, _, value = part.partition(":")
        value, mark, _ = value.partition("!")
        if (name := name.strip()) in _WANTED and (value := " ".join(value.split())):
            out.append((name, value, bool(mark)))
    return out


_PICTURE = re.compile(r"url\(|gradient|var\(|image|^unknown$")


def _put(style: Style, css: list[tuple[str, str, bool]], rank: tuple[int, ...]) -> None:
    """Add declarations, where they outrank what is there. Shorthands are spelled out."""
    for name, value, important in css:
        if name == "font":
            size = re.search(r"(?:^|\s)((?:\d+\.?\d*|\.\d+)(?:px|pt|r?em|%)|0)(?=[/\s]|$)", value)
            if not size:
                continue
            name, value = "font-size", size[1]
        elif name.startswith("overflow"):
            name = "overflow"
        full = (int(important), *rank)
        parts = {name: value}
        if name == "background":  # sets the colour and the picture, even to nothing
            picture = value if _PICTURE.search(value) else "none"
            parts = {"background-color": value, "background-image": picture}
        for key, part in parts.items():
            if key not in style or style[key][0] <= full:
                style[key] = (full, part)


# --- style sheets: tag, .class, #id, and those inside one another ---

_SIMPLE = re.compile(r"(\*|[a-zA-Z][\w-]*)?((?:[.#][\w-]+)*)")


@dataclass(frozen=True)
class _Simple:
    tag: str
    classes: frozenset[str]
    id: str

    def fits(self, node: _Simple) -> bool:
        return (
            (not self.tag or self.tag == node.tag)
            and (not self.id or self.id == node.id)
            and self.classes <= node.classes
        )


@dataclass(frozen=True)
class _Rule:
    path: tuple[_Simple, ...]  # the last is the element itself, the others are above it
    css: tuple[tuple[str, str, bool], ...]
    rank: tuple[int, ...]


def _simple(text: str) -> _Simple | None:
    if not text or not (found := _SIMPLE.fullmatch(text)):
        return None
    names = re.findall(r"([.#])([\w-]+)", found[2])
    ids = [n for kind, n in names if kind == "#"]
    classes = frozenset(n for kind, n in names if kind == ".")
    return _Simple((found[1] or "").replace("*", "").lower(), classes, ids[0] if ids else "")


def _unsure(css: list[tuple[str, str, bool]]) -> list[tuple[str, str, bool]]:
    """Of a rule that may or may not apply, only that the colours aren't known."""
    return [(n, "unknown", i) for n, _, i in css if n.startswith("background") or n == "color"]


def _rules(sheet: str) -> list[_Rule]:
    """Rules in @media and with other selectors may not apply, so they hide nothing."""
    sheet = re.sub(r"/\*.*?(?:\*/|$)|<!--|-->", "", sheet, flags=re.S)
    out: list[_Rule] = []
    inside = 0  # how many @media or the like this is in
    for found in re.finditer(r"([^{};]*)([{};])", sheet):
        if len(out) >= MAX_RULES:
            break
        head = " ".join(found[1].split())
        if found[2] == "}":
            inside = max(0, inside - 1)
        elif found[2] == "{" and head.startswith("@"):
            inside += 1
        elif found[2] == "{":
            end = sheet.find("}", found.end())
            css = _declarations(sheet[found.end() : end if end >= 0 else len(sheet)])
            inside += 1  # its own closing brace comes next
            for selector in head.split(",") if css else []:
                words = re.sub(r"\s*[>+~]\s*", " ", selector).split()
                plain = [_simple(re.sub(r"[:\[].*", "", w)) for w in words]
                if not plain or None in plain:
                    continue
                sure = inside == 1 and not re.search(r"[>+~:\[]", selector)
                ids = sum(bool(s.id) for s in plain)
                rank = (0, ids, sum(len(s.classes) for s in plain), sum(bool(s.tag) for s in plain))
                known = css if sure else _unsure(css)
                out.append(_Rule(tuple(plain), tuple(known), (*rank, len(out))))
    return out


# --- the page ---


@dataclass(frozen=True)
class _Box:
    """An open element, and how text straight inside it would look."""

    node: _Simple
    gone: bool = False  # and nothing inside it can be seen either
    visible: bool = True
    size: float = 16
    indent: float = 0
    colour: tuple[RGB, float] | None = (BLACK, 1.0)  # and how solid it is; None if not known
    under: RGB | None = WHITE  # the background; None if it isn't known

    @property
    def seen(self) -> bool:
        ink = _over(self.colour, self.under)
        same = (self.colour is not None and self.colour[1] == 0) or (
            ink is not None
            and self.under is not None
            and all(abs(a - b) <= SAME_COLOUR for a, b in zip(ink, self.under, strict=True))
        )
        hidden = self.gone or not self.visible or self.size <= TINY or abs(self.indent) > FAR
        return not (hidden or same)


_NEVER = {"head", "title", "style", "script", "template", "noscript"}
_IN_HEAD = {"title", "style", "script", "template", "noscript", "meta", "link", "base"}
_VOID = {"area", "base", "br", "col", "embed", "hr", "img", "input", "link", "meta", "param"}
_VOID |= {"source", "track", "wbr"}
_BLOCKS = {"address", "article", "aside", "blockquote", "center", "details", "dialog", "dd", "div"}
_BLOCKS |= {"dl", "dt", "fieldset", "figure", "footer", "form", "header", "hr", "li", "main"}
_BLOCKS |= {"nav", "ol", "p", "pre", "section", "table", "ul", *(f"h{i}" for i in range(1, 7))}
_CELLS, _GROUPS = {"td", "th"}, {"tbody", "thead", "tfoot"}
_WALLS = {"table", "caption", "button", "object", *_CELLS}  # a tag outside isn't closed inside
# Tags that end others left open, as HTML allows: which ones, and where to stop looking.
_ENDS = {
    "li": ({"li"}, {"ul", "ol"} | _WALLS),
    "dt": ({"dt", "dd"}, {"dl"} | _WALLS),
    "dd": ({"dt", "dd"}, {"dl"} | _WALLS),
    "option": ({"option"}, {"select"}),
    **{t: (_CELLS, {"table"}) for t in _CELLS},
    "tr": ({"tr"}, {"table"}),
    **{t: (_GROUPS, {"table"}) for t in _GROUPS},
}
_TABLE = {"table", "tr", *_CELLS, *_GROUPS}
_FORMATTING = {"a", "b", "big", "code", "em", "font", "i", "small", "strike", "strong", "u"}


class _Page(HTMLParser):
    def __init__(self, rules: list[_Rule]) -> None:
        super().__init__(convert_charrefs=True)
        self.by_key: dict[str, list[_Rule]] = {}
        for rule in rules:
            last = rule.path[-1]
            name = f"#{last.id}" if last.id else f".{min(last.classes)}" if last.classes else ""
            self.by_key.setdefault(name or last.tag, []).append(rule)
        self.boxes = [_Box(_Simple("", frozenset(), ""))]
        self.open: Counter[str] = Counter()
        self.text: list[str] = []
        self.work = 0

    def handle_data(self, data: str) -> None:
        if self.boxes[-1].node.tag == "head" and data.strip():
            self._close({"head"}, set())  # text ends the head
        if self.boxes[-1].seen:
            self.text.append(data)

    def handle_startendtag(self, tag: str, attrs: list[tuple[str, str | None]]) -> None:
        self.handle_starttag(tag, attrs)  # HTML ignores the slash of <div/>

    def handle_starttag(self, tag: str, attrs: list[tuple[str, str | None]]) -> None:
        if tag not in _IN_HEAD and self.boxes[-1].node.tag == "head":
            self._close({"head"}, set())
        if tag in _BLOCKS:
            self._close({"p"}, _WALLS)
        if tag in _ENDS:
            self._close(*_ENDS[tag])
        if tag not in _VOID:
            self.open[tag] += 1
            self.boxes.append(self._box(tag, {k: v or "" for k, v in reversed(attrs)}))

    def handle_endtag(self, tag: str) -> None:
        if tag in ("body", "html"):  # what follows is still in the page
            return
        if tag in _TABLE:
            stop = {"table"} - {tag}
        elif tag in _BLOCKS or tag in _FORMATTING:
            stop = _WALLS - {tag}
        else:
            stop = (_BLOCKS | _WALLS) - {tag}
        self._close({tag}, stop)

    def _close(self, tags: set[str], stop: set[str]) -> None:
        """End the nearest of these that is open, and all that is in it."""
        if not any(self.open[t] for t in tags):
            return
        for i in range(len(self.boxes) - 1, 0, -1):
            tag = self.boxes[i].node.tag
            if tag in tags:
                self.open.subtract(b.node.tag for b in self.boxes[i:])
                del self.boxes[i:]
                return
            if tag in stop:
                return

    def _style(self, node: _Simple, attrs: dict[str, str]) -> Style:
        style: Style = {}
        plain = {"hidden": "display:none"} if "hidden" in attrs else {}
        plain |= {k: f"background-color:{attrs[k]}" for k in ("bgcolor",) if k in attrs}
        if node.tag == "font" and "color" in attrs:
            plain["color"] = f"color:{attrs['color']}"
        if node.tag == "body" and "text" in attrs:
            plain["color"] = f"color:{attrs['text']}"
        if "background" in attrs:
            plain["background"] = "background-image:unknown"  # a picture
        _put(style, _declarations(";".join(plain.values())), (-1,))
        above = None
        for key in (f"#{node.id}", *(f".{c}" for c in node.classes), node.tag, ""):
            for rule in self.by_key.get(key, ()):
                self.work += len(above or ()) if len(rule.path) > 1 else 1
                if self.work > MAX_WORK:
                    break
                if not rule.path[-1].fits(node):
                    continue
                if len(rule.path) > 1:
                    above = above or [b.node for b in reversed(self.boxes[-MAX_ABOVE:])]
                    nodes = iter(above)
                    if not all(any(p.fits(n) for n in nodes) for p in reversed(rule.path[:-1])):
                        continue
                _put(style, list(rule.css), rule.rank)
        _put(style, _declarations(attrs.get("style", "")), (1,))
        return style

    def _box(self, tag: str, attrs: dict[str, str]) -> _Box:
        up = self.boxes[-1]
        names = frozenset(attrs.get("class", "").split())
        node = _Simple(tag, names, attrs.get("id", "").strip())
        if up.gone or tag in _NEVER:
            return _Box(node, gone=True)
        css = {k: value for k, (_, value) in self._style(node, attrs).items()}
        for name in ("visibility", "font-size", "color"):  # these pass down by themselves
            if css.get(name) in ("inherit", "unset", "revert", "revert-layer"):
                css[name] = ""

        def far(name: str) -> bool:
            value = css.get(name, "")
            return abs(_px(value) or 0) > FAR

        opacity = _LENGTH.fullmatch(css.get("opacity", "1"))
        faint = opacity and float(opacity[1]) / (100 if opacity[2] == "%" else 1) <= FAINT
        clipped = re.search(r"hidden|clip", css.get("overflow", ""))
        gone = (
            css.get("display") == "none"
            or css.get("mso-hide") == "all"
            or bool(faint)
            or bool(clipped and any(_small(css.get(name)) for name in _ZEROED))
            or (
                css.get("position", "static") not in ("static", "sticky")
                and any(far(side) for side in ("left", "right", "top", "bottom"))
            )
        )
        box = replace(up, node=node, gone=gone)
        if value := css.get("visibility"):
            box = replace(box, visible=value in ("visible", "initial"))
        if value := css.get("font-size"):
            if value.endswith("%"):
                size = (_px(value) or 0) / 1000 * up.size
            else:
                size = _px(value, up.size)
                size = 16 if size is None else size  # `small`, `calc()` and the like
            box = replace(box, size=size)
        if (indent := _px(css.get("text-indent", ""))) is not None:
            box = replace(box, indent=indent)
        if value := css.get("background-color"):
            box = replace(box, under=_background(value, up.under))
        if _PICTURE.search(css.get("background-image", "")):
            box = replace(box, under=None)
        if value := css.get("color"):
            if value != "currentcolor":
                box = replace(box, colour=_colour(value))
        elif tag == "a" and "href" in attrs and "color" not in css:
            box = replace(box, colour=(LINK, 1.0))
        clips = (css.get("background-clip"), css.get("-webkit-background-clip"))
        if "text" in clips and _PICTURE.search(css.get("background-image", "")):
            box = replace(box, colour=None)  # the picture shows through the letters
        return box


def _small(value: str | None) -> bool:
    size = _px(value or "")
    return size is not None and size <= TINY


def _background(value: str, under: RGB | None) -> RGB | None:
    if value in ("none", "inherit", "initial", "unset"):
        return under
    if _PICTURE.search(value):
        return None
    if (whole := _over(_colour(value), under)) is not None:
        return whole
    for word in re.findall(r"[a-z]+\([^()]*\)|[^\s/]+", value):
        if (found := _over(_colour(word), under)) is not None:
            return found
    return None


class _Sheets(HTMLParser):
    """The page's style sheets, wherever they are in it."""

    def __init__(self) -> None:
        super().__init__(convert_charrefs=True)
        self.inside, self.css, self.templates = False, [], 0

    def handle_starttag(self, tag: str, attrs: list[tuple[str, str | None]]) -> None:
        self.templates += tag == "template"
        media = (dict(attrs).get("media") or "all").strip().lower()
        self.inside = tag == "style" and not self.templates and media in ("all", "screen", "")

    def handle_endtag(self, tag: str) -> None:
        self.inside = False
        if tag == "template":
            self.templates = max(0, self.templates - 1)

    def handle_data(self, data: str) -> None:
        if self.inside:
            self.css.append(data)


def visible_text(html: str) -> str:
    sheets = _Sheets()
    sheets.feed(html)
    sheets.close()
    page = _Page(_rules("\n".join(sheets.css)))
    page.feed(html)
    page.close()
    return re.sub(r"\n\s*\n+", "\n\n", "\n".join(page.text)).strip()


# --- the parts of a mail ---


def body_text(msg: EmailMessage) -> str:
    """What a mail program would show: of alternatives, the HTML one; of parts below
    one another, all; of a page and its pictures, the page. Attachments are left out."""
    return _part(msg)[1].replace("\r\n", "\n").strip()


def _part(part: EmailMessage) -> tuple[bool, str]:
    """(whether it has HTML text, the text)"""
    kind = part.get_content_type()
    if part.get_content_disposition() == "attachment":
        return False, ""
    if part.is_multipart():
        found = [_part(p) for p in part.get_payload()]
        if kind == "multipart/related":
            ids = [str(p.get("Content-ID", "")).strip() for p in part.get_payload()]
            start = str(part.get_param("start") or "").strip()
            page = ids.index(start) if start and start in ids else 0
            found = found[page : page + 1]
        found = [(html, text) for html, text in found if text.strip()]
        if kind == "multipart/alternative" and found:
            return next((f for f in reversed(found) if f[0]), found[-1])
        return any(html for html, _ in found), "\n\n".join(text for _, text in found)
    if kind == "text/html":
        return True, visible_text(_decode_part(part))
    return False, _decode_part(part) if kind == "text/plain" else ""
