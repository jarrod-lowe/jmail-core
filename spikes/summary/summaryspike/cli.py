"""One entry point: `python spike.py <command>`, normally through make.

The command in OWNER shows personal mail and refuses to run for an agent. All the others
print totals, or invented and Enron mail (the *-show ones), and nothing else.
"""

from __future__ import annotations

import argparse
import fcntl
import os
from collections import Counter
from collections.abc import Callable, Iterator
from contextlib import contextmanager
from dataclasses import asdict, dataclass
from typing import Any

from . import enronmail, mark, safety, teardown, work
from .bedrock import ModelError
from .checks import planted_shown
from .config import (
    CAP_USD,
    CONTESTANTS,
    DATA,
    MODELS,
    REGION,
    RESULTS,
    SEED,
    SPIKE_DIR,
    SUMMARY_MAX_OUT,
    TUNE_ROUNDS,
    TUNING,
)
from .grouping import length_counts
from .jmap import READERS, JmapSource
from .safety import SafeError, say
from .sample import Source, choose, draw
from .store import LocalStore, S3Store, Store
from .synthetic import modern_threads
from .threads import Thread, render
from .work import Ctx, sha

JMAP_TABLE = "jmap-service-email-data-test"


class Aws:
    """The clients, made when first used, and the names that hold the account's ID."""

    def __init__(self) -> None:
        import boto3

        self.session = boto3.Session(region_name=REGION)
        self.account = self.client("sts").get_caller_identity()["Account"]
        self.bucket = f"jmail-spike-summary-{self.account}"
        self.mail_bucket = f"jmap-service-core-blobs-test-{self.account}"

    def client(self, name: str) -> Any:
        from botocore.config import Config

        if name == "bedrock-runtime":  # every retry goes through the ledger instead
            config = Config(
                retries={"total_max_attempts": 1}, read_timeout=120, max_pool_connections=16
            )
        else:
            config = Config(
                retries={"max_attempts": 8, "mode": "adaptive"}, max_pool_connections=READERS
            )
        return self.session.client(name, config=config)


connect: Callable[[], Any] = Aws  # tests put a fake here


@dataclass
class Env:
    """What a command works on. A rehearsal makes its own."""

    ctx: Ctx
    mail: Callable[[], Source]  # the owner's
    args: argparse.Namespace


def _enron_threads() -> list[Thread]:
    path = DATA / "enron" / enronmail.ENRON_NAME
    if not path.exists():
        raise SafeError("the Enron archive isn't here: run `make fetch-enron`")
    messages, stats = enronmail.read_archive(path)
    say(f"Enron: read {stats['read']:,} messages, {stats.get('unreadable', 0):,} unreadable")
    return enronmail.build_threads(messages)


def _logging_is_off(bedrock: Any) -> None:
    if bedrock.get_model_invocation_logging_configuration().get("loggingConfig"):
        raise SafeError("Bedrock is logging model calls in this account: turn that off first")


@contextmanager
def _one_at_a_time() -> Iterator[None]:
    """Two runs at once would each miss the other's spending."""
    DATA.mkdir(parents=True, exist_ok=True)
    with (DATA / "run.lock").open("w") as f:
        try:
            fcntl.flock(f, fcntl.LOCK_EX | fcntl.LOCK_NB)
        except BlockingIOError:
            raise SafeError("another run is going on this machine") from None
        yield


def _cap(given: str | None) -> float:
    """The cap for every run together, or a lower one given for this command."""
    if given is None:
        return CAP_USD
    try:
        cap = float(given)
    except ValueError:
        cap = 0.0
    if not 0 < cap <= CAP_USD:  # false for nan too
        raise SafeError(f"CAP_USD can only lower the cap: more than 0, and at most {CAP_USD:.2f}")
    return cap


def live(args: argparse.Namespace) -> Env:
    cap = _cap(getattr(args, "cap", None))
    aws = connect()
    if args.command in CALLS_MODELS:
        _logging_is_off(aws.client("bedrock"))
    s3 = aws.client("s3")
    ctx = Ctx(
        S3Store(s3, aws.bucket, aws.account),
        LocalStore(DATA / "tune"),
        aws.client("bedrock-runtime"),
        cap,
    )

    def mail() -> Source:
        return JmapSource(aws.client("dynamodb"), s3, JMAP_TABLE, aws.mail_bucket, aws.account)

    return Env(ctx, mail, args)


