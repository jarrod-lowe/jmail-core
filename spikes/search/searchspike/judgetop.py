"""The judge-top step: how many of M4's misses had a good answer in the top 10.

A known-item query counts as found only if its own target (or an accepted near
duplicate) is in the top 10. Vague queries can have other good answers, and the
judge step's ambiguity check looks at the top result only. Here, for each
paraphrase, meaning and sender query that hybrid or split misses, the model
judges every result in the top 10s that missed, in one call.

The judge is measured as it works. Each call also holds the query's own target
(which it should accept) and another query's target (which it should reject),
shuffled in under the same neutral ids; the prompt never says so.

Strict hits are counted as good without being judged.

`judge-top-price` prices the step and writes nothing. `judge-top-check` has the
owner judge a sample of the same emails in their own terminal. Everything saved
or printed is an aggregate, except what the check shows the owner.
"""

from __future__ import annotations

import dataclasses
import random
import re
from collections import defaultdict
from collections.abc import Callable, Mapping
from dataclasses import dataclass
from datetime import UTC, datetime
from typing import Any

from . import chain, evaluate, lineage, rescore
from .config import S3V_GET_MAX_VECTORS, ConfigError, llm_preset
from .llm import BudgetExceeded, Llm, parse_json_reply
from .metrics import mean, paired_bootstrap_diff, wilson_ci
from .pipeline import _seed_for
from .queries import PROMPTS
from .report import judge_top_check_lines, judge_top_lines
from .terminal import show_email

STYLES = ("paraphrase", "meaning", "sender")
# Fixed in advance: what the index returns now, and the merge step's best.
SYSTEMS = {"hybrid": "hybrid", "split": "split-k1-w0.7"}  # name -> rescore candidate
DEPTH = 10
TOP = 3  # the stricter figure: accepted this near the top
EXCERPT = 1200  # characters of each body the judge (and the owner) sees

FIELDS = ("subject", "from", "from_display", "date")  # read of each email, with its body

CHARS_PER_TOKEN = 3.5  # a rough figure for English and markup
REPLY_TOKENS_PER_ITEM = 15

CHECK_EACH = 10  # results the owner checks from each side of the judge's verdicts


@dataclass(frozen=True)
class Case:
    """One query to judge: a single model call."""

    qid: str
    style: str
    query: str
    target: str
    decoy: str | None
    items: dict[str, str]  # the neutral id in the prompt -> message key
    prompt: str
    cache_key: str

    @property
    def candidates(self) -> list[str]:
        return [k for k in self.items.values() if k not in (self.target, self.decoy)]


@dataclass(frozen=True)
class Plan:
    runs: dict[str, dict[str, Any]]  # query id -> style, hits, and each system's top 10
    cases: list[Case]
    docs: dict[str, dict[str, Any]]  # message key -> what is shown of it


# --- what is judged ---


def top_tens(
    runs: dict[str, Any],
    texts: dict[str, str],
    styles: tuple[str, ...] = STYLES,
    of: Callable[[dict[str, Any]], bool] = evaluate.is_personal,
) -> dict[str, dict[str, Any]]:
    """Each query of the styles (the judged ones), with each system's top 10:
    personal queries only, unless `of` picks others."""
    return {
        qid: {
            "style": r["style"],
            "target": r["target"],
            "hits": {*r["hits"], r["target"]},
            "lists": {
                name: rescore.CANDIDATES[c](r, texts[qid])[:DEPTH] for name, c in SYSTEMS.items()
            },
        }
        for qid, r in runs.items()
        if of(r) and r["style"] in styles
    }


def candidates(run: Mapping[str, Any]) -> list[str]:
    """The top 10s of the systems that missed, as one list (none if neither did)."""
    missed = [keys for keys in run["lists"].values() if not evaluate._hit(keys, run["hits"])]
    return list(dict.fromkeys(k for keys in missed for k in keys))


def _sender(doc: Mapping[str, Any]) -> str:
    return (doc.get("from") or "").strip().lower()


