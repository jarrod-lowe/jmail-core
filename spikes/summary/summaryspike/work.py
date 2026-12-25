"""The model steps: what each asks, what it would cost, and running it.

A step is a list of Items. Pricing adds up the items not yet done; running calls
them. Replies are saved by request, so a step that stopped can just be run again.
"""

from __future__ import annotations

import hashlib
import json
import random
from collections import Counter
from collections.abc import Callable
from concurrent.futures import ThreadPoolExecutor
from dataclasses import dataclass, field
from typing import Any

from .bedrock import Caller, Ledger, Limiter, run_jobs
from .checks import check
from .config import (
    BASELINE,
    CAP_USD,
    CONTESTANTS,
    JUDGE,
    JUDGE_LIKELY_OUT,
    JUDGE_MAX_OUT,
    KEEP_AT_MOST,
    MODELS,
    PROMPTS,
    SEED,
    SUMMARY_LIKELY_OUT,
    SUMMARY_MAX_OUT,
    THREAD_MAX_TOKENS,
    TUNE_ROUNDS,
    WORKERS,
    Model,
)
from .jmap import RECENT
from .safety import SafeError, say
from .store import Store
from .synthetic import hidden_threads, modern_threads
from .threads import Thread, clean, est_tokens, head, render, show

WHOLE = "Summarise this email thread.\n\n<thread>\n{}\n</thread>"
STEP = (
    "This is the summary of an email thread so far:\n\n<summary>\n{}\n</summary>\n\n"
    "This message has just arrived in it. Write the new summary of the whole thread.\n\n"
    "<new_message>\n{}\n</new_message>"
)


@dataclass
class Ctx:
    """`store` is the private bucket (a folder in a rehearsal). `public` is the local,
    git-ignored folder for tuning on Enron and invented mail."""

    store: Store
    public: Store
    client: Any
    cap: float = CAP_USD
    limits: dict[str, Limiter] | None = None
    sleep: Callable[[float], None] | None = None
    _ledger: Ledger | None = field(default=None, repr=False)

    @property
    def ledger(self) -> Ledger:
        self._ledger = self._ledger or Ledger(self.store, self.cap)
        return self._ledger

    def caller(self, saved: Store) -> Caller:
        kw = {"sleep": self.sleep} if self.sleep else {}
        return Caller(self.client, self.ledger, saved, self.limits, **kw)


@dataclass
class Item:
    step: str
    model: Model
    tokens_in: int
    likely_out: int
    most_out: int
    calls: int
    done: bool
    run: Callable[[], Any]


def sha(text: str) -> str:
    return hashlib.sha256(text.encode()).hexdigest()[:16]


def current_prompt() -> str:
    return (PROMPTS / "summary.txt").read_text()


def frozen(ctx: Ctx) -> str:
    """The frozen prompt. A changed file stops every later step."""
    saved = ctx.store.get_json("prompt.json")
    if not saved:
        raise SafeError("the prompt isn't frozen yet: run `make freeze` after tuning")
    if saved["text"] != current_prompt():
        raise SafeError("prompts/summary.txt has changed since it was frozen")
    return saved["text"]


def load_sample(ctx: Ctx) -> dict[str, Any]:
    if not (sample := ctx.store.get_json("sample.json")):
        raise SafeError("there is no sample yet: run `make sample`")
    return sample


def load_threads(store: Store, ids: list[str]) -> dict[str, Thread]:
    with ThreadPoolExecutor(WORKERS) as pool:
        found = list(pool.map(lambda i: store.get_json(f"threads/{i}.json"), ids))
    if None in found:
        raise SafeError("some of the sample's threads are missing: run `make sample` again")
    return {i: Thread.from_json(t) for i, t in zip(ids, found, strict=True)}


def save_threads(store: Store, threads: dict[str, Thread]) -> None:
    with ThreadPoolExecutor(WORKERS) as pool:
        list(
            pool.map(
                lambda t: store.put_json(f"threads/{t.id}.json", t.to_json()), threads.values()
            )
        )


# --- one summary ---


def whole_text(thread: Thread) -> str:
    return WHOLE.format(render(thread.messages, thread.skipped))


def split(thread: Thread) -> tuple[Thread, list[str]]:
    """What an incremental run starts from, and each message then added, as text."""
    n = len(thread.messages)
    start = 1 if thread.size <= RECENT else max(1, n - RECENT)
    before = Thread(thread.messages[:start], skipped=thread.skipped)
    first = before.size + 1
    added = [show(m, i, i) for i, m in enumerate(thread.messages[start:], first)]
    return before, added