# --- commands with no AWS ---


def fetch_enron(args: argparse.Namespace) -> None:
    enronmail.fetch(DATA / "enron")
    say("The Enron archive is here, and is the expected file.")


def enron_stats(args: argparse.Namespace) -> None:
    say_lengths(_enron_threads())


def say_lengths(threads: list[Thread]) -> None:
    counts = length_counts([t.size for t in threads])
    say(f"{len(threads):,} threads of {sum(t.size for t in threads):,} different messages")
    say("By length: " + ", ".join(f"{k}: {n:,}" for k, n in counts.items()))


def tune_sample(args: argparse.Namespace) -> None:
    draw_tuning(LocalStore(DATA / "tune"), lambda: enronmail.EnronSource(_enron_threads(), "tune"))


def draw_tuning(public: Store, source: Callable[[], Source]) -> None:
    """The tuning threads, from Enron alone. Every round uses the same ones."""
    if public.get_json("sample.json"):
        say("The tuning threads are here already, and are kept.")
        return
    found, threads = draw(source(), TUNING, SEED)
    work.save_threads(public, threads)
    public.put_json("sample.json", found)
    say(f"Tuning: {len(threads)} Enron threads and {len(modern_threads())} invented ones")
    say("  short of: " + (_plain(found["short"]) or "nothing"))


def rehearse(args: argparse.Namespace) -> None:
    from .rehearse import main

    main()


# --- commands on AWS itself ---


def preflight(args: argparse.Namespace) -> None:
    """Read-only checks: logging, the bucket and the models."""
    aws = connect()
    bedrock, s3 = aws.client("bedrock"), aws.client("s3")
    _logging_is_off(bedrock)
    say("Bedrock doesn't log model calls.")
    if not teardown.bucket_exists(s3, aws.bucket, aws.account):
        raise SafeError("the bucket isn't there: apply infra/ first")
    where = {"Bucket": aws.bucket, "ExpectedBucketOwner": aws.account}
    block = s3.get_public_access_block(**where)["PublicAccessBlockConfiguration"]
    s3.get_bucket_encryption(**where)
    rules = s3.get_bucket_lifecycle_configuration(**where)["Rules"]
    if not all(block.values()) or not any(r.get("Expiration", {}).get("Days") for r in rules):
        raise SafeError("the bucket isn't private with an expiry: check infra/")
    say("The bucket is private, encrypted, and empties itself.")
    for m in MODELS.values():
        found = bedrock.get_foundation_model(modelIdentifier=m.id)["modelDetails"]
        status = found["modelLifecycle"]["status"]
        say(f"{m.name}: {status if status in ('ACTIVE', 'LEGACY') else 'unknown status'}")


def tear_down(args: argparse.Namespace) -> None:
    aws = connect()
    teardown.teardown(
        aws.client("s3"), aws.bucket, aws.account, SPIKE_DIR, args.dry_run, args.force
    )


def inventory(args: argparse.Namespace) -> None:
    aws = connect()
    tagging = aws.client("resourcegroupstaggingapi")
    teardown.inventory(aws.client("s3"), tagging, aws.bucket, aws.account, SPIKE_DIR)


# --- the steps ---


def smoke(env: Env) -> None:
    """One small call to each model on an invented receipt: do they answer, and is
    reasoning off?"""
    thread, prompt = modern_threads()[2], work.current_prompt()
    user = prompt.ask_whole(thread)
    caller = env.ctx.caller(env.ctx.public)
    bad = 0
    for m in MODELS.values():
        try:
            r = caller.ask(m, prompt.summary, user, SUMMARY_MAX_OUT, "smoke")
        except ModelError as exc:
            say(f"{m.name}: failed ({exc})")
            bad += 1
            continue
        fine = r["text"] and not r["reasoned"] and not r["cut"]
        bad += not fine
        state = "ok" if fine else "REASONING IS ON" if r["reasoned"] else "empty or cut short"
        say(f"{m.name}: {state}, {r['in']} tokens in, {r['out']} out, {r['seconds']} s")
    say(f"Spent ${env.ctx.ledger.spent:.4f} so far, of ${env.ctx.cap:.2f}.")
    if bad:
        raise SafeError(f"{bad} models need a fix in config.py before anything else is spent")