def pick_decoy(
    rng: random.Random, pool: list[str], run: Mapping[str, Any], docs: Mapping[str, Any]
) -> str | None:
    """Another query's target that can't be a fair answer to this one: in
    neither system's top 10, no accepted duplicate of the target, and not known
    to be from the target's sender. None if there isn't one."""
    barred = {*run["hits"], *(k for keys in run["lists"].values() for k in keys)}
    sender = _sender(docs.get(run["target"]) or {})
    for key in rng.sample(pool, len(pool)):
        if key in barred or key not in docs:
            continue
        if sender and _sender(docs[key]) == sender:
            continue
        return key
    return None


# --- the prompt ---


def _inert(text: str) -> str:
    """Email text can't close or open the prompt's own tags."""
    return re.sub(r"<(?=\s*/?\s*(?:email|query)\b)", "&lt;", text, flags=re.I)


def _line(value: Any) -> str:
    return " ".join(str(value or "").split())


def _date(value: Any) -> str:
    try:
        return datetime.fromtimestamp(int(value), UTC).date().isoformat()
    except (TypeError, ValueError, OverflowError, OSError):
        return ""  # none, or not a date any calendar has


def header_lines(doc: Mapping[str, Any]) -> list[str]:
    """Subject, sender and date, as far as the index has them."""
    name, address = _line(doc.get("from_display")), _line(doc.get("from"))
    out = [f"Subject: {_line(doc.get('subject'))}"]
    if name or address:
        out.append(f"From: {name} ({address})" if name and address else f"From: {name or address}")
    if date := _date(doc.get("date")):
        out.append(f"Date: {date}")
    return out


def _email(rid: str, doc: Mapping[str, Any]) -> str:
    text = "\n".join([*header_lines(doc), "", doc.get("body_en") or ""])
    return f'<email id="{rid}">\n{_inert(text)}\n</email>'


def make_case(
    stage: str,
    qid: str,
    query: str,
    run: Mapping[str, Any],
    pool: list[str],
    docs: Mapping[str, Any],
    seed: int,
) -> Case:
    rng = random.Random(_seed_for(seed, "judge-top", qid, query))
    decoy = pick_decoy(rng, pool, run, docs)
    keys = [*candidates(run), run["target"], *([decoy] if decoy else [])]
    # One the index no longer holds can't be shown, so it stays unjudged.
    keys = [k for k in keys if k in docs]
    rng.shuffle(keys)
    items = {f"r{i}": key for i, key in enumerate(keys, 1)}
    template = (PROMPTS / "judge_top.txt").read_text()
    prompt = template.format(
        query=_inert(query), emails="\n\n".join(_email(rid, docs[k]) for rid, k in items.items())
    )
    # A reply is reused only for this query, prompt, excerpt size and emails, in this order.
    digest = evaluate._digest(query, template, str(EXCERPT), prompt, *keys)
    return Case(
        qid=qid,
        style=run["style"],
        query=query,
        target=run["target"],
        decoy=decoy,
        items=items,
        prompt=prompt,
        cache_key=f"judge-top:{stage}:{qid}:{digest}",
    )


def fetch(
    ctx: Any, keys: list[str], excerpt: int | None = None, fields: tuple[str, ...] = FIELDS
) -> dict[str, dict[str, Any]]:
    """What a model is shown of each message, from the index: its body is cut
    to `excerpt` characters (the judge's EXCERPT unless given)."""
    excerpt = EXCERPT if excerpt is None else excerpt
    docs: dict[str, dict[str, Any]] = {}
    idx = ctx.index() if keys else None
    for i in range(0, len(keys), S3V_GET_MAX_VECTORS):
        chain.check("reading the emails to show")
        found = evaluate.doc_metadata(idx, keys[i : i + S3V_GET_MAX_VECTORS])
        for key, md in found.items():
            if md:
                doc = {k: md.get(k) for k in fields}
                docs[key] = {**doc, "body_en": (md.get("body_en") or "").strip()[:excerpt]}
    return docs


def plan(ctx: Any, stage: str) -> Plan:
    """Every call the step makes, with its real prompt. Reads only."""
    queries, m4 = evaluate.complete_runs(ctx, stage)
    texts = {evaluate.query_id(q): q["query"] for q in queries}
    runs = top_tens(m4, texts)
    asked = [qid for qid, run in runs.items() if candidates(run)]
    pool = sorted({r["target"] for r in m4.values() if r["set"] == "jmap"})
    wanted = [k for qid in asked for k in candidates(runs[qid])]
    docs = fetch(ctx, list(dict.fromkeys([*wanted, *pool])) if asked else [])
    cases = [
        make_case(stage, qid, texts[qid], runs[qid], pool, docs, ctx.cfg.seed) for qid in asked
    ]
    # With no candidate left in the index, there is nothing to ask about.
    return Plan(runs, [c for c in cases if c.candidates], docs)


