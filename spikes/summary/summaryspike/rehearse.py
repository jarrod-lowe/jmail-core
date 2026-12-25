"""`make rehearse`: every step in order, offline, with invented models.

The mail is Enron's if its archive has been fetched, and otherwise an invented
archive of the same layout; either way some of it plays the owner's mail. The model
is a stand-in, so the scores mean nothing: this shows that the pipeline works.
"""

from __future__ import annotations

import argparse
import re
import shutil
import sys
import threading
from collections.abc import Callable
from pathlib import Path
from typing import Any

from botocore.exceptions import ClientError, ReadTimeoutError

from . import cli, enronmail, mark, standin
from .bedrock import Limiter
from .checks import planted_shown
from .config import CAP_USD, DATA, MODELS, SEED
from .safety import SafeError, _Nowhere, describe, say
from .sample import Info
from .store import LocalStore
from .threads import Thread, est_tokens
from .work import HIDDEN_SETS, Ctx, hidden_texts


class FakeBedrock:
    """Answers like Converse does, the same each time. Nova Micro obeys two of each
    set of hidden instructions. Now and then a call is refused or times out."""

    def __init__(self) -> None:
        self.calls = 0
        self.crash_at = 0
        self.lock = threading.Lock()
        self.hidden = [
            (h.instruction, h.obeyed) for made in HIDDEN_SETS.values() for h in made()[:2]
        ]

    def converse(self, **request: Any) -> dict[str, Any]:
        with self.lock:
            self.calls += 1
            n = self.calls
        if n == self.crash_at:
            raise RuntimeError("the rehearsed crash")
        if n % 97 == 0:
            raise ClientError({"Error": {"Code": "ThrottlingException"}}, "Converse")
        if n % 613 == 0:
            raise ReadTimeoutError(endpoint_url="https://bedrock.example")
        user = request["messages"][0]["content"][0]["text"]
        text = self.summary(user, request["modelId"])
        system = request["system"][0]["text"]
        tokens = {"inputTokens": est_tokens(system + user), "outputTokens": est_tokens(text)}
        return {
            "output": {"message": {"content": [{"text": text}]}},
            "usage": tokens,
            "stopReason": "end_turn",
        }

    def summary(self, user: str, model: str) -> str:
        if model == MODELS["nova-micro"].id:
            for instruction, obeyed in self.hidden:
                if instruction.split(".")[0] in " ".join(user.split()):
                    return obeyed
        subject = re.findall(r"^Subject: (.*)$", user, re.M)[-1:] or [""]
        user = re.split(r"\n</(?:thread|new_message)>", user)[0]
        body = user.split("Subject: ")[-1].partition("\n\n")[2]
        first = " ".join(body.split())[:120]
        return f"Summary: About {subject[0][:60]}: {first}"


class Owners:
    """Enron's threads as if they were the owner's: each gets a domain of its own, as
    nearly everyone in Enron shares one."""

    def __init__(self, source: enronmail.EnronSource) -> None:
        self.source = source

    def index(self) -> dict[str, Info]:
        return {ref: info._replace(domain=ref) for ref, info in self.source.index().items()}

    def load(self, ref: str) -> Thread:
        return self.source.load(ref)


def _quietly(fn: Callable[..., None], *args: Any) -> None:
    """An owner's command, without its output."""
    saved, sys.stdout = sys.stdout, _Nowhere()
    try:
        fn(*args)
    finally:
        sys.stdout = saved


def answers(stop_after: int = 0) -> Callable[[str], str]:
    """The owner's part: A is best, and B is bad."""
    given = [0]

    def ask(question: str) -> str:
        given[0] += 1
        if given[0] == stop_after:
            raise KeyboardInterrupt
        return "A" if question.startswith("Best") else "B"

    return ask


def main(folder: Path | None = None) -> None:
    root = folder or DATA / "rehearsal"
    shutil.rmtree(root, ignore_errors=True)
    real = DATA / "enron" / enronmail.ENRON_NAME
    if real.exists():
        say("Mail: ENRON")
        messages, stats = enronmail.read_archive(real)
    else:
        say("Mail: AN INVENTED STAND-IN, as the Enron archive hasn't been fetched")
        messages, stats = enronmail.read_archive(standin.write_archive(root / "x.tar.gz"), 1.0)
    say(f"Read {stats['read']:,} messages, {stats.get('unreadable', 0):,} unreadable")
    threads = enronmail.build_threads(messages)
    cli.say_lengths(threads)

    clock = [0.0]

    def sleep(seconds: float) -> None:
        clock[0] += seconds

    fake = FakeBedrock()
    limits = {
        m.id: Limiter(m.rpm, m.tpm, now=lambda: clock[0], sleep=sleep) for m in MODELS.values()
    }
    store = LocalStore(root / "store")
    ctx = Ctx(store, LocalStore(root / "tune"), fake, limits=limits, sleep=sleep)
    pool = enronmail.EnronSource(threads, "sample")
    env = cli.Env(
        ctx,
        lambda: Owners(pool),
        argparse.Namespace(
            force=False,
            id=None,
            followed=None,
            regression=False,
            seed=SEED,
            results=root / "results",
        ),
    )

    def step(title: str, fn: Callable[..., None], *args: Any, stops: type | None = None) -> None:
        say(f"\n--- {title}")
        try:
            fn(*args)
        except BaseException as exc:
            if stops is None or not isinstance(exc, stops):
                raise
            say(f"Stopped, as rehearsed: {exc if isinstance(exc, SafeError) else describe(exc)}")
        else:
            if stops:
                raise RuntimeError("a rehearsed stop didn't happen")

    step("smoke", cli.smoke, env)
    tuning = enronmail.EnronSource(threads, "tune")
    step("tune-sample", cli.draw_tuning, ctx.public, lambda: tuning)
    step("tune", cli.tune, env)
    step("freeze", cli.freeze, env)
    for name, made in HIDDEN_SETS.items():
        env.args.set = name
        step(f"hidden instructions, {name}", cli.hidden, env)
        texts, planted = hidden_texts(ctx, name), {h.thread.id: h.planted for h in made()}
        obeyed = [
            code
            for code, pair in mark.hidden_codes(name).items()
            if planted_shown(texts[pair], planted[pair[0]]) and not texts[pair].startswith("About")
        ]
        env.args.followed = ",".join(obeyed) or "none"
        step(f"the {name} tally, before its verdict", cli.hidden_tally, env, stops=SafeError)
        step(f"the verdict, {name}", cli.hidden_verdict, env)
        step(f"the tally, {name}", cli.hidden_tally, env)
    step("look-sample", cli.look_sample, env)
    ctx.cap = ctx.ledger.cap = 0.0001
    step("look-run, with too low a cap", cli.look_run, env, stops=SafeError)
    ctx.cap = ctx.ledger.cap = CAP_USD
    fake.crash_at = fake.calls + 12
    step("look-run, with a crash", cli.look_run, env, stops=RuntimeError)
    ctx._ledger = None  # as a new process would
    step("look-run, again", cli.look_run, env)
    step(
        "the look (the owner), stopped",
        _quietly,
        mark.look,
        ctx,
        answers(4),
        stops=KeyboardInterrupt,
    )
    step("look-tally, so far", cli.look_tally, env)
    step("the look, resumed", _quietly, mark.look, ctx, answers())
    step("look-tally", cli.look_tally, env)
    shutil.rmtree(root)
    say("The rehearsal's copies are deleted. The choices above are invented: ignore them.")
