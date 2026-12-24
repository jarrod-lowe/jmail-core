"""M3's rare words, chosen from what a person can see in an email.

The original sampler (evaluate.m3_cases) took the alphabetically first letter
run over 4 letters found in no other message. At stage 1 every miss was a
fragment cut from a token inside a URL, which nobody would type. The owner
changed the sampler on 2026-12-24, after M3 missed its mark (SEARCH-SPIKE.md,
M3). The original is still measured beside this one.

A case here is a random one of a message's words that are:

- in its indexed subject or body, outside URLs and email addresses;
- over 4 letters, all of them letters (a-z and à-ÿ, as corpustext.words), and
  whole: not joined to a digit, an underscore or any other letter or accent.
  A word beside a dot, an apostrophe, a colon or a hyphen counts, though the
  index may hold the two sides as one token: people see and type such words;
- found in no other message, counted exactly as the original sampler counts
  it: as a letter run anywhere in the subject or body of any other personal
  message or needle, inside a URL or a longer code included.
"""

from __future__ import annotations

import random
import re
import unicodedata
from collections.abc import Iterable
from typing import Any

from . import chain
from .corpustext import CorpusText, words
from .metadata import indexed_view
from .testsets import is_test_record

LONGER_THAN = 4  # letters
_URL = re.compile(r"(?:https?://|www\.)\S+")
# As evaluate.EMAIL_PATTERN. It starts only where a run of its characters does,
# so a long run with no @ is read once, not once per character.
_ADDRESS = re.compile(r"(?<![\w.+-])[\w.+-]*@[\w-]+(?:\.[\w-]+)+")
_TOKEN = re.compile(r"\w+")
_LETTERS = re.compile(r"[a-zà-ÿ]+")


def visible_words(text: str) -> set[str]:
    """The whole words of letters in `text`, lower case, outside URLs and addresses."""
    # What is taken out leaves a "_", so text touching it counts as joined, not whole.
    text = _ADDRESS.sub("_", _URL.sub("_", text.lower()))
    out = set()
    for m in _TOKEN.finditer(text):
        w = m.group()
        beside = text[max(0, m.start() - 1) : m.start()] + text[m.end() : m.end() + 1]
        if _LETTERS.fullmatch(w) and not any(unicodedata.combining(c) for c in beside):
            out.add(w)
    return out


def cases(
    ctx: Any, recs: list[dict[str, Any]], want: dict[str, int], exclude: set[str], seed_offset: int
) -> dict[str, list[dict[str, Any]]]:
    """Up to want["rare_word"] cases, one a message, from messages in random
    order; fewer if the corpus has no more. Called as evaluate.m3_cases is, and
    as there `exclude` limits only which messages become targets."""
    rng = random.Random(ctx.cfg.seed + seed_offset)
    jmap = [indexed_view(r) for r in recs if r.get("set") == "jmap" and r.get("body")]
    needles = [indexed_view(r) for r in recs if r.get("set") == "needles"]
    text = CorpusText(jmap, needles, check=chain.check)
    targets = [i for i, r in enumerate(jmap) if r["key"] not in exclude]
    out: list[dict[str, Any]] = []
    for n, i in enumerate(rng.sample(targets, k=len(targets))):
        if len(out) >= want["rare_word"]:
            break
        if n % 500 == 0:
            chain.check("M3 rare words in visible text")
        r = jmap[i]
        unique = text.unique_words(i, longer_than=LONGER_THAN)
        if not unique:
            continue
        seen = visible_words(f"{r.get('subject') or ''}\n{r['body']}")
        found = [w for w in unique if w in seen]
        if found:
            # No other message holds the word, so no near duplicate can answer it.
            out.append({"target": r["key"], "query": rng.choice(found), "hits": [r["key"]]})
    return {"rare_word": out} if out else {}


def elsewhere(recs: Iterable[dict[str, Any]], found: list[dict[str, Any]]) -> dict[str, int]:
    """How many of the cases' words some other indexed message now holds. The
    words are rare among personal mail and needles only, so stage 2's Enron mail
    can hold them. It reads what the stage has in memory: a message whose body
    isn't there (step B's added Enron mail) counts by its subject alone."""
    target = {c["query"]: c["target"] for c in found}
    held: set[str] = set()
    messages = subject_only = 0
    for r in recs:
        if is_test_record(r):
            continue
        if messages % 1000 == 0:
            chain.check("M3 rare words in other messages")
        messages += 1
        subject_only += "body" not in r
        runs = words(f"{r.get('subject') or ''} {r.get('body') or ''}")
        held.update(w for w in target.keys() & set(runs) if target[w] != r["key"])
    return {
        "words": len(found),
        "elsewhere": len(held),
        "messages": messages,
        "subject_only": subject_only,
    }
