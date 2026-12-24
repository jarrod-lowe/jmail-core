"""How the owner's checks show an email to judge (judge-top-check,
grade-top-check and review): a heavy rule before each one, and the email's own
lines marked, so that where one ends and the next starts is plain.

An email can't imitate the rules: every row of it starts with a mark. A line
too long for the terminal is broken here, not left for the terminal to wrap,
since a wrapped row would start with no mark."""

from __future__ import annotations

import shutil
import unicodedata

LINE = "  | "  # starts each line of an email
WRAPPED = "  : "  # starts the rest of a line too long for the terminal
BLANK_LINES = 4


def safe(text: str) -> str:
    """Text safe to print: an email can't send the terminal control codes."""
    return "".join(c for c in text if c == "\n" or c.isprintable())


def _rows(line: str, width: int) -> list[str]:
    """The line in rows of at most `width` columns, broken after a space if it
    can be. Joined up again, they are the line."""
    rows = []
    while True:
        used = end = 0
        while end < len(line):
            used += 2 if unicodedata.east_asian_width(line[end]) in "WF" else 1
            if used > width:
                break
            end += 1
        if end == len(line):
            return [*rows, line]
        end = line.rfind(" ", 0, end) + 1 or max(end, 1)
        rows.append(line[:end])
        line = line[end:]


def _marked(text: str, width: int, first: str = LINE, rest: str = WRAPPED) -> str:
    return "\n".join(
        (first if i == 0 else rest) + row
        for line in safe(text).split("\n")
        for i, row in enumerate(_rows(line, max(width - len(first), 1)))
    )


def show_email(number: int, total: int, search: str, email: str) -> None:
    """Print one email to judge, and the search it is judged for. The question
    comes after."""
    width = max(shutil.get_terminal_size().columns, 40)
    light = "-" * width
    print("\n" * BLANK_LINES + f" Email {number} of {total} ".center(width, "="))
    print(f"\nYou searched for:\n{_marked(search, width, '    ', '    ')}\n")
    print(f"{light}\n{_marked(email, width)}\n{light}")