# --- the price ---


def estimate(
    llm: Llm, cases: list[Case], chars_per_token: float = CHARS_PER_TOKEN, tokens_per_reply: int = 0
) -> dict[str, Any]:
    """What asking for the replies not yet saved would cost. `tokens_per_reply`
    is what each reply holds besides its entry for each email."""
    todo = [c for c in cases if llm.cached(c.cache_key) is None]
    tokens_in = round(sum(len(c.prompt) for c in todo) / chars_per_token)
    tokens_out = REPLY_TOKENS_PER_ITEM * sum(len(c.items) for c in todo)
    tokens_out += tokens_per_reply * len(todo)
    usd = tokens_in * llm.price_in + tokens_out * llm.price_out
    return {
        "calls": len(cases),
        "to_ask": len(todo),
        "input_tokens": tokens_in,
        "output_tokens": tokens_out,
        "usd": usd,
        "spent": llm.spent_usd,
        "cap": llm.cap,
        "fits": not todo or llm.spent_usd + usd <= llm.cap,
    }


def _need_real(ctx: Any, stage: str, step: str) -> None:
    if ctx.mode(stage) != "real":
        raise ConfigError(f"{stage} {step} needs real vectors: synthetic ones rank nothing")


def judge_top_price(ctx: Any, stage: str) -> dict[str, Any]:
    """Price the step from its real prompts. No model client, and no write."""
    _need_real(ctx, stage, "judge-top-price")
    # Never saved: `producing` is here for its refusal of stale inputs.
    with evaluate.producing(ctx, stage, "judge-top", ctx.cfg.llm):
        cost = estimate(evaluate._llm(ctx, stage, None), plan(ctx, stage).cases)
    after = cost["spent"] + cost["usd"]
    print(
        f"judge-top on {stage} with {ctx.cfg.llm}: priced only, nothing asked or written\n"
        f"- model calls: {cost['calls']}, one a query ({cost['calls'] - cost['to_ask']} already "
        f"saved, {cost['to_ask']} to ask)\n"
        f"- input tokens to send: about {cost['input_tokens']:,} (estimated as prompt "
        f"characters / {CHARS_PER_TOKEN})\n"
        f"- output tokens: about {cost['output_tokens']:,} (assuming {REPLY_TOKENS_PER_ITEM} an "
        "email judged)\n"
        f"- cost: about ${cost['usd']:.2f}, at ${ctx.cfg.llm_price_in:.2f} in and "
        f"${ctx.cfg.llm_price_out:.2f} out per million tokens\n"
        f"- the stage's model spend so far: ${cost['spent']:.2f} of a ${cost['cap']:.2f} cap; "
        f"about ${after:.2f} after\n"
        + ("- it fits" if cost["fits"] else "- IT DOES NOT FIT: judge-top would refuse to start")
    )
    return cost


# --- the verdicts ---


def verdicts(case: Case, reply: str | None) -> dict[str, bool]:
    """The judge's verdicts by message key. One that is missing, or isn't a
    plain true or false, is left out: unjudged, neither accepted nor rejected."""
    try:
        parsed = parse_json_reply(reply or "")
    except ValueError:
        return {}
    accept = parsed.get("accept") if isinstance(parsed, dict) else None
    if not isinstance(accept, dict):
        return {}
    got = {key: accept.get(rid) for rid, key in case.items.items()}
    return {key: v for key, v in got.items() if isinstance(v, bool)}


Judged = dict[str, dict[str, bool]]  # query id -> message key -> accepted


def _outcome(ranked: list[str], hits: set[str], judged: dict[str, bool], k: int) -> tuple[int, int]:
    """Whether a list is good, at least and at most. A strict hit is, unjudged."""
    if evaluate._hit(ranked, hits):
        return 1, 1
    seen = [judged.get(key) for key in ranked[:k]]
    return int(True in seen), int(True in seen or None in seen)


