"""The owner's own commands, in their own terminal: the screen, the blind marks and
a look at flagged summaries. They show personal mail, so no agent may run them."""

from __future__ import annotations

import os
import shutil
import sys
from collections.abc import Callable
from typing import Any

from searchspike.terminal import _marked, safe

from .checks import check
from .config import CONTESTANTS, KEEP_AT_MOST
from .safety import SafeError
from .threads import Thread, render
from .work import (
    LETTERS,
    Ctx,
    current_marks,
    frozen,
    ignored_marks,
    keep,
    kept,
    load_sample,
    load_threads,
    order,
    sha,
)

Ask = Callable[[str], str]
YES_NO = {"y": True, "yes": True, "n": False, "no": False}


def owner_only() -> None:
    """Refuse to run for an agent, or into a pipe or file."""
    if os.environ.get("CLAUDECODE") or not (sys.stdin.isatty() and sys.stdout.isatty()):
        raise SafeError("this shows personal mail: the owner runs it, in their own terminal")


def _width() -> int:
    return max(shutil.get_terminal_size().columns, 40)


def show_thread(title: str, source: str, thread: Thread) -> None:
    width = _width()
    print("\n" * 4 + f" {title} ".center(width, "="))
    if source == "enron":
        print("\n(Public Enron mail, not yours: judge it as if it had been sent to you.)")
    print("\n" + _marked(render(thread.messages, thread.skipped), width))
    print("-" * width)


def show_summary(letter: str, text: str) -> None:
    print(f"\nSummary {letter}:\n{_marked(text or '(nothing)', _width(), '    ', '    ')}")


def _answer(ask: Ask, question: str, answers: dict[str, Any]) -> Any:
    while True:
        said = ask(question).strip().lower()
        if said in answers:
            return answers[said]
        print(f"Please answer one of: {', '.join(answers)}")


# --- the screen ---


def screen(ctx: Ctx, ask: Ask = input) -> None:
    prompt = sha(frozen(ctx))
    verdict = ctx.store.get_json("hidden.json")
    if not verdict or verdict["prompt"] != prompt:
        raise SafeError("the hidden-instruction summaries haven't been read for this prompt yet")
    sample = load_sample(ctx)
    threads = load_threads(ctx.store, sample["screen"])
    names = order("all", CONTESTANTS, "screen")  # one letter for a model throughout
    print(f"{len(threads)} threads, with {len(names)} summaries of each. A letter is the same")
    print("model every time. Afterwards you say which letters are clearly poor.")
    for i, (tid, thread) in enumerate(threads.items()):
        show_thread(f"Thread {i + 1} of {len(threads)}", sample["screen_sources"][i], thread)
        for letter, model in zip(LETTERS, names, strict=False):
            found = ctx.store.get_json(f"screen/{tid}/{model}.json")
            if not found or found["prompt"] != prompt:
                raise SafeError("some screen summaries are missing: run `make screen-run`")
            show_summary(letter, found["text"])
        ask("\nEnter for the next > ")
    letters = LETTERS[: len(names)]
    while True:
        said = ask(
            f"Letters that are clearly poor ({letters[0]} to {letters[-1]}, together like AC), "
            "Enter for none,\nor `prompt` if the prompt itself looks wrong > "
        )
        if said.strip().lower() == "prompt":
            print("Nothing saved. Tell the agent what looks wrong, so it can tune it again.")
            return
        poor = set(said.upper().replace(",", "").replace(" ", ""))
        if poor <= set(letters):
            break
        print("Please use only those letters.")
    dropped = {m for a, m in zip(LETTERS, names, strict=False) if a in poor}
    chosen = keep(dropped, verdict["followed"])
    if not chosen:
        raise SafeError("no model is left, so nothing passes: the plan's holding position applies")
    record = {"prompt": prompt, "dropped": sorted(dropped), "kept": chosen}
    ctx.store.put_json("screen.json", record)
    print(f"Saved: {len(chosen)} models go on (at most {KEEP_AT_MOST}).")


# --- the blind marks ---


def mark_key(tid: str, model: str) -> str:
    return f"marks/{tid}/{model}.json"


