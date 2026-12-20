"""Synthetic needles with known answers (safe for git: all invented).

Run `uv run python spike.py needles` to regenerate needles.json.
"""

from __future__ import annotations

import random
import string
from typing import Any

FIRST = ["Jane", "Sam", "Aroha", "Wiremu", "Priya", "Lena", "Tom", "Mei", "Kai", "Ruth"]
LAST = ["Doe", "Ngata", "Smith", "Fischer", "Tanaka", "Martin", "Brown", "Patel"]
DOMAINS = ["example.com", "example.org", "example.net", "example.co.nz"]
SHOPS = ["Kiwi Hardware", "Harbour Books", "Southern Outdoor", "Tui Electronics"]

NON_ENGLISH = {
    "mi": [
        (
            "Hui whānau",
            "Kia ora koutou, ka tū te hui whānau ki te marae ā te Rātapu. Nau mai ki te kai {w}.",
            "marae",
        )
    ],
    "de": [
        (
            "Rechnung",
            "Guten Tag, die Rechnung für die Reparatur ist noch nicht bezahlt. "
            "Bitte überweisen Sie den Betrag bis Freitag. Stichwort {w}.",
            "überweisen",
        )
    ],
    "ja": [("会議のお知らせ", "明日の会議は午後三時からです。資料は{w}に置きました。", "会議")],
    "fr": [
        (
            "Réservation",
            "Bonjour, nous avons bien reçu votre réservation pour la "
            "chambre double. Le code est {w}.",
            "réservation",
        )
    ],
    "es": [("Factura", "Hola, adjuntamos la factura del mes pasado con el código {w}.", "factura")],
    "nl": [
        (
            "Afspraak",
            "Beste, de afspraak bij de tandarts is verplaatst naar dinsdag. Kenmerk {w}.",
            "tandarts",
        )
    ],
}
STEMS = [
    ("invoices", "invoice"),
    ("receipts", "receipt"),
    ("bookings", "booking"),
    ("payments", "payment"),
    ("renewals", "renewal"),
    ("deliveries", "delivery"),
    ("appointments", "appointment"),
    ("quotes", "quote"),
    ("tickets", "ticket"),
    ("reminders", "reminder"),
]


def _person(rng: random.Random) -> tuple[str, str]:
    first, last = rng.choice(FIRST), rng.choice(LAST)
    return f"{first} {last}", f"{first.lower()}.{last.lower()}@{rng.choice(DOMAINS)}"


def _word(rng: random.Random, n: int = 8) -> str:
    return "".join(rng.choice(string.ascii_lowercase) for _ in range(n))


def _base(rng: random.Random, i: int, cls: str) -> dict[str, Any]:
    name, addr = _person(rng)
    _, to = _person(rng)
    return {
        "key": f"needle:{i:04d}",
        "class": cls,
        "type": "email",
        "from": addr,
        "from_name": name,
        "to": [to],
        "date": 1640995200 + rng.randrange(0, 4 * 365 * 86400),
        "labels": ["needles"],
        "read": rng.random() < 0.8,
        "flagged": rng.random() < 0.03,
        "lang": "en",
    }


def _code(rng: random.Random, kind: int) -> tuple[str, str]:
    d = lambda n: "".join(rng.choice(string.digits) for _ in range(n))  # noqa: E731
    up = lambda n: "".join(rng.choice(string.ascii_uppercase) for _ in range(n))  # noqa: E731
    return [
        (f"{d(3)}-{d(7)}-{d(7)}", "Your order {c} from {shop} has shipped."),
        (f"{up(1)}-{d(3)}", "Ref: {c}. Please quote this reference when you call."),
        (f"{up(2)}{d(4)}", "Your flight {c} departs at 6:40 am. Check in online."),
        (f"INV-{d(6)}", "Invoice {c} for your recent purchase from {shop} is attached."),
        (f"{up(3)}{d(3)}{up(1)}", "Your booking code is {c}. Show it at the counter."),
        (f"${int(d(4)):,}.{d(2)}", "The total due is {c}, payable within 14 days."),
        (f"{d(4)} {d(4)} {d(4)}", "Tracking number {c} for your parcel."),
    ][kind]


def generate_needles(seed: int = 20261221, total: int = 1000) -> list[dict[str, Any]]:
    rng = random.Random(seed)
    out: list[dict[str, Any]] = []
    i = 0

    def add(n: dict[str, Any]) -> None:
        nonlocal i
        out.append(n)
        i += 1

    # Non-English: 60 (10 per language), the query is a word from the text.
    for lang, items in NON_ENGLISH.items():
        for _ in range(10):
            subject, body, word = items[0]
            unique = _word(rng)
            n = _base(rng, i, "non_english")
            n.update(
                lang=lang, subject=subject, body=body.format(w=unique), query=word, unique=unique
            )
            add(n)
    # Stemming: 40; the query is a plural the text only has in the singular.
    for k in range(40):
        plural, singular = STEMS[k % len(STEMS)]
        unique = _word(rng)
        n = _base(rng, i, "stemming")
        n.update(
            subject=f"Your {singular} {unique}",
            body=f"Here is the {singular} we discussed, reference {unique}. "
            f"Let us know if anything is wrong.",
            query=f"{plural} {unique}",
            unique=unique,
        )
        add(n)
    # Email addresses and domains: 80.
    for _ in range(80):
        name, addr = _person(rng)
        local, domain = addr.split("@")
        tagged = f"{local}+{_word(rng, 5)}@{domain}"
        n = _base(rng, i, "email")
        n.update(
            subject="Updated contact details",
            body=f"Please use {tagged} for billing from now on. Thanks, {name}",
            query=tagged,
            unique=tagged,
        )
        add(n)
    # Person with an email and an rss feed address (M2 person across types).
    for k in range(4):
        n = _base(rng, i, "person_rss")
        n["from"] = "jane.doe@example.co.nz" if k % 2 == 0 else "feed:jane-doe-blog"
        n["type"] = "email" if k % 2 == 0 else "rss"
        unique = _word(rng)
        n.update(
            subject=f"Garden notes {unique}",
            body=f"Notes on the garden, {unique}.",
            query=unique,
            unique=unique,
        )
        add(n)
    # Codes and numbers: the rest.
    while len(out) < total:
        code, template = _code(rng, rng.randrange(7))
        n = _base(rng, i, "codes")
        body = template.format(c=code, shop=rng.choice(SHOPS))
        n.update(subject=body.split(".")[0][:60], body=body, query=code, unique=code)
        add(n)
    return out