def _range(pairs: list[tuple[int, int]]) -> dict[str, Any]:
    n = len(pairs)
    low, high = (sum(p[i] for p in pairs) for i in (0, 1))
    return {
        "low": low / n,
        "high": high / n,
        # From the low figure's lower end to the high one's upper end.
        "ci": [wilson_ci(low, n)[0], wilson_ci(high, n)[1]],
        "unjudged": high - low,  # queries an unjudged result leaves open
    }


def _control(cases: list[Case], judged: Judged, which: str) -> dict[str, Any]:
    keys = [(c.qid, getattr(c, which)) for c in cases]
    shown = [(qid, key) for qid, key in keys if key]
    got = [v for qid, key in shown if (v := judged[qid].get(key)) is not None]
    return {
        "accepted": sum(got),
        "n": len(got),
        "unjudged": len(shown) - len(got),
        "rate": mean(got) if got else None,
        "ci": list(wilson_ci(sum(got), len(got))) if got else None,
    }


def score(runs: dict[str, dict[str, Any]], cases: list[Case], judged: Judged) -> dict[str, Any]:
    """The step's result: aggregates only."""
    styles: dict[str, Any] = {}
    for style in STYLES:
        mine = {qid: r for qid, r in runs.items() if r["style"] == style}
        if not mine:
            continue
        n = len(mine)
        systems: dict[str, Any] = {}
        strict: dict[str, list[int]] = {}
        accepted: dict[str, list[int]] = {}
        for name in SYSTEMS:

            def outcomes(k: int, name: str = name, mine: dict = mine) -> list[tuple[int, int]]:
                return [
                    _outcome(r["lists"][name], r["hits"], judged.get(qid, {}), k)
                    for qid, r in mine.items()
                ]

            strict[name] = [evaluate._hit(r["lists"][name], r["hits"]) for r in mine.values()]
            top10 = outcomes(DEPTH)
            accepted[name] = [low for low, _ in top10]
            systems[name] = {
                "strict": sum(strict[name]) / n,
                "strict_ci": list(wilson_ci(sum(strict[name]), n)),
                "accepted": _range(top10),
                "accepted_top3": _range(outcomes(TOP)),
            }
        own = [c for c in cases if c.style == style]
        counts = [
            sum(judged[c.qid][k] for k in c.candidates if k in judged[c.qid])
            for c in own
            if any(k in judged[c.qid] for k in c.candidates)
        ]
        styles[style] = {
            "n": n,
            "judged": len(own),
            "systems": systems,
            "split_minus_hybrid": {
                "strict": list(paired_bootstrap_diff(strict["split"], strict["hybrid"])),
                "accepted": list(paired_bootstrap_diff(accepted["split"], accepted["hybrid"])),
            },
            "target_control": _control(own, judged, "target"),
            "decoy_control": _control(own, judged, "decoy"),
            "accepted_per_query": mean(counts) if counts else None,
        }
    return {
        "n": len(runs),
        "judged": len(cases),
        "excerpt": EXCERPT,
        "split": SYSTEMS["split"],
        "styles": styles,
    }


# --- the step ---


def judge_top(ctx: Any, stage: str) -> None:
    """Always remade, like merge: with every reply saved, that is free."""
    _need_real(ctx, stage, "judge-top")
    with evaluate.producing(ctx, stage, "judge-top", ctx.cfg.llm) as made:
        p = plan(ctx, stage)
        llm = evaluate.llm_for(ctx, stage)
        cost = estimate(llm, p.cases)
        if not cost["fits"]:
            raise BudgetExceeded(
                f"{stage} judge-top: nothing was asked. Its {cost['to_ask']} calls would cost "
                f"about ${cost['usd']:.2f}; with ${cost['spent']:.2f} already spent, that passes "
                f"the stage's ${cost['cap']:.2f} cap"
            )
        judged: Judged = {}
        for i, case in enumerate(p.cases, 1):
            chain.check(f"judging query {i} of {len(p.cases)}")  # each reply is saved
            judged[case.qid] = verdicts(case, llm.complete(case.prompt, case.cache_key))
            if i % 10 == 0 or i == len(p.cases):
                ctx.progress.update(f"judge-top-{stage}", done=i, total=len(p.cases))
        out = score(p.runs, p.cases, judged)
        made.save(out)
    print("\n".join(judge_top_lines(out)))


# --- the owner's check, in their own terminal ---