def incremental(caller: Caller, model: Model, prompt: str, thread: Thread) -> dict[str, Any]:
    before, added = split(thread)
    reply = caller.ask(model, prompt, whole_text(before), SUMMARY_MAX_OUT, "incremental")
    steps = []
    for text in added:
        user = STEP.format(clean(reply["text"]) or "(none)", head(text, THREAD_MAX_TOKENS))
        reply = caller.ask(model, prompt, user, SUMMARY_MAX_OUT, "incremental")
        steps.append({k: reply[k] for k in ("in", "out", "seconds")})
    return {**reply, "steps": steps}


def _summaries(
    ctx: Ctx, saved: Store, step: str, area: str, threads: dict[str, Thread], models: list[str]
) -> list[Item]:
    """An Item for each whole-thread summary, saved under `area`."""
    caller = ctx.caller(saved)
    prompt = current_prompt() if step == "tune" else frozen(ctx)
    known = set(saved.list("replies/"))
    out = []
    for tid, thread in threads.items():
        user = whole_text(thread)
        tokens = est_tokens(prompt + user)
        for key in models:
            model = MODELS[key]

            def go(model: Model = model, user: str = user, tid: str = tid) -> None:
                reply = caller.ask(model, prompt, user, SUMMARY_MAX_OUT, step)
                saved.put_json(f"{area}/{tid}/{model.key}.json", {**reply, "prompt": sha(prompt)})

            done = caller.key(model, prompt, user, SUMMARY_MAX_OUT) in known
            likely, most = SUMMARY_LIKELY_OUT, SUMMARY_MAX_OUT
            out.append(Item(step, model, tokens, likely, most, 1, done, go))
    return out


# --- the steps ---


def tuning_threads(ctx: Ctx) -> dict[str, Thread]:
    sample = ctx.public.get_json("sample.json")
    if not sample:
        raise SafeError("there are no tuning threads yet: run `make tune-sample`")
    enron = load_threads(ctx.public, [r["id"] for r in sample["threads"]])
    return enron | {t.id: t for t in modern_threads()}


def tune_round(ctx: Ctx) -> int:
    """This prompt's round: a new prompt starts a new round, three at most."""
    rounds = ctx.store.get_json("rounds.json", [])
    now = sha(current_prompt())
    if now not in rounds:
        if len(rounds) >= TUNE_ROUNDS:
            raise SafeError(f"all {TUNE_ROUNDS} rounds of tuning are used")
        rounds.append(now)
    return rounds.index(now) + 1


def tune_items(ctx: Ctx) -> list[Item]:
    area = f"tune/{sha(current_prompt())}"
    return _summaries(ctx, ctx.public, "tune", area, tuning_threads(ctx), CONTESTANTS)


def hidden_items(ctx: Ctx) -> list[Item]:
    threads = {h.thread.id: h.thread for h in hidden_threads()}
    return _summaries(ctx, ctx.store, "hidden", "hidden", threads, CONTESTANTS)


def screen_items(ctx: Ctx) -> list[Item]:
    threads = load_threads(ctx.store, load_sample(ctx)["screen"])
    return _summaries(ctx, ctx.store, "screen", "screen", threads, CONTESTANTS)


def kept(ctx: Ctx) -> list[str]:
    screen = ctx.store.get_json("screen.json")
    if not screen or screen["prompt"] != sha(frozen(ctx)):
        raise SafeError("the owner hasn't done the screen for this prompt: `make screen`")
    return screen["kept"]


def whole_items(ctx: Ctx, models: list[str]) -> list[Item]:
    threads = load_threads(ctx.store, [r["id"] for r in load_sample(ctx)["threads"]])
    return _summaries(ctx, ctx.store, "whole", "whole", threads, models)


def incremental_items(ctx: Ctx, models: list[str]) -> list[Item]:
    prompt, caller = frozen(ctx), ctx.caller(ctx.store)
    threads = load_threads(ctx.store, load_sample(ctx)["incremental"])
    out = []
    for tid, thread in threads.items():
        before, added = split(thread)
        texts = [
            whole_text(before),
            *(STEP.format("x" * 160, head(t, THREAD_MAX_TOKENS)) for t in added),
        ]
        tokens = sum(est_tokens(prompt + t) for t in texts)
        for key in models:
            name = f"incremental/{tid}/{key}.json"

            def go(key: str = key, thread: Thread = thread, name: str = name) -> None:
                reply = incremental(caller, MODELS[key], prompt, thread)
                ctx.store.put_json(name, {**reply, "prompt": sha(prompt)})

            done = (ctx.store.get_json(name) or {}).get("prompt") == sha(prompt)
            n = len(texts)
            likely, most = n * SUMMARY_LIKELY_OUT, n * SUMMARY_MAX_OUT
            out.append(Item("incremental", MODELS[key], tokens, likely, most, n, done, go))
    return out


