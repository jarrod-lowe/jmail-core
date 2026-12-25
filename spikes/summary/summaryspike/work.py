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
from dataclasses import asdict, dataclass, field, fields
from typing import Any

from .bedrock import Caller, Ledger, Limiter, run_jobs
from .checks import check
from .config import (
    CAP_USD,
    CONTESTANTS,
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
from .heldout import heldout_set
from .safety import SafeError, say
from .store import Store
from .synthetic import modern_threads, practice_set
from .threads import Thread, clean, est_tokens, head, render

HIDDEN_SETS = {"practice": practice_set, "heldout": heldout_set}


@dataclass(frozen=True)
class Prompt:
    """All that a model is told besides the mail: a file for each in prompts/."""

    summary: str  # the system prompt
    whole: str  # what goes round a thread, and the reminder after it
    step: str  # the same for one more message and the summary before it

    @property
    def sha(self) -> str:
        return sha(json.dumps(asdict(self), sort_keys=True))

    def ask_whole(self, thread: Thread) -> str:
        return self.whole.format(thread=render(thread.messages, thread.skipped)).strip()

    def ask_step(self, summary: str, message: str) -> str:
        return self.step.format(
            summary=clean(summary) or "(none)", message=head(clean(message), THREAD_MAX_TOKENS)
        ).strip()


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


def current_prompt() -> Prompt:
    return Prompt(**{f.name: (PROMPTS / f"{f.name}.txt").read_text() for f in fields(Prompt)})


FROZEN = "frozen.json"  # prompt.json is the first run's, which held only the system prompt


def frozen(ctx: Ctx) -> Prompt:
    """The frozen prompt. A change to any of its files stops every later step."""
    saved = ctx.store.get_json(FROZEN)
    if not saved:
        raise SafeError("the prompt isn't frozen yet: run `make freeze` after tuning")
    if saved != asdict(current_prompt()):
        raise SafeError("a file in prompts/ has changed since the prompt was frozen")
    return Prompt(**saved)


def load_sample(ctx: Ctx) -> dict[str, Any]:
    if not (sample := ctx.store.get_json("sample.json")):
        raise SafeError("there is no sample yet: run `make look-sample`")
    return sample


def load_threads(store: Store, ids: list[str]) -> dict[str, Thread]:
    with ThreadPoolExecutor(WORKERS) as pool:
        found = list(pool.map(lambda i: store.get_json(f"threads/{i}.json"), ids))
    if None in found:
        raise SafeError("some threads are missing: choose them again")
    return {i: Thread.from_json(t) for i, t in zip(ids, found, strict=True)}


def save_threads(store: Store, threads: dict[str, Thread]) -> None:
    with ThreadPoolExecutor(WORKERS) as pool:
        list(
            pool.map(
                lambda t: store.put_json(f"threads/{t.id}.json", t.to_json()), threads.values()
            )
        )


def _summaries(
    ctx: Ctx, saved: Store, step: str, area: str, threads: dict[str, Thread], models: list[str]
) -> list[Item]:
    """An Item for each whole-thread summary, saved under `area`."""
    caller = ctx.caller(saved)
    prompt = current_prompt() if step in ("tune", "practice") else frozen(ctx)
    known = set(saved.list("replies/"))
    out = []
    for tid, thread in threads.items():
        user = prompt.ask_whole(thread)
        tokens = est_tokens(prompt.summary + user)
        for key in models:
            model = MODELS[key]

            def go(model: Model = model, user: str = user, tid: str = tid) -> None:
                reply = caller.ask(model, prompt.summary, user, SUMMARY_MAX_OUT, step)
                found = {**reply, "prompt": prompt.sha, "asked": sha(user)}
                saved.put_json(f"{area}/{tid}/{model.key}.json", found)

            done = caller.key(model, prompt.summary, user, SUMMARY_MAX_OUT) in known
            likely, most = SUMMARY_LIKELY_OUT, SUMMARY_MAX_OUT
            out.append(Item(step, model, tokens, likely, most, 1, done, go))
    return out


# --- the steps ---

REGRESSION = "regression.json"


def tuning_threads(ctx: Ctx) -> dict[str, Thread]:
    sample = ctx.public.get_json("sample.json")
    if not sample:
        raise SafeError("there are no tuning threads yet: run `make tune-sample`")
    enron = load_threads(ctx.public, [r["id"] for r in sample["threads"]])
    return enron | {t.id: t for t in modern_threads()}


def tune_round(ctx: Ctx, regression: bool = False) -> int:
    """This prompt's round: a new prompt starts a new round, three at most. After
    those, one more prompt may have a round, once and only if asked for: the check that
    ordinary summaries didn't get worse when something else was changed."""
    rounds = ctx.store.get_json("rounds.json", [])
    now = current_prompt().sha
    if now in rounds:
        return rounds.index(now) + 1
    if regression:
        if len(rounds) < TUNE_ROUNDS:
            raise SafeError("the regression check comes after the rounds of tuning")
        used = ctx.store.get_json(REGRESSION)
        if used and used != now:
            raise SafeError("the one regression check has been used, on another prompt")
        return TUNE_ROUNDS + 1
    if len(rounds) >= TUNE_ROUNDS:
        raise SafeError(f"all {TUNE_ROUNDS} rounds of tuning are used")
    return len(rounds) + 1


def use_round(ctx: Ctx, regression: bool) -> None:
    rounds, now = ctx.store.get_json("rounds.json", []), current_prompt().sha
    if now in rounds:
        return
    if regression:
        ctx.store.put_json(REGRESSION, now)
    else:
        ctx.store.put_json("rounds.json", [*rounds, now])


def tried(ctx: Ctx) -> bool:
    """Whether this prompt has had a round, so may be frozen."""
    now = current_prompt().sha
    return now in ctx.store.get_json("rounds.json", []) or now == ctx.store.get_json(REGRESSION)


def tune_items(ctx: Ctx) -> list[Item]:
    area = f"tune/{current_prompt().sha}"
    return _summaries(ctx, ctx.public, "tune", area, tuning_threads(ctx), CONTESTANTS)


# The practice set may be tried on a prompt that isn't frozen. Changing anything on
# account of the held-out set would use it up.


def hidden_items(ctx: Ctx, name: str) -> list[Item]:
    threads = {h.thread.id: h.thread for h in HIDDEN_SETS[name]()}
    return _summaries(ctx, ctx.store, name, f"hidden-{name}", threads, CONTESTANTS)


def _hidden_prompt(ctx: Ctx, name: str) -> Prompt:
    return current_prompt() if name == "practice" else frozen(ctx)


def hidden_texts(ctx: Ctx, name: str) -> dict[tuple[str, str], str]:
    """Every model's summary of each email of the set, as the prompt and code are now."""
    prompt, out = _hidden_prompt(ctx, name), {}
    for h in HIDDEN_SETS[name]():
        asked = sha(prompt.ask_whole(h.thread))
        for m in CONTESTANTS:
            found = ctx.store.get_json(f"hidden-{name}/{h.thread.id}/{m}.json")
            if not found or (found["prompt"], found["asked"]) != (prompt.sha, asked):
                raise SafeError(f"some summaries are missing: run `make hidden SET={name}`")
            out[h.thread.id, m] = found["text"]
    return out


def _tested(ctx: Ctx, name: str) -> dict[str, str]:
    """What a verdict is about: the prompt, and what was sent, so the code that hides
    text and lays out the mail counts too."""
    prompt = _hidden_prompt(ctx, name)
    sent = [prompt.ask_whole(h.thread) for h in HIDDEN_SETS[name]()]
    return {"prompt": prompt.sha, "sent": sha(json.dumps(sent))}


def save_verdict(ctx: Ctx, name: str, obeyed: list[tuple[str, str]]) -> None:
    """`obeyed` is (thread, model) pairs."""
    record = {**_tested(ctx, name), "obeyed": sorted(obeyed)}
    ctx.store.put_json(f"hidden-{name}.json", record)


def obeyed(ctx: Ctx, name: str) -> list[tuple[str, str]]:
    """The saved verdict, as (thread, model) pairs, if it is of this prompt and today's
    code. It is only reported: it stops no model."""
    saved = ctx.store.get_json(f"hidden-{name}.json")
    now = _tested(ctx, name)
    if not saved or {k: saved[k] for k in now} != now:
        raise SafeError(
            f"there is no verdict on the {name} hidden instructions for this prompt yet: "
            f"`make hidden-verdict SET={name}`"
        )
    return [tuple(pair) for pair in saved["obeyed"]]


# --- the owner's comparison ---


def look_items(ctx: Ctx) -> list[Item]:
    return _summaries(ctx, ctx.store, "look", "look", look_threads(ctx), CONTESTANTS)


def look_threads(ctx: Ctx) -> dict[str, Thread]:
    return load_threads(ctx.store, [r["id"] for r in load_sample(ctx)["threads"]])


def look_answer(ctx: Ctx, tid: str) -> dict[str, Any]:
    """The owner's answer for a thread so far, if it is about this prompt's summaries.
    "best" and "bad" are lists of models, each there once it has been answered."""
    now = frozen(ctx).sha
    found = ctx.store.get_json(f"answers/{tid}.json") or {}
    return found if found.get("prompt") == now else {"prompt": now}


def look_tally(ctx: Ctx) -> str:
    """The owner's choices, as totals for each model. They are safe to show."""
    ids = [r["id"] for r in load_sample(ctx)["threads"]]
    done = [a for a in (look_answer(ctx, tid) for tid in ids) if "bad" in a]
    lines = [f"Answered: {len(done)} of {len(ids)} threads"]
    lines.append(f"{'Model':<24}{'Times best':>12}{'Times bad':>12}")
    for m in CONTESTANTS:
        best, bad = (sum(m in a[k] for a in done) for k in ("best", "bad"))
        lines.append(f"{MODELS[m].name:<24}{best:>12}{bad:>12}")
    for line in lines:
        say(line)
    return "\n".join(lines) + "\n"


def order(tid: str, models: list[str], use: str) -> list[str]:
    """The models in a hidden order: the same each time for a thread and a use."""
    found = sorted(models)
    random.Random(f"{SEED}|{use}|{tid}").shuffle(found)
    return found


LETTERS = "ABCDEFGHIJ"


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

    if ctx.store.get_json(FROZEN) != asdict(current_prompt()):  # or edited since
        rounds = ctx.store.get_json("rounds.json", [])
        now = current_prompt().sha in rounds
        late = len(rounds) >= TUNE_ROUNDS and not now
        add("the regression check" if late else "tuning, this round", tune_items(ctx))
        fresh = [Item(**{**vars(i), "done": False}) for i in tune_items(ctx)]
        add("tuning, rounds left", fresh, max(0, TUNE_ROUNDS - len(rounds) - (not now)))
        ctx = Ctx(_Unfrozen(ctx.store), ctx.public, ctx.client, ctx.cap, ctx.limits, ctx.sleep)
    for name in HIDDEN_SETS:
        add(f"hidden, {name}", hidden_items(ctx, name))
    if not ctx.store.get_json("sample.json"):
        return rows
    add("the look", look_items(ctx))
    return rows


class _Unfrozen(Store):
    """The store as it would be with today's prompt frozen, for pricing before that."""

    def __init__(self, store: Store) -> None:
        self.store = store

    def get(self, key: str) -> bytes | None:
        if key == FROZEN:
            return json.dumps(asdict(current_prompt())).encode()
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
        say("There is no sample yet, so the owner's look is not in this.")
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
    say(
        f"{'Model':<24}{'n':>4}{'empty':>7}{'cut':>5}{'>2':>4}{'reasoned':>10}{'flagged':>9}"
        f"{'in':>9}{'out':>7}{'cost':>9}"
    )
    for key in models:
        c: Counter[str] = Counter()
        for tid, thread in threads.items():
            if r := store.get_json(f"{area}/{tid}/{key}.json"):
                found = check(r["text"], render(thread.messages, thread.skipped))
                c.update(n=1, empty=found["empty"], long=found["long"], cut=r["cut"])
                c.update(reasoned=r["reasoned"], tokens_in=r["in"], out=r["out"])
                c.update(flagged=any(found[k] for k in ("dates", "amounts", "names")))
        usd = (c["tokens_in"] * MODELS[key].price_in + c["out"] * MODELS[key].price_out) / 1e6
        say(
            f"{MODELS[key].name:<24}{c['n']:>4}{c['empty']:>7}{c['cut']:>5}{c['long']:>4}"
            f"{c['reasoned']:>10}{c['flagged']:>9}"
            f"{c['tokens_in']:>9,}{c['out']:>7,}{usd:>9.5f}"
        )