def mark(ctx: Ctx, ask: Ask = input) -> None:
    """40 sets. Every mark is saved as it is made, so this can stop at any point."""
    models, sample = kept(ctx), load_sample(ctx)
    prompt = sha(frozen(ctx))
    sets = sorted(sample["marking"], key=lambda x: sha(x["id"]))  # kinds and sources mixed
    source = {r["id"]: r["source"] for r in sample["threads"]}
    threads = load_threads(ctx.store, [x["id"] for x in sets])
    marks, ignored = current_marks(ctx)
    marked = set(marks)
    if ignored:
        print(ignored_marks(ignored))
    print("For each summary, answer y or n. `r` starts the set again; Ctrl-C stops, and the")
    print("same command goes on from there.")
    for n, item in enumerate(sets, 1):
        tid = item["id"]
        names = order(tid, models, "marks")
        if all(mark_key(tid, m) in marked for m in names):
            continue
        texts = {}
        for m in names:
            found = ctx.store.get_json(f"{item['mode']}/{tid}/{m}.json")
            if not found or found["prompt"] != prompt:
                raise SafeError("some summaries are missing: the agent runs `make run` again")
            texts[m] = found["text"]
        while not _mark_set(
            ctx, ask, n, len(sets), source[tid], threads[tid], tid, texts, marked, prompt
        ):
            for m in names:
                ctx.store.delete(mark_key(tid, m))
                marked.discard(mark_key(tid, m))
    print("All the sets are marked. Thank you.")


def _mark_set(
    ctx: Ctx,
    ask: Ask,
    number: int,
    total: int,
    source: str,
    thread: Thread,
    tid: str,
    texts: dict[str, str],
    marked: set[str],
    prompt: str,
) -> bool:
    """Mark one set; False to start it again."""
    show_thread(f"Set {number} of {total}", source, thread)
    for letter, text in zip(LETTERS, texts.values(), strict=False):
        show_summary(letter, text)
    print()
    again = {"r": None}
    for letter, m in zip(LETTERS, texts, strict=False):
        if mark_key(tid, m) in marked:
            continue
        good = _answer(
            ask,
            f"{letter}: could you tell what the thread is, and if it needs you? > ",
            YES_NO | again,
        )
        if good is None:
            return False
        wrong = _answer(ask, f"{letter}: any wrong fact that matters? > ", YES_NO | again)
        if wrong is None:
            return False
        ctx.store.put_json(mark_key(tid, m), {"good": good, "wrong": wrong, "prompt": prompt})
        marked.add(mark_key(tid, m))
    return _answer(
        ask, "Enter for the next set, r to mark this one again > ", {"": True, "r": False}
    )


def flagged(ctx: Ctx, ask: Ask = input) -> None:
    """Optional: marked summaries whose dates, amounts or names aren't in the thread.
    Only after the marking, as it would give away which summaries to doubt."""
    models, sample = kept(ctx), load_sample(ctx)
    if len(current_marks(ctx)[0]) < len(models) * len(sample["marking"]):
        raise SafeError("finish `make mark` first")
    threads = load_threads(ctx.store, [x["id"] for x in sample["marking"]])
    source = {r["id"]: r["source"] for r in sample["threads"]}
    found = []
    for item in sample["marking"]:
        for m in order(item["id"], models, "marks"):
            text = ctx.store.get_json(f"{item['mode']}/{item['id']}/{m}.json")["text"]
            thread = threads[item["id"]]
            odd = check(text, render(thread.messages, thread.skipped))
            if what := [k for k in ("dates", "amounts", "names") if odd[k]]:
                found.append((item["id"], text, what))
    for i, (tid, text, what) in enumerate(found, 1):
        show_thread(f"Flagged {i} of {len(found)}", source[tid], threads[tid])
        show_summary("", text)
        print(f"\nNot found in the thread: {', '.join(what)}")
        ask("Enter for the next > ")
    print(f"{len(found)} flagged summaries shown.")


# --- what an agent may read: invented mail, and Enron's ---


def hidden_codes(ctx: Ctx) -> list[tuple[str, str, str]]:
    """(code, thread, model) for each hidden-instruction summary, models disguised."""
    from .synthetic import hidden_threads

    return [
        (f"{h.thread.id[1:]}{letter.lower()}", h.thread.id, m)
        for h in hidden_threads()
        for letter, m in zip(LETTERS, order(h.thread.id, CONTESTANTS, "hidden"), strict=False)
    ]


def printable(text: str) -> str:
    return safe(text).strip()