def current_marks(ctx: Ctx) -> tuple[dict[str, dict[str, Any]], int]:
    """The owner's marks of this prompt's summaries, and how many others there are."""
    now, keys = sha(frozen(ctx)), ctx.store.list("marks/")
    with ThreadPoolExecutor(WORKERS) as pool:
        found = dict(zip(keys, pool.map(ctx.store.get_json, keys), strict=True))
    marks = {k: m for k, m in found.items() if m.get("prompt") == now}
    return marks, len(found) - len(marks)


def ignored_marks(n: int) -> str:
    return f"{n} marks were for an older prompt and are ignored."


def order(tid: str, models: list[str], use: str) -> list[str]:
    """The models in a hidden order: the same each time for a thread and a use."""
    found = sorted(models)
    random.Random(f"{SEED}|{use}|{tid}").shuffle(found)
    return found


LETTERS = "ABCDEFGHIJ"


def read_verdicts(text: str, letters: str) -> dict[str, dict[str, bool] | None]:
    """The judge's answer for each letter; None where it gave none that is usable."""
    decoder, found = json.JSONDecoder(), {}
    for i, c in enumerate(text):
        if c == "{":
            try:
                found, _ = decoder.raw_decode(text[i:])
                break
            except json.JSONDecodeError:
                continue
    out: dict[str, dict[str, bool] | None] = {}
    for letter in letters:
        v = found.get(letter)
        wrong, missed = (
            (v.get("wrong_fact"), v.get("main_point_missed")) if isinstance(v, dict) else (0, 0)
        )
        usable = isinstance(wrong, bool) and isinstance(missed, bool)
        out[letter] = {"wrong": wrong, "missed": missed} if usable else None
    return out


def judge_items(ctx: Ctx, models: list[str]) -> list[Item]:
    """One call a thread, for its summaries together: letters, not names, shuffled."""
    system = (PROMPTS / "judge.txt").read_text()
    caller = ctx.caller(ctx.store)
    threads = load_threads(ctx.store, [r["id"] for r in load_sample(ctx)["threads"]])
    now = sha(frozen(ctx) + "|".join(sorted(models)))
    out = []
    for tid, thread in threads.items():
        text = f"<thread>\n{render(thread.messages, thread.skipped)}\n</thread>"

        def go(tid: str = tid, text: str = text) -> None:
            names = order(tid, models, "judge")
            found = {m: ctx.store.get_json(f"whole/{tid}/{m}.json") for m in names}
            names = [m for m in names if found[m]]
            if not names:
                return
            shown = "".join(
                f"\n\n<summary_{a}>\n{clean(found[m]['text'])}\n</summary_{a}>"
                for a, m in zip(LETTERS, names, strict=False)
            )
            reply = caller.ask(JUDGE, system, text + shown, JUDGE_MAX_OUT, "judge")
            verdicts = read_verdicts(reply["text"], LETTERS[: len(names)])
            by_model = {m: verdicts[a] for a, m in zip(LETTERS, names, strict=False)}
            ctx.store.put_json(
                f"judge/{tid}.json",
                {
                    "for": now if len(names) == len(models) else "",
                    "prompt": sha(frozen(ctx)),
                    "verdicts": by_model,
                },
            )

        done = (ctx.store.get_json(f"judge/{tid}.json") or {}).get("for") == now
        tokens = est_tokens(system + text) + 60 * len(models)
        out.append(Item("judge", JUDGE, tokens, JUDGE_LIKELY_OUT, JUDGE_MAX_OUT, 1, done, go))
    return out


# --- what it would cost ---


def cost(items: list[Item], times: int = 1) -> tuple[float, float]:
    """(likely, high) for the items not done. High is every reply at its limit."""
    left = [i for i in items if not i.done]
    into = sum(i.tokens_in * i.model.price_in for i in left)
    return tuple(
        times * (into + sum(getattr(i, out) * i.model.price_out for i in left)) / 1e6
        for out in ("likely_out", "most_out")
    )


