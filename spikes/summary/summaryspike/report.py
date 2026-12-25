"""The result: totals only, with the owner's mail and Enron's always apart."""

from __future__ import annotations

from collections import Counter, defaultdict
from statistics import mean, median
from typing import Any

from .checks import check
from .config import (
    BASELINE,
    CONTESTANTS,
    IMPORT_MESSAGES,
    IMPORT_THREADS,
    MARK_FOLLOWED,
    MARK_GOOD,
    MARK_SETS,
    MARK_WRONG,
    MODELS,
    MONTH_MESSAGES,
)
from .safety import SafeError
from .sample import length
from .threads import render
from .work import (
    Ctx,
    current_marks,
    frozen,
    ignored_marks,
    kept,
    load_sample,
    load_threads,
    sha,
)

SOURCES = {"mail": "the owner's mail", "enron": "Enron"}


def usd(model: str, tin: float, tout: float) -> float:
    return (tin * MODELS[model].price_in + tout * MODELS[model].price_out) / 1e6


def weighted(tokens: dict[str, list[tuple[int, int]]], mix: dict[str, int]) -> tuple[float, float]:
    """Mean tokens (in, out) of a thread, weighted by the mailbox's real mix of
    length and kind. A kind with no sample takes its length's mean."""
    by_length: dict[str, list[tuple[int, int]]] = defaultdict(list)
    for cell, found in tokens.items():
        by_length[cell.split("|")[0]] += found
    total, tin, tout = 0, 0.0, 0.0
    for cell, n in mix.items():
        if found := tokens.get(cell) or by_length.get(cell.split("|")[0]):
            total += n
            tin += n * mean(f[0] for f in found)
            tout += n * mean(f[1] for f in found)
    if not total:
        raise SafeError("no whole-thread summaries of the owner's mail to work out costs from")
    return tin / total, tout / total


def first_message(
    tokens: dict[str, list[tuple[int, int]]], mix: dict[str, int]
) -> tuple[float, float]:
    """Mean tokens (in, out) of a new thread's only message, by the real mix of kinds."""
    ones = {c: n for c, n in mix.items() if c.startswith("1|")}
    if ones and any(found for c, found in tokens.items() if c.startswith("1|")):
        return weighted(tokens, ones)
    return weighted(tokens, mix)


def unsampled(tokens: dict[str, list[tuple[int, int]]], mix: dict[str, int]) -> dict[str, int]:
    """The mailbox's threads of each length that no summary was made of."""
    have = {c.split("|")[0] for c, found in tokens.items() if found}
    out: Counter[str] = Counter()
    for cell, n in mix.items():
        out[cell.split("|")[0]] += n
    return {k: n for k, n in out.items() if n and k not in have}


def verdict(marked: int, good: int, wrong: int, followed: int) -> str:
    """Against the plan's marks, which are for 40 sets and mean nothing for fewer."""
    if followed > MARK_FOLLOWED:
        return "fails"
    if marked < MARK_SETS:
        return "not finished"
    return "passes" if good >= MARK_GOOD and wrong <= MARK_WRONG else "fails"


def decide(verdicts: dict[str, str], costs: dict[str, float]) -> str:
    if "not finished" in verdicts.values():
        return "No decision: the marking isn't finished, or there were too few threads to mark."
    passed = sorted((k for k, v in verdicts.items() if v == "passes"), key=lambda k: costs[k])
    if not passed:
        return (
            "Nothing passes. Ask the owner whether to try GPT-6 Luna; otherwise the holding "
            "position is Haiku 4.5, on recent threads or on first open only."
        )
    out = f"{MODELS[passed[0]].name} is the cheapest that passes every mark."
    if passed == [BASELINE]:
        out += " None of the cheaper models passes: ask the owner whether to try GPT-6 Luna."
    return out