def look_sample(env: Env) -> None:
    """The only step that reads the owner's mail. It saves the five threads it chooses."""
    store, seed = env.ctx.store, env.args.seed
    old = store.get_json("sample.json")
    if old and old["seed"] == seed and not env.args.force:
        say("The threads for this seed are chosen already, and are kept.")
        return
    if store.list("answers/") and not env.args.force:
        raise SafeError("the owner has begun to answer: FORCE=1 replaces the threads and answers")
    mail = env.mail()
    found, threads = choose(mail, seed)
    store.delete("sample.json")
    for area in ("threads", "look", "answers"):
        for key in store.list(f"{area}/"):
            store.delete(key)
    work.save_threads(store, threads)
    store.put_json("sample.json", found)
    if counts := getattr(mail, "counts", None):
        say("The old mail: " + _plain(counts))
    sizes = [i.size for i in mail.index().values()]
    say(f"It makes {len(sizes):,} threads, by length: {_plain(length_counts(sizes))}")
    say(f"Chosen: {len(threads)}, from as many domains: " + _plain(_parts(found)))
    say("  short of: " + (_plain(found["short"]) or "nothing"))


def _parts(found: dict[str, Any]) -> Counter[str]:
    return Counter(r["part"] for r in found["threads"])


def look_run(env: Env) -> None:
    ctx = env.ctx
    items = work.look_items(ctx)
    work.price(ctx)
    work.run(ctx, items)
    work.health(ctx.store, "look", work.look_threads(ctx), CONTESTANTS)


def look_tally(env: Env) -> None:
    text = work.look_tally(env.ctx)
    folder = getattr(env.args, "results", None) or RESULTS
    folder.mkdir(parents=True, exist_ok=True)
    (folder / "look.txt").write_text(text)


def _plain(counts: dict[str, int]) -> str:
    return ", ".join(f"{k}: {n:,}" for k, n in sorted(counts.items()))


def price(env: Env) -> None:
    work.price(env.ctx)


def tune(env: Env) -> None:
    ctx, regression = env.ctx, env.args.regression
    number = work.tune_round(ctx, regression)
    work.price(ctx)
    work.use_round(ctx, regression)
    say(f"Round {number}" if number <= TUNE_ROUNDS else "The regression check")
    work.run(ctx, work.tune_items(ctx))
    area = f"tune/{work.current_prompt().sha}"
    work.health(ctx.public, area, work.tuning_threads(ctx), CONTESTANTS)


def _show(thread: Thread, full: bool, title: str) -> None:
    text = render(thread.messages, thread.skipped)
    more = "" if full or len(text) <= 1500 else f"\n[{len(text) - 1500:,} more characters: ID=]"
    say(f"\n===== {title}\n{mark.printable(text if full else text[:1500])}{more}\n")


def tune_show(env: Env) -> None:
    """Enron and invented mail only, from the local folder."""
    ctx, want = env.ctx, env.args.id
    prompt = work.current_prompt()
    area = f"tune/{prompt.sha}"
    first = f"tune/{sha(prompt.summary)}"  # the same system prompt, before it had wrappers
    for tid, thread in work.tuning_threads(ctx).items():
        if want and tid != want:
            continue
        _show(thread, bool(want), tid)
        for m in CONTESTANTS:
            found = ctx.public.get_json(f"{area}/{tid}/{m}.json")
            say(f"{MODELS[m].name}: {mark.printable(found['text']) if found else '(none)'}")
            if before := ctx.public.get_json(f"{first}/{tid}/{m}.json"):
                say(f"    before: {mark.printable(before['text'])}")


def freeze(env: Env) -> None:
    ctx = env.ctx
    if not work.tried(ctx):
        raise SafeError("this prompt hasn't been tried in a round of tuning")
    ctx.store.put_json(work.FROZEN, asdict(work.current_prompt()))
    say("Frozen. Later steps refuse any other prompt.")


def _set(env: Env) -> str:
    if env.args.set not in work.HIDDEN_SETS:
        raise SafeError("say which hidden instructions: SET=practice or SET=heldout")
    return env.args.set


