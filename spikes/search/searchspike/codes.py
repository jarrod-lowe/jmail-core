"""Extract codes, addresses and numbers, with normalised variants.

Written to the `codes` full-text field (standard analyzer) so an exact token
matches whatever the analyzer does to punctuation (plan, M3 mitigations).
"""

from __future__ import annotations

import re

_EMAIL = re.compile(r"[\w.+-]+@[\w-]+(?:\.[\w-]+)+")
_AMOUNT = re.compile(r"[$€£¥]\s?(\d{1,3}(?:,\d{3})+|\d+)(?:\.(\d{2}))?")
# Tokens mixing letters and digits, or digit groups joined by - / .
_CODE = re.compile(r"\b(?=[\w/.-]*\d)[A-Za-z0-9]+(?:[-/.][A-Za-z0-9]+)*\b")


def _split_alnum(token: str) -> list[str]:
    return re.findall(r"[a-z]+|\d+", token)


def extract_codes(text: str) -> str:
    out: list[str] = []
    for match in _EMAIL.finditer(text):
        addr = match.group(0).lower().strip(".")
        local, _, domain = addr.partition("@")
        out += [addr, local, local.split("+")[0], domain, domain.split(".")[0]]
    without_emails = _EMAIL.sub(" ", text)
    for match in _AMOUNT.finditer(without_emails):
        whole = match.group(1).replace(",", "")
        out.append(whole)
        if match.group(2):
            out.append(f"{whole}.{match.group(2)}")
    for match in _CODE.finditer(without_emails):
        token = match.group(0).lower()
        has_letter = bool(re.search(r"[a-z]", token))
        has_sep = bool(re.search(r"[-/.]", token))
        if not has_letter and not has_sep and len(token) < 5:
            continue  # short plain numbers are just numbers
        if not has_letter and re.fullmatch(r"\d{1,3}(\.\d+)?", token):
            continue
        parts = re.split(r"[-/.]", token)
        out.append(token)
        out.append("".join(parts))
        if len(parts) > 1:
            out.append("".join(parts[:-1]))
            out += parts
        for p in parts:
            pieces = _split_alnum(p)
            if len(pieces) > 1:
                out += pieces
    seen: dict[str, None] = {}
    for tok in out:
        if tok:
            seen.setdefault(tok, None)
    return " ".join(seen)