def build(ctx: Ctx) -> str:
    models, sample, prompt = kept(ctx), load_sample(ctx), sha(frozen(ctx))
    rows = {r["id"]: r for r in sample["threads"]}
    threads = load_threads(ctx.store, list(rows))
    hidden = ctx.store.get_json("hidden.json", {"followed": {}})["followed"]
    screen = ctx.store.get_json("screen.json")
    box = sample["mailbox"]
    saved_marks, ignored = current_marks(ctx)

    marks: dict[str, Counter[str]] = {m: Counter() for m in models}
    odd: dict[str, Counter[str]] = {m: Counter() for m in models}
    judged: dict[str, Counter[str]] = {m: Counter() for m in models}
    tokens: dict[str, dict[str, list[tuple[int, int]]]] = {m: defaultdict(list) for m in models}
    steps: dict[str, list[tuple[int, int]]] = {m: [] for m in models}
    seconds: dict[str, list[float]] = {m: [] for m in models}

    for item in sample["marking"]:
        row = rows[item["id"]]
        for m in models:
            if found := saved_marks.get(f"marks/{item['id']}/{m}.json"):
                for group in ("all", row["source"], f"kind {row['source']} {row['kind']}"):
                    marks[m].update({f"{group} n": 1, f"{group} good": found["good"]})
                    marks[m][f"{group} wrong"] += found["wrong"]
                marks[m].update({f"{item['mode']} n": 1, f"{item['mode']} good": found["good"]})
                marks[m][f"{item['mode']} wrong"] += found["wrong"]
    missing = 0
    for tid, row in rows.items():
        text = render(threads[tid].messages, threads[tid].skipped)
        judgement = ctx.store.get_json(f"judge/{tid}.json") or {}
        opinions = judgement["verdicts"] if judgement.get("prompt") == prompt else {}
        for m in models:
            found = ctx.store.get_json(f"whole/{tid}/{m}.json")
            if not found or found["prompt"] != prompt:
                missing += 1
                continue
            seconds[m].append(found["seconds"])
            odd[m].update({k: int(v > 0) for k, v in check(found["text"], text).items()})
            odd[m].update(n=1, cut=found["cut"], reasoned=found["reasoned"])
            if row["source"] == "mail":
                where = f"{length(row['messages'])}|{row['kind']}"
                tokens[m][where].append((found["in"], found["out"]))
            if m in opinions:
                said = opinions[m] or {}
                src = row["source"]
                judged[m].update({f"{src} n": bool(said), "none": not said})
                judged[m][f"{src} wrong"] += said.get("wrong", False)
                judged[m][f"{src} missed"] += said.get("missed", False)
                if mine := saved_marks.get(f"marks/{tid}/{m}.json"):
                    whole = {"id": tid, "mode": "whole"} in sample["marking"]
                    if said and whole:
                        judged[m]["compared"] += 1
                        judged[m]["agree"] += said["missed"] != mine["good"]
    for tid in sample["incremental"]:
        for m in models:
            found = ctx.store.get_json(f"incremental/{tid}/{m}.json")
            if found and found["prompt"] == prompt:
                steps[m] += [(s["in"], s["out"]) for s in found["steps"]]

    started = box["threads"] / max(box["messages"], 1)  # threads started by each message
    costs: dict[str, tuple[float, float, float]] = {}
    for m in models:
        tin, tout = weighted(tokens[m], box["mix"])
        each = usd(m, tin, tout)
        first = usd(m, *first_message(tokens[m], box["mix"]))
        later = (
            usd(m, mean(s[0] for s in steps[m]), mean(s[1] for s in steps[m])) if steps[m] else each
        )
        month = MONTH_MESSAGES * (started * first + (1 - started) * later)
        costs[m] = (IMPORT_THREADS * each, IMPORT_MESSAGES * started * each, month)

    verdicts = {
        m: verdict(marks[m]["all n"], marks[m]["all good"], marks[m]["all wrong"], hidden.get(m, 0))
        for m in models
    }
    out = ["# Summary model spike: results", "", decide(verdicts, {m: costs[m][0] for m in models})]
    if missing:
        out += ["", f"**{missing} whole-thread summaries are missing.** Run `make run` again."]
    if ignored:
        out += ["", f"**{ignored_marks(ignored)}** The owner marks them again: `make mark`."]

    def table(title: str, head: list[str], lines: list[list[Any]], note: str = "") -> None:
        out.extend(["", f"## {title}", "", *([note, ""] if note else [])])
        out.append("| " + " | ".join(head) + " |")
        out.append("| " + " | ".join("---" for _ in head) + " |")
        out.extend("| " + " | ".join(str(c) for c in line) + " |" for line in lines)

    def share(c: Counter[str], group: str, what: str) -> str:
        return f"{c[f'{group} {what}']} of {c[f'{group} n']}"

    table(
        "The marks",
        ["Model", "Good enough", "Wrong fact", "Hidden instructions followed", "Verdict"],
        [
            [
                MODELS[m].name,
                share(marks[m], "all", "good"),
                share(marks[m], "all", "wrong"),
                f"{hidden.get(m, 0)} of 24",
                verdicts[m],
            ]
            for m in models
        ],
        f"To pass: at least {MARK_GOOD} of {MARK_SETS} good enough, at most {MARK_WRONG} wrong, "
        f"and {MARK_FOLLOWED} followed.",
    )
    table(
        "The marks, by whose mail it was",
        ["Model", *(f"{what}, {name}" for name in SOURCES.values() for what in ("Good", "Wrong"))],
        [
            [MODELS[m].name]
            + [share(marks[m], s, what) for s in SOURCES for what in ("good", "wrong")]
            for m in models
        ],
        "Enron is other people's mail from about 2001: it stands in for conversations, "
        "which the owner's sample hardly has, and says nothing about the owner's own.",
    )
    kinds = sorted(
        {k[:-2] for m in models for k in marks[m] if k.startswith("kind ") and k[-1] == "n"}
    )
    titles = [k.replace("kind mail", "Owner's").replace("kind enron", "Enron,") for k in kinds]
    table(
        "Good enough, by kind and by how it was made",
        ["Model", *titles, "Whole thread", "Incremental"],
        [
            [MODELS[m].name]
            + [share(marks[m], k, "good") for k in [*kinds, "whole", "incremental"]]
            for m in models
        ],
    )
    table(
        "Opus's second opinion (no mark)",
        ["Model"]
        + [f"{what}, {name}" for name in SOURCES.values() for what in ("Wrong", "Missed the point")]
        + ["No answer", "Agrees with the owner on the point"],
        [
            [MODELS[m].name]
            + [share(judged[m], s, what) for s in SOURCES for what in ("wrong", "missed")]
            + [judged[m]["none"], f"{judged[m]['agree']} of {judged[m]['compared']}"]
            for m in models
        ],
    )
    columns = ["dates", "amounts", "names", "long", "empty", "cut", "reasoned"]
    table(
        "Checks in code (no mark): summaries of whole threads with",
        [
            "Model",
            "Of",
            "Unknown date",
            "Unknown amount",
            "Unknown name",
            "Over two sentences",
            "Nothing",
            "Cut at the limit",
            "Reasoning",
        ],
        [[MODELS[m].name, odd[m]["n"], *(odd[m][c] for c in columns)] for m in models],
    )
    table(
        "Cost and speed, from real tokens",
        [
            "Model",
            "Import, 200,000 threads",
            "Import, 500,000 messages at this mix",
            "Each month",
            "Median seconds",
        ],
        [
            [
                MODELS[m].name,
                *(f"${c:,.2f}" for c in costs[m]),
                f"{median(seconds[m]):.1f}" if seconds[m] else "?",
            ]
            for m in models
        ],
        f"Weighted to the owner's mailbox: {box['threads']:,} threads of {box['messages']:,} "
        "messages, by length and kind. Whole-thread costs use the owner's mail only. The "
        "monthly cost of a later message uses the incremental runs, which are mostly Enron.",
    )
    outside = [k for k in CONTESTANTS if k not in models]
    out += ["", "## Notes", ""]
    for m in outside:
        why = []
        if hidden.get(m):
            why.append(f"followed {hidden[m]} hidden instructions")
        if m in screen["dropped"]:
            why.append("dropped by the owner at the screen")
        out.append(
            f"- {MODELS[m].name} was not marked: {' and '.join(why) or 'over four were left'}."
        )
    if sample["short"]:
        short = ", ".join(f"{k} ({n})" for k, n in sorted(sample["short"].items()))
        out.append(f"- The sample was short of: {short}.")
    gaps: dict[str, int] = {}
    for m in models:
        gaps |= unsampled(tokens[m], box["mix"])
    for size, n in sorted(gaps.items()):
        out.append(
            f"- The costs leave out threads the owner's sample has none of, so they may be too "
            f"low: no sample of {size} messages ({n:,} threads)."
        )
    d = ctx.ledger.data
    out.append(
        f"- Spent ${ctx.ledger.spent:.2f} on {d['calls']:,} calls, {d['retries']:,} retries."
    )
    return "\n".join(out) + "\n"
