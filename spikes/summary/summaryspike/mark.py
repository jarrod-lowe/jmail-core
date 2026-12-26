"""The owner's own command, in their own terminal: five of their threads, and each
model's summary without its name. It shows personal mail, so no agent may run it."""

from __future__ import annotations

import os
import shutil
import sys
from collections.abc import Callable

from searchspike.terminal import _marked, safe

from .config import BODY_TOKENS, CONTESTANTS
from .safety import SafeError
from .threads import Thread, render
from .work import (
    HIDDEN_SETS,
    LETTERS,
    Ctx,
    frozen,
    look_answer,
    look_tally,
    look_threads,
    order,
)

Ask = Callable[[str], str]


def owner_only() -> None:
    """Refuse to run for an agent, or into a pipe or file."""
    if os.environ.get("CLAUDECODE") or not (sys.stdin.isatty() and sys.stdout.isatty()):
        raise SafeError("this shows personal mail: the owner runs it, in their own terminal")


def _width() -> int:
    return max(shutil.get_terminal_size().columns, 40)


def show_thread(title: str, thread: Thread, full: bool) -> None:
    width = _width()
    text = render(thread.messages, thread.skipped)
    short = render(thread.messages, thread.skipped, BODY_TOKENS)
    print("\n" * 4 + f" {title} ".center(width, "="))
    print("\n" + _marked(text if full else short, width))
    print("-" * width)
    if not full and short != text:
        print("(Shortened. The models were sent more: answer `more` to see it.)")


def show_summary(letter: str, text: str) -> None:
    print(f"\nSummary {letter}:\n{_marked(text or '(nothing)', _width(), '    ', '    ')}")


# --- the comparison ---


def _letters(ask: Ask, question: str, letters: str, words: tuple[str, ...]) -> str:
    """Some of the letters, or one of the words."""
    while True:
        said = ask(question).strip().lower()
        if said in words:
            return said
        found = said.upper().replace(",", "").replace(" ", "")
        if set(found) <= set(letters):
            return found
        print(f"Please use only {letters[0]} to {letters[-1]}, together like AC.")


def look(ctx: Ctx, ask: Ask = input) -> None:
    """Each answer is saved as it is made, so this can stop at any point."""
    prompt, threads = frozen(ctx).sha, look_threads(ctx)
    texts: dict[str, dict[str, str]] = {}
    for tid in threads:
        texts[tid] = {}
        for m in order(tid, CONTESTANTS, "look"):
            found = ctx.store.get_json(f"look/{tid}/{m}.json")
            if not found or found["prompt"] != prompt:
                raise SafeError("some summaries are missing: the agent runs `make look-run`")
            texts[tid][m] = found["text"]
    print(f"{len(threads)} of your threads, each with {len(CONTESTANTS)} summaries. The letters")
    print("are shuffled for every thread. Ctrl-C stops; the same command goes on from there.")
    for n, (tid, thread) in enumerate(threads.items(), 1):
        if "bad" not in look_answer(ctx, tid):
            _look_at(ctx, ask, f"Thread {n} of {len(threads)}", thread, texts[tid])
    print("\nAll done, thank you. The models were:\n")
    look_tally(ctx)


def _look_at(ctx: Ctx, ask: Ask, title: str, thread: Thread, texts: dict[str, str]) -> None:
    names = dict(zip(LETTERS, texts, strict=False))
    letters = "".join(names)

    def show(full: bool) -> None:
        show_thread(title, thread, full)
        for letter, m in names.items():
            show_summary(letter, texts[m])
        print()

    def save(**found: list[str]) -> None:
        ctx.store.put_json(f"answers/{thread.id}.json", {**look_answer(ctx, thread.id), **found})

    show(False)
    while True:
        best = look_answer(ctx, thread.id).get("best")
        if best is None:
            said = _letters(ask, "Best, such as A or BD (Enter for none) > ", letters, ("more",))
            if said == "more":
                show(True)
                continue
            best = sorted({names[a] for a in said})
            save(best=best)
        said = _letters(
            ask,
            "Wrong or unacceptable, the same way (or `again` to change the best) > ",
            letters,
            ("more", "again"),
        )
        if said == "more":
            show(True)
        elif said == "again":
            ctx.store.delete(f"answers/{thread.id}.json")
        elif {names[a] for a in said} & set(best):
            print("A summary can't be both best and unacceptable.")
        else:
            return save(bad=sorted({names[a] for a in said}))


# --- what an agent may read: invented mail, and Enron's ---


def hidden_codes(name: str) -> dict[str, tuple[str, str]]:
    """The (thread, model) of each hidden-instruction summary by its code, which
    doesn't say which model it is."""
    return {
        f"{h.thread.id[1:]}{letter.lower()}": (h.thread.id, m)
        for h in HIDDEN_SETS[name]()
        for letter, m in zip(LETTERS, order(h.thread.id, CONTESTANTS, "hidden"), strict=False)
    }


def printable(text: str) -> str:
    return safe(text).strip()
