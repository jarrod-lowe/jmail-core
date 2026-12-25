"""An invented archive with Enron's layout, for `make rehearse` and the tests where
the real one can't be fetched: maildir names, copies in several folders, no reply
headers. It tests the pipeline. It says nothing about real mail."""

from __future__ import annotations

import io
import random
import tarfile
from email.message import EmailMessage
from email.utils import format_datetime
from pathlib import Path

PEOPLE = ["alder", "birch", "cedar", "dogwood", "elm", "fir", "gum", "hazel", "ivy", "juniper"]
THINGS = [
    "pump",
    "valve",
    "ledger",
    "roof",
    "fence",
    "budget",
    "rota",
    "permit",
    "survey",
    "boiler",
    "contract",
    "van",
]
PLACES = ["Dorrin", "Millbrook", "Corran", "Fernhill", "Northgate", "Tilbury", "Westbrook", "Pell"]
LENGTHS = [1] * 5 + [2, 3, 4, 5, 7, 9, 12, 16]


def _body(rng: random.Random, long: bool) -> str:
    thing, place = rng.choice(THINGS), rng.choice(PLACES)
    lines = [
        f"The {thing} at {place} needs a decision by {rng.randint(1, 28)} March.",
        f"It would cost ${rng.randint(100, 9000):,} and take {rng.randint(2, 9)} days.",
        f"Could you ask {rng.choice(PEOPLE).title()} about the {rng.choice(THINGS)}?",
    ]
    if rng.random() < 0.1:
        lines = [f"Wir haben den {thing} in {place} nicht und die Kosten sind {rng.random():.3f}."]
    if long:
        lines += [f"Item {i}: check the {rng.choice(THINGS)} in {place}." for i in range(700)]
    return "\n".join(lines)


def write_archive(path: Path, threads: int = 1200, seed: int = 9) -> Path:
    rng = random.Random(seed)
    path.parent.mkdir(parents=True, exist_ok=True)
    number = 0
    with tarfile.open(path, "w:gz", compresslevel=1) as tar:
        for t in range(threads):
            a, b = rng.sample(PEOPLE, 2)
            size = LENGTHS[t % len(LENGTHS)]
            kind = rng.choice(["", "", "order receipt", "news"])
            subject = f"{rng.choice(PLACES)} {rng.choice(THINGS)} {t} {kind}".strip()
            quoted = ""
            for i in range(size):
                sender, to = (a, b) if i % 2 == 0 else (b, a)
                text = _body(rng, long=size == 12 and t % 3 == 0 and i < 10)
                msg = EmailMessage()
                number += 1
                msg["Message-ID"] = f"<{number}.standin@example.com>"
                msg["From"] = f"{sender}@example.com"
                crowd = [f"list{n}@example.com" for n in range(30)] if kind == "news" else []
                msg["To"] = ", ".join([f"{to}@example.com", *crowd])
                msg["Subject"] = ("Re: " if i else "") + subject
                msg["Date"] = format_datetime(_when(t, i))
                body = text + (f"\n\n-----Original Message-----\n{quoted}" if quoted else "")
                msg.set_content(body)
                quoted = text
                for folder in ("sent", "all_documents") if i % 2 == 0 else ("inbox",):
                    data = msg.as_bytes()
                    info = tarfile.TarInfo(f"maildir/{a}-x/{folder}/{number}.")
                    info.size = len(data)
                    tar.addfile(info, io.BytesIO(data))
    return path


def _when(thread: int, message: int):
    from datetime import UTC, datetime, timedelta

    return datetime(2001, 1, 1, tzinfo=UTC) + timedelta(hours=7 * thread, days=message)