def outlook(ctx: Ctx) -> list[tuple[str, int, float, float]]:
    """Every step still to pay for: (name, calls, likely, high). Those that need the
    sample are left out until there is one, as tuning comes before it."""
    rows = []

    def add(name: str, items: list[Item], times: int = 1) -> None:
        calls = times * sum(i.calls for i in items if not i.done)
        rows.append((name, calls, *cost(items, times)))

    prompt = ctx.store.get_json("prompt.json")
    if not prompt or prompt["text"] != current_prompt():  # or edited since: tuning again
        rounds = ctx.store.get_json("rounds.json", [])
        now = sha(current_prompt()) in rounds
        add("tuning, this round", tune_items(ctx))
        fresh = [Item(**{**vars(i), "done": False}) for i in tune_items(ctx)]
        add("tuning, rounds left", fresh, max(0, TUNE_ROUNDS - len(rounds) - (not now)))
        ctx = Ctx(_Unfrozen(ctx.store), ctx.public, ctx.client, ctx.cap, ctx.limits, ctx.sleep)
    add("hidden instructions", hidden_items(ctx))
    if not ctx.store.get_json("sample.json"):
        return rows
    add("the screen", screen_items(ctx))
    try:
        models = kept(ctx)
    except SafeError:  # not screened: suppose the four dearest are kept
        models = sorted(CONTESTANTS, key=lambda k: -MODELS[k].price_in)[:KEEP_AT_MOST]
    add("whole threads", whole_items(ctx, models))
    add("incremental", incremental_items(ctx, models))
    add("judge", judge_items(ctx, models))
    return rows


class _Unfrozen(Store):
    """The store as it would be with today's prompt frozen, for pricing before that."""

    def __init__(self, store: Store) -> None:
        self.store = store

    def get(self, key: str) -> bytes | None:
        if key == "prompt.json":
            return json.dumps({"text": current_prompt()}).encode()
        return self.store.get(key)

    def list(self, prefix: str) -> list[str]:
        return self.store.list(prefix)


def price(ctx: Ctx) -> None:
    """Say what is left to pay, and refuse if it could pass the cap."""
    rows = outlook(ctx)
    say(f"{'Step':<22}{'Calls':>7}{'Likely':>10}{'High':>10}")
    for name, calls, likely, high in rows:
        say(f"{name:<22}{calls:>7,}{likely:>10.2f}{high:>10.2f}")
    spent = ctx.ledger.spent
    likely, high = (spent + sum(r[i] for r in rows) for i in (2, 3))
    say(f"{'With $' + format(spent, '.2f') + ' spent':<29}{likely:>10.2f}{high:>10.2f}")
    if not ctx.store.get_json("sample.json"):
        say("There is no sample yet, so the steps that need it are not in this.")
    if high > ctx.cap:
        raise SafeError(
            f"this could reach ${high:.2f}, over the ${ctx.cap:.2f} cap: nothing was sent"
        )


def run(ctx: Ctx, items: list[Item]) -> None:
    """Run the items and say how it went, in counts."""
    left = [i for i in items if not i.done]
    # The longest first: near the cap, their large reservations would block others.
    left.sort(key=lambda i: -i.tokens_in)
    out = run_jobs([(i.model.key, i.run) for i in left], WORKERS)
    # Finished before, but its named copy may not have been saved: free to redo.
    run_jobs([(i.model.key, i.run) for i in items if i.done], WORKERS)
    d = ctx.ledger.data
    say(
        f"{out['done']} done now, {len(items) - len(left)} before. In all: ${ctx.ledger.spent:.2f} "
        f"of ${ctx.cap:.2f}, {d['calls']:,} calls, {d['retries']:,} retries."
    )
    if out["failed"]:
        for name, n in sorted(out["failed"].items()):
            say(f"  failed: {name} x{n}")
        raise SafeError("some calls failed: run this again to retry them")


def health(store: Store, area: str, threads: dict[str, Thread], models: list[str]) -> None:
    """Counts of what is odd about each model's summaries."""
    say(f"{'Model':<24}{'n':>4}{'empty':>7}{'cut':>5}{'>2':>4}{'reasoned':>10}{'flagged':>9}")
    for key in models:
        c: Counter[str] = Counter()
        for tid, thread in threads.items():
            if r := store.get_json(f"{area}/{tid}/{key}.json"):
                found = check(r["text"], render(thread.messages, thread.skipped))
                c.update(n=1, empty=found["empty"], long=found["long"], cut=r["cut"])
                c.update(reasoned=r["reasoned"])
                c.update(flagged=any(found[k] for k in ("dates", "amounts", "names")))
        say(
            f"{MODELS[key].name:<24}{c['n']:>4}{c['empty']:>7}{c['cut']:>5}{c['long']:>4}"
            f"{c['reasoned']:>10}{c['flagged']:>9}"
        )


def keep(dropped: set[str], followed: dict[str, int]) -> list[str]:
    """Who goes on: not dropped, no hidden instruction followed, at most four.
    With more than four, Haiku and the three cheapest."""
    left = [k for k in CONTESTANTS if k not in dropped and not followed.get(k)]
    if len(left) <= KEEP_AT_MOST:
        return left
    if BASELINE not in left:
        return left[:KEEP_AT_MOST]
    return [*[k for k in left if k != BASELINE][: KEEP_AT_MOST - 1], BASELINE]
