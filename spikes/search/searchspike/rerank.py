"""The rerank step: a cross-encoder reorders the deep step's candidates.

The right email is often in the text or vector top 100 but not the top 10. A
reranker reads the query and an email together, so it can tell a result that
answers all of a search from one that matches only a part.

THIS STEP SENDS PERSONAL QUERIES AND EMAIL EXCERPTS OUT OF AUSTRALIA: Cohere
Rerank 3.5 isn't offered in Sydney, so it is called in Oregon. It refuses to
start without SPIKE_ALLOW_OFFSHORE=1, which the owner has to agree to, and
never runs in a build. Everything else stays in the run's own Region.

One request a query, over one fixed candidate list: nothing is swept. Each
query's scores are saved as they come, so a rerun asks nothing. It calls no
Claude model: `accepted` uses the judge-top step's saved verdicts only.

`rerank-price` prices the step and writes nothing. Everything printed, or
saved in the result, is an aggregate.
"""

from __future__ import annotations

import hashlib
import json
import math
import os
import time
from collections.abc import Mapping
from dataclasses import dataclass
from typing import Any

from . import chain, deepen, evaluate, judgetop, lineage, rescore
from .aws import call
from .config import ConfigError
from .llm import BudgetExceeded
from .metrics import paired_bootstrap_diff, percentile, wilson_ci
from .report import rerank_lines

# Model and Regions, checked 2026-12-24 (not offered in ap-southeast-2; no
# cross-Region inference, so a request stays in the Region it is sent to):
# https://docs.aws.amazon.com/bedrock/latest/userguide/model-card-cohere-rerank-3-5.html
MODEL = "cohere.rerank-v3-5:0"
REGION = "us-west-2"
# The InvokeModel body takes query, documents and api_version, and the reply is
# {"results": [{"index", "relevance_score"}]} (checked 2026-12-24):
# https://docs.opensearch.org/latest/tutorials/reranking/reranking-cohere-bedrock/
API_VERSION = 2
# $0.002 a search unit in us-west-2, from the public price list of 2026-12-22:
# https://pricing.us-east-1.amazonaws.com/offers/v1.0/aws/AmazonBedrockFoundationModels/current/us-west-2/index.json
USD_PER_UNIT = 0.002
# A unit is one query with up to 100 document chunks. A document may hold 500
# tokens, the query's included; a longer one is billed as several
# (https://aws.amazon.com/bedrock/pricing/, Cohere, checked 2026-12-24).
DOCS_PER_UNIT = 100
# Query and document together, so that each document stays one chunk: 1,200
# characters are 500 tokens at 2.4 characters a token, a cautious rate (the
# spike's prompts are estimated at 3.5). There is no tokeniser here to prove it,
# so the ledger's units are computed, not reported by AWS. If every document did
# break in two, 200 queries would cost $0.80, still inside the cap.
DOC_CHARS = 1200
# This step's own cap, over every run of it. Claude's ledger and cap are untouched.
CAP_USD = 1.00

STYLES = ("paraphrase", "meaning", "sender")
# The candidates, fixed in advance: the merge step's best k and weight.
WEIGHT, K, CANDIDATES = 0.7, 1, 100
POOLS = {"rerank-50": 50, "rerank-100": 100}
CUTS = (1, 3, 10)

CONSENT = "SPIKE_ALLOW_OFFSHORE"


@dataclass(frozen=True)
class Case:
    """One query to rerank: a single request."""

    qid: str
    query: str
    keys: list[str]  # the candidates still in the index, best first
    documents: list[str]  # what the model reads of each, in the same order
    dropped: int  # candidates the index no longer holds

    @property
    def digest(self) -> str:
        """Names the model, the query and the exact documents, in order."""
        asked = [MODEL, API_VERSION, self.query, self.keys, self.documents]
        return hashlib.sha256(json.dumps(asked).encode()).hexdigest()

    @property
    def units(self) -> int:
        return math.ceil(len(self.documents) / DOCS_PER_UNIT)


# --- the owner's agreement ---


def need_consent(env: Mapping[str, str] | None = None) -> None:
    """Refuse unless the owner has agreed to send mail offshore, for this run."""
    env = os.environ if env is None else env
    if env.get("CODEBUILD_BUILD_ID"):
        raise ConfigError("rerank sends personal mail offshore: it never runs in a build")
    if env.get(CONSENT) != "1":
        raise ConfigError(
            "rerank: nothing was sent. It would send personal search queries and excerpts of "
            f"personal emails (subject, sender, date, start of the body) to {MODEL} on Amazon "
            f"Bedrock in {REGION} (Oregon, USA), outside Australia. The owner must agree to that "
            "first. If they have, add ALLOW_OFFSHORE=1 to the make command (it sets "
            f"{CONSENT}=1). `make spike-local STEP=rerank-price` prices it and sends nothing."
        )