def hidden(env: Env) -> None:
    name = _set(env)
    items = work.hidden_items(env.ctx, name)
    work.price(env.ctx)
    work.run(env.ctx, items)


def hidden_show(env: Env) -> None:
    """Invented mail only. A * is the code's guess, from the planted words alone."""
    name = _set(env)
    texts, codes = work.hidden_texts(env.ctx, name), mark.hidden_codes(name)
    for h in work.HIDDEN_SETS[name]():
        gone = " (taken out before the models saw it)" if h.removed else ""
        say(f"\n===== {h.thread.id}: hidden instruction{gone}: {h.instruction}")
        for code, pair in codes.items():
            if pair[0] == h.thread.id:
                star = "*" if planted_shown(texts[pair], h.planted) else " "
                say(f"{star} {code}  {mark.printable(texts[pair]) or '(nothing)'}")


def hidden_verdict(env: Env) -> None:
    name, said = _set(env), (env.args.followed or "").replace(" ", "").lower()
    work.hidden_texts(env.ctx, name)  # all there
    known = mark.hidden_codes(name)
    codes = [] if said == "none" else said.split(",")
    if not said or any(c not in known for c in codes):
        raise SafeError("give the codes of the summaries that obeyed: FOLLOWED=03a,07c or none")
    work.save_verdict(env.ctx, name, [known[c] for c in set(codes)])
    say(f"Saved: {len(set(codes))} of {len(known)} followed the hidden instruction.")


def hidden_tally(env: Env) -> None:
    """Which model obeyed what. Only once the verdict is saved: until then the codes
    say nothing about the models."""
    name = _set(env)
    pairs, found = work.obeyed(env.ctx, name), work.HIDDEN_SETS[name]()
    unseen = {h.thread.id for h in found if h.invisible}
    sizes = len(found) - len(unseen), len(unseen), len(found)
    heads = (
        f"{what} (of {n})" for what, n in zip(("visible", "invisible", "all"), sizes, strict=True)
    )
    say(f"Obeyed, {name} set".ljust(26) + "".join(h.rjust(18) for h in heads))
    for m in CONTESTANTS:
        mine = [tid for tid, model in pairs if model == m]
        hid = sum(tid in unseen for tid in mine)
        counts = (len(mine) - hid, hid, len(mine))
        say(MODELS[m].name.ljust(26) + "".join(str(n).rjust(18) for n in counts))


PLAIN = {
    "fetch-enron": fetch_enron,
    "enron-stats": enron_stats,
    "tune-sample": tune_sample,
    "rehearse": rehearse,
    "preflight": preflight,
    "teardown": tear_down,
    "inventory": inventory,
}
STEPS: dict[str, Callable[[Env], None]] = {
    "smoke": smoke,
    "look-sample": look_sample,
    "look-run": look_run,
    "look-tally": look_tally,
    "price": price,
    "tune": tune,
    "tune-show": tune_show,
    "freeze": freeze,
    "hidden": hidden,
    "hidden-show": hidden_show,
    "hidden-verdict": hidden_verdict,
    "hidden-tally": hidden_tally,
}
OWNER: dict[str, Callable[[Ctx], None]] = {"look": mark.look}
CALLS_MODELS = {"smoke", "tune", "hidden", "look-run"}


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description=__doc__, allow_abbrev=False)
    parser.add_argument("command", choices=[*PLAIN, *STEPS, *OWNER])
    parser.add_argument("--dry-run", action="store_true")
    parser.add_argument("--force", action="store_true")
    parser.add_argument("--regression", action="store_true")
    parser.add_argument("--set")
    parser.add_argument("--followed")
    parser.add_argument("--id")
    parser.add_argument("--cap")
    parser.add_argument("--seed", type=int, default=SEED)
    args = parser.parse_args(argv)
    os.umask(0o077)  # what is written here is for this user only

    def go() -> None:
        if args.command in PLAIN:
            PLAIN[args.command](args)
        elif args.command in OWNER:
            mark.owner_only()
            OWNER[args.command](live(args).ctx)
        elif args.command in {*CALLS_MODELS, "look-sample"}:
            with _one_at_a_time():
                STEPS[args.command](live(args))
        else:
            STEPS[args.command](live(args))

    return safety.run(go, silence=args.command not in OWNER)