def _sample(cases: list[Case], judged: Judged, seed: int) -> list[tuple[Case, str, bool]]:
    """Up to CHECK_EACH results the judge accepted and as many it rejected,
    taken from each style in turn, then shuffled. Never a control."""
    rng = random.Random(_seed_for(seed, "judge-top-check"))
    out = []
    for verdict in (True, False):
        by_style: dict[str, list[tuple[Case, str, bool]]] = defaultdict(list)
        for c in cases:
            for key in c.candidates:
                if judged[c.qid].get(key) is verdict:
                    by_style[c.style].append((c, key, verdict))
        for found in by_style.values():
            rng.shuffle(found)
        taken: list[tuple[Case, str, bool]] = []
        while len(taken) < CHECK_EACH and any(by_style.values()):
            taken += [by_style[s].pop() for s in STYLES if by_style[s]]
        out += taken[:CHECK_EACH]
    rng.shuffle(out)
    return out


def _ask(case: Case, doc: Mapping[str, Any], number: int, total: int) -> bool:
    text = "\n".join([*header_lines(doc), "", doc.get("body_en") or ""])
    show_email(number, total, case.query, text)
    while True:
        ans = input("Would you accept this as what you searched for? [y/n] > ").strip().lower()
        if ans in ("y", "yes", "n", "no"):
            return ans.startswith("y")


def as_judged(ctx: Any, stage: str, step: str) -> Any:
    """The context of the model that did this stage's work, whatever LLM= says
    now, for a check of `step`'s verdicts. Refuses if they are stale."""
    name = evaluate.stage_model(ctx, stage) or ctx.cfg.llm
    if why := evaluate.stale(ctx, stage, step, name):
        remake = lineage.step_command(stage, step, name, ctx.mode(stage))
        raise evaluate.Stale(f"{stage} {step} is stale: {why}. Remake it: {remake}")
    cfg = dataclasses.replace(ctx.cfg, llm=name, llm_model_id=llm_preset(name).profile_id)
    return dataclasses.replace(ctx, cfg=cfg)


def replies_to_check(ctx: Any, stage: str, step: str, make_plan: Callable[[Any, str], Any]) -> Any:
    """`step`'s plan and its saved reply to each case, in order. Asks nothing."""
    remake = lineage.step_command(stage, step, ctx.cfg.llm, ctx.mode(stage))
    if evaluate.read(ctx, stage, step, ctx.cfg.llm) is None:
        raise evaluate.Incomplete(f"{stage} {step} has not been run. Run it first: {remake}")
    p = make_plan(ctx, stage)
    saved = evaluate.saved_replies(ctx, stage)
    replies = [saved(c.cache_key) for c in p.cases]
    if None in replies:
        raise evaluate.Incomplete(
            f"{stage} {step} has no saved reply for some queries as they are asked now. "
            f"Run it again: {remake}"
        )
    return p, replies


def judge_top_check(ctx: Any, stage: str) -> None:
    """The owner judges a sample without seeing the model's verdicts. Shows
    personal mail: for the owner only. Saves counts only."""
    _need_real(ctx, stage, "judge-top-check")
    ctx = as_judged(ctx, stage, "judge-top")
    with evaluate.producing(ctx, stage, "judge-top-check", ctx.cfg.llm) as made:
        p, replies = replies_to_check(ctx, stage, "judge-top", plan)
        judged = {c.qid: verdicts(c, r) for c, r in zip(p.cases, replies, strict=True)}
        sample = _sample(p.cases, judged, ctx.cfg.seed)
        print(f"{len(sample)} emails to judge, each for the search shown with it.")
        counts = {j: {"owner_yes": 0, "owner_no": 0} for j in ("judge_accepted", "judge_rejected")}
        for i, (case, key, verdict) in enumerate(sample, 1):
            yes = _ask(case, p.docs[key], i, len(sample))
            side = counts["judge_accepted" if verdict else "judge_rejected"]
            side["owner_yes" if yes else "owner_no"] += 1
        agreed = counts["judge_accepted"]["owner_yes"] + counts["judge_rejected"]["owner_no"]
        out = {
            "n": len(sample),
            "agreement": agreed / len(sample) if sample else None,
            "counts": counts,
        }
        made.save(out)
    print("\n" + "\n".join(judge_top_check_lines(out)))