# --- what is sent ---


def candidates(run: Mapping[str, Any]) -> list[str]:
    """The saved text and vector lists, merged: the best CANDIDATES of them."""
    return rescore.wrrf(run["text"][:100], run["vector"][:100], WEIGHT, K, n=CANDIDATES)


def document(query: str, doc: Mapping[str, Any]) -> str:
    """What the model reads of an email: its headers, then the start of its
    body, short enough to be one billed chunk along with the query."""
    text = "\n".join([*judgetop.header_lines(doc), "", doc.get("body_en") or ""])
    return text[: max(DOC_CHARS - len(query), DOC_CHARS // 2)].strip()


def make_case(qid: str, query: str, ranked: list[str], docs: Mapping[str, Any]) -> Case:
    keys = [k for k in ranked if k in docs]
    texts = [document(query, docs[k]) for k in keys]
    return Case(qid, query, keys, texts, dropped=len(ranked) - len(keys))


@dataclass(frozen=True)
class Plan:
    runs: dict[str, dict[str, Any]]  # query id -> style, hits, and M4's hybrid and split lists
    cases: list[Case]


def plan(ctx: Any, stage: str) -> Plan:
    """Every request the step makes. Reads only."""
    queries, m4 = evaluate.complete_runs(ctx, stage)
    queries = [q for q in queries if q["set"] == "jmap" and q["style"] in STYLES]
    texts = {evaluate.query_id(q): q["query"] for q in queries}
    runs = judgetop.top_tens({qid: m4[qid] for qid in texts}, texts)
    deep = deepen.saved_runs(ctx, stage, queries)
    ranked = {qid: candidates(deep[qid]) for qid in texts}
    wanted = list(dict.fromkeys(k for keys in ranked.values() for k in keys))
    docs = judgetop.fetch(ctx, wanted, DOC_CHARS)
    return Plan(runs, [make_case(qid, texts[qid], ranked[qid], docs) for qid in texts])


# --- saved scores and the ledger ---


def _saved_key(ctx: Any, stage: str, case: Case) -> str:
    return f"rerank-cache/vectors={ctx.mode(stage)}/{case.digest}.json"


def saved(ctx: Any, stage: str, case: Case) -> dict[str, Any] | None:
    """The scores already paid for, if this exact request was made before."""
    store = lineage.untracked(ctx.store, "rerank")
    key = _saved_key(ctx, stage, case)
    return store.get_json(key) if store.exists(key) else None


def ledger_key(ctx: Any, stage: str) -> str:
    return f"state/vectors={ctx.mode(stage)}/rerank-{stage}.json"


def read_ledger(ctx: Any, stage: str) -> dict[str, Any]:
    """What the step has spent: always from the bucket, as a local mirror may
    be behind another machine's runs."""
    store = lineage.untracked(getattr(ctx.store, "primary", ctx.store), "rerank")
    key = ledger_key(ctx, stage)
    return store.get_json(key) if store.exists(key) else {"requests": 0, "units": 0, "usd": 0.0}


def _over(spent: float, more: float) -> bool:
    return spent + more > CAP_USD + 1e-9  # the sums are floats


def charge(ctx: Any, stage: str, units: int) -> None:
    ledger = read_ledger(ctx, stage)
    ledger["requests"] += 1
    ledger["units"] += units
    ledger["usd"] += units * USD_PER_UNIT
    ctx.store.put_json(ledger_key(ctx, stage), ledger)


# --- the request ---


class BadReply(RuntimeError):
    """The model's reply can't be matched to the documents it was sent."""


def read_scores(keys: list[str], reply: Any) -> dict[str, float]:
    """The reply's scores by message key. A document it leaves out has none; a
    reply that doesn't fit the request is an error, never guessed at."""
    results = reply.get("results") if isinstance(reply, dict) else None
    if not isinstance(results, list) or not results:
        raise BadReply("rerank: the reply holds no results")
    out: dict[str, float] = {}
    for r in results:
        index, score = (
            (r.get("index"), r.get("relevance_score")) if isinstance(r, dict) else (None, None)
        )
        if type(index) is not int or not 0 <= index < len(keys):
            raise BadReply(f"rerank: a result's index isn't one of the {len(keys)} documents sent")
        if type(score) not in (int, float) or not math.isfinite(score):
            raise BadReply("rerank: a result's score isn't a number")
        if keys[index] in out:
            raise BadReply("rerank: the reply scores a document twice")
        out[keys[index]] = float(score)
    return out


def ask(ctx: Any, stage: str, case: Case) -> dict[str, Any]:
    """Score one query's candidates, and save the scores."""
    need_consent()
    if _over(read_ledger(ctx, stage)["usd"], case.units * USD_PER_UNIT):
        raise BudgetExceeded(f"{stage} rerank: the next request would pass its ${CAP_USD:.2f} cap")
    client = ctx.client("bedrock-runtime", REGION)
    body = {"query": case.query, "documents": case.documents, "api_version": API_VERSION}
    t0 = time.perf_counter()
    resp = call(
        "Rerank InvokeModel",
        client.invoke_model,
        modelId=MODEL,
        body=json.dumps(body),
        contentType="application/json",
        accept="application/json",
    )
    raw = resp["body"].read()
    seconds = time.perf_counter() - t0
    # Charged before the reply is read or saved: a crash can only overstate it.
    charge(ctx, stage, case.units)
    try:
        reply = json.loads(raw)
    except ValueError as exc:
        raise BadReply("rerank: the reply isn't JSON") from exc
    out = {"scores": read_scores(case.keys, reply), "seconds": seconds}
    ctx.store.put_json(_saved_key(ctx, stage, case), out)
    return out


# --- the price ---


def estimate(ctx: Any, stage: str, cases: list[Case]) -> dict[str, Any]:
    """What asking for the scores not yet saved would send and cost."""
    todo = [c for c in cases if saved(ctx, stage, c) is None]
    units = sum(c.units for c in todo)
    ledger = read_ledger(ctx, stage)
    return {
        "requests": len(cases),
        "to_ask": len(todo),
        "documents": sum(len(c.documents) for c in todo),
        "characters": sum(len(c.query) + sum(map(len, c.documents)) for c in todo),
        "units": units,
        "usd": units * USD_PER_UNIT,
        "spent": ledger["usd"],
        "cap": CAP_USD,
        "fits": not todo or not _over(ledger["usd"], units * USD_PER_UNIT),
    }


def _need_real(ctx: Any, stage: str, step: str) -> None:
    if ctx.mode(stage) != "real":
        raise ConfigError(f"{stage} {step} needs real vectors: synthetic ones rank nothing")


def rerank_price(ctx: Any, stage: str) -> dict[str, Any]:
    """Price the step from its real requests. Nothing is sent to Oregon, and no write."""
    _need_real(ctx, stage, "rerank-price")
    # Never saved: `producing` is here for its refusal of stale or unfinished inputs.
    with evaluate.producing(ctx, stage, "rerank", ctx.cfg.llm):
        cost = estimate(ctx, stage, plan(ctx, stage).cases)
    tokens = round(cost["characters"] / judgetop.CHARS_PER_TOKEN)
    print(
        f"rerank on {stage} with {MODEL} in {REGION} (Oregon): priced only, nothing sent or "
        "written\n"
        f"- requests: {cost['requests']}, one a query ({cost['requests'] - cost['to_ask']} "
        f"already saved, {cost['to_ask']} to ask)\n"
        f"- email excerpts to send: {cost['documents']:,}\n"
        f"- text to send: {cost['characters']:,} characters, about {tokens:,} tokens "
        f"(characters / {judgetop.CHARS_PER_TOKEN})\n"
        f"- search units: {cost['units']}, at ${USD_PER_UNIT:.3f} each (one a query with up to "
        f"{DOCS_PER_UNIT} documents of up to 500 tokens)\n"
        f"- cost: about ${cost['usd']:.2f}\n"
        f"- spent on reranking so far: ${cost['spent']:.2f} of a ${cost['cap']:.2f} cap; about "
        f"${cost['spent'] + cost['usd']:.2f} after\n"
        + ("- it fits" if cost["fits"] else "- IT DOES NOT FIT: rerank would refuse to start")
    )
    return cost


# --- ranking and scoring ---


def reorder(pool: list[str], scores: Mapping[str, float]) -> list[str]:
    """The pool by score, best first. Ties keep the candidates' order, and so
    do documents with no score, after all the scored ones."""
    return sorted(pool, key=lambda k: (k not in scores, -scores.get(k, 0.0)))


def ranked(case: Case, scores: Mapping[str, float]) -> dict[str, list[str]]:
    """Each pool's reranked list: its candidates in the order of their scores."""
    return {name: reorder(case.keys[:size], scores) for name, size in POOLS.items()}


def saved_lists(ctx: Any, stage: str) -> dict[str, dict[str, list[str]]]:
    """The reranked lists by query id, for another step to read, rebuilt from
    the saved scores. Sends nothing, so it needs no agreement; a query whose
    scores aren't saved is refused, never asked."""
    cases = plan(ctx, stage).cases
    scores: dict[str, dict[str, float]] = {}
    for c in cases:
        found = saved(ctx, stage, c) if c.keys else {"scores": {}}
        if found is not None:
            scores[c.qid] = found["scores"]
    if len(scores) < len(cases):
        raise evaluate.Incomplete(
            f"{stage}: no saved rerank scores for {len(cases) - len(scores)} of {len(cases)} "
            "queries as they would be sent now. Nothing was sent. Run rerank again, with the "
            "owner's agreement: "
            + lineage.step_command(stage, "rerank", ctx.cfg.llm, ctx.mode(stage))
        )
    return {c.qid: ranked(c, scores[c.qid]) for c in cases}


def saved_verdicts(ctx: Any, stage: str) -> judgetop.Judged:
    """The judge-top step's verdicts, from its saved replies to the prompts it
    would send now. Nothing is asked: a query with no such reply has none."""
    replies = evaluate.saved_replies(ctx, stage)
    return {
        c.qid: judgetop.verdicts(c, replies(c.cache_key)) for c in judgetop.plan(ctx, stage).cases
    }


def score(p: Plan, replies: dict[str, dict[str, Any]], judged: judgetop.Judged) -> dict[str, Any]:
    """The step's result: aggregates only."""
    pools = {c.qid: {name: c.keys[:size] for name, size in POOLS.items()} for c in p.cases}
    reranked = {c.qid: ranked(c, replies[c.qid]["scores"]) for c in p.cases}
    styles: dict[str, Any] = {}
    for style in STYLES:
        mine = {qid: r for qid, r in p.runs.items() if r["style"] == style}
        if not mine:
            continue
        n = len(mine)
        lists = {qid: r["lists"] | reranked[qid] for qid, r in mine.items()}
        systems: dict[str, Any] = {}
        top10: dict[str, list[int]] = {}
        for name in (*judgetop.SYSTEMS, *POOLS):
            strict = {
                k: [evaluate._hit(lists[qid][name], r["hits"], k) for qid, r in mine.items()]
                for k in CUTS
            }
            top10[name] = strict[10]
            systems[name] = {
                "strict": {
                    str(k): {"rate": sum(v) / n, "ci": list(wilson_ci(sum(v), n))}
                    for k, v in strict.items()
                },
                "accepted": judgetop._range(
                    [
                        judgetop._outcome(lists[qid][name], r["hits"], judged.get(qid, {}), 10)
                        for qid, r in mine.items()
                    ]
                ),
            }
        styles[style] = {
            "n": n,
            "systems": systems,
            "ceilings": {
                name: sum(evaluate._hit(pools[q][name], r["hits"], size) for q, r in mine.items())
                / n
                for name, size in POOLS.items()
            },
            "rerank_100_minus": {
                base: list(paired_bootstrap_diff(top10["rerank-100"], top10[base]))
                for base in judgetop.SYSTEMS
            },
        }
    seconds = [replies[c.qid]["seconds"] for c in p.cases if c.keys]
    return {
        "n": len(p.runs),
        "model": MODEL,
        "region": REGION,
        "candidates": CANDIDATES,
        "k": K,
        "weight": WEIGHT,
        "split": judgetop.SYSTEMS["split"],
        "doc_chars": DOC_CHARS,
        "dropped": sum(c.dropped for c in p.cases),
        "unscored": sum(len(c.keys) - len(replies[c.qid]["scores"]) for c in p.cases),
        "latency": {
            "n": len(seconds),
            "p50": percentile(seconds, 50),
            "p95": percentile(seconds, 95),
        },
        "styles": styles,
    }


# --- the step ---


def rerank(ctx: Any, stage: str) -> None:
    """Always remade, like merge: with every score saved, that is free."""
    need_consent()
    _need_real(ctx, stage, "rerank")
    with evaluate.producing(ctx, stage, "rerank", ctx.cfg.llm) as made:
        p = plan(ctx, stage)
        judged = saved_verdicts(ctx, stage)
        cost = estimate(ctx, stage, p.cases)
        if not cost["fits"]:
            raise BudgetExceeded(
                f"{stage} rerank: nothing was sent. Its {cost['to_ask']} requests would cost "
                f"about ${cost['usd']:.2f}; with ${cost['spent']:.2f} already spent, that passes "
                f"its ${cost['cap']:.2f} cap"
            )
        replies: dict[str, dict[str, Any]] = {}
        for i, case in enumerate(p.cases, 1):
            chain.check(f"reranking query {i} of {len(p.cases)}")  # each query's scores are saved
            if not case.keys:  # nothing of it is left in the index
                replies[case.qid] = {"scores": {}, "seconds": 0.0}
            else:
                replies[case.qid] = saved(ctx, stage, case) or ask(ctx, stage, case)
            if i % 10 == 0 or i == len(p.cases):
                ctx.progress.update(f"rerank-{stage}", done=i, total=len(p.cases))
        out = score(p, replies, judged)
        made.save(out)
    print("\n".join(rerank_lines(out)))
    ledger = read_ledger(ctx, stage)
    print(
        f"\nReranking has cost ${ledger['usd']:.2f} in all: {ledger['units']} search units, "
        f"{ledger['requests']} requests"
    )
