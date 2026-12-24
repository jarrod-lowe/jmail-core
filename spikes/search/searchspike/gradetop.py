"""The grade-top step: does a result match the whole query?

M4 counts a query as found only if the email it was made from (or an accepted
near duplicate) is in the top 10. On 2026-12-24, after seeing the results, the
owner decided that a result counts if it matches the whole query. The agreed
rule, for each query and system (`outcome`):

- the expected email is in the top 10: pass;
- otherwise, pass only if one of the top 3 is graded 2 (it matches every part
  of the query), and at least as high as the expected email;
- if the expected email itself isn't graded 2, the query is set aside.

So for each query a system missed, the model grades 0, 1 or 2 every result in
the top 10s that missed. As in judge-top, the expected email and an unrelated
one (a decoy) are hidden among them. A long list is split into batches with the
expected email in each, so that the grades can be compared.

The reranked lists are rebuilt from the rerank step's saved scores: nothing is
sent offshore. If that step hasn't been run, the other systems are graded.

`chosen` (rerank.py), the setup the verdict judges, was added after the other
systems had been graded. Its calls are kept apart (`make_cases`, `only`): the
others' prompts, and so their saved replies, are as they were without it, and
only results of its that no call shows yet are put in further calls. Those also
hold the expected email, whose lowest grade counts, so they can set a query
aside for every system: `added_effect` counts that.

A stage's Enron known-item queries (stage 2; stage 1 has none) are graded in a
plan of their own (`plan(enron=True)`) and reported apart, under `enron`. Their
decoys and word counts come from their own emails and the personal queries' from
theirs, so neither set's prompts depend on the other. All their systems are
graded in the same calls, as none was graded before `chosen` existed.

`grade-top-price` prices the step and writes nothing. `grade-top-check` has the
owner grade a sample in their own terminal. Everything saved or printed is an
aggregate, except what the check shows the owner. The reply's "parts" describe
the query, so they stay in the reply cache.
"""

from __future__ import annotations

import math
import random
import re
from collections import Counter, defaultdict
from collections.abc import Callable, Collection, Mapping
from dataclasses import dataclass, field
from typing import Any

from . import chain, evaluate, judgetop, leakage, rerank, rescore
from .codes import extract_codes
from .judgetop import Case
from .llm import BudgetExceeded, parse_json_reply
from .metadata import BODY_LIMIT
from .metrics import paired_bootstrap_diff, wilson_ci
from .pipeline import _seed_for
from .queries import PROMPTS
from .report import M4_MARKS, grade_top_check_lines, grade_top_lines
from .terminal import show_email

STYLES = tuple(M4_MARKS)  # every personal style
SYSTEMS = judgetop.SYSTEMS  # for every style; rerank's POOLS are added for its own
CHOSEN = rerank.CHOSEN  # for every style, once the rerank step covers them all
DEPTH = 10
TOP = 3  # a result must be this near the top to stand in for the expected email
PARTIAL, FULL = 1, 2
EXCERPT = 2000  # characters of each body the model (and the owner) sees
# Keyword and filters queries are written from the email's first 8,000 characters
# (queries.build_prompt), and codes ones from its codes, found anywhere in it. So
# what the search names can be past the excerpt: those queries' emails also show a
# passage around it. The index stores 32 KiB of each body, which covers the 8,000.
PASSAGE_STYLES = ("keyword", "codes", "filters")
PASSAGE = 400  # characters
CODES_CHARS = 600  # of an email's codes, listed for codes queries
BATCH = 15  # emails a call, the expected email and the decoy included
RECIPIENTS = 10  # shown of an email, for a query with a person filter

# judge-top's estimate, at 3.5, came out 30% under its real cost: 3.5 / 1.3 is 2.7.
CHARS_PER_TOKEN = 2.7
PARTS_TOKENS = 100  # the reply's list of parts, on top of its grades

CHECK_EACH = 7  # results the owner checks of each grade

Grades = dict[str, dict[str, int]]  # query id -> message key -> grade


@dataclass(frozen=True)
class Plan:
    runs: dict[str, dict[str, Any]]  # query id -> style, target, hits and each system's top 10
    cases: list[Case]  # one a call: a query with a long list has several
    docs: dict[str, dict[str, Any]]  # message key -> its fields, with the whole stored body
    looks: dict[str, Look]  # query id -> what its emails show
    reranked: bool
    added: int = 0  # how many of the cases, the last ones, were added for `chosen`


# --- what is graded ---


def top_tens(
    m4: Mapping[str, Any],
    texts: Mapping[str, str],
    reranked: Mapping[str, Any],
    of: Callable[[dict[str, Any]], bool] = evaluate.is_personal,
) -> dict[str, dict[str, Any]]:
    """Each personal query (or each that `of` picks), with each system's top 10."""
    return {
        qid: {
            "style": r["style"],
            "target": r["target"],
            "hits": {*r["hits"], r["target"]},
            "lists": {
                name: keys[:DEPTH]
                for name, keys in (
                    *((s, rescore.CANDIDATES[c](r, texts[qid])) for s, c in SYSTEMS.items()),
                    *reranked.get(qid, {}).items(),
                )
            },
        }
        for qid, r in m4.items()
        if of(r) and r["style"] in STYLES
    }


def filters_of(query: Mapping[str, Any]) -> dict[str, Any]:
    """The filters M4 searched with: it applies them to the filters style only."""
    return (query.get("filters") or {}) if query["style"] == "filters" else {}


def search_text(query: Mapping[str, Any]) -> str:
    """The whole search: its text, and each filter as evaluate.to_filter applies it."""
    flt = filters_of(query)
    lines = [query["query"]]
    if flt.get("person"):
        lines.append(f"Filter: sent by or to {str(flt['person']).lower()}")
    if flt.get("label"):
        lines.append(f"Filter: has the label {flt['label']}")
    if flt.get("after"):
        lines.append(f"Filter: dated on or after {flt['after']}")
    if flt.get("before"):
        lines.append(f"Filter: dated before {flt['before']}")
    return "\n".join(lines)


def _whole_word(term: str) -> re.Pattern[str]:
    return re.compile(rf"(?<!\w){re.escape(term)}(?!\w)", re.I)


def _code(term: str) -> re.Pattern[str]:
    """A code however it is punctuated: codes.py also keeps codes without their
    separators, and the letters and digits of a mixed one apart."""
    chars = [re.escape(c) for c in term if c not in "-/.,"]

    def kind(c: str) -> str:
        return r"\d" if c.isdigit() else r"[^\W\d_]" if c.isalpha() else r"(?!)"

    before, after = kind(term[0]), kind(term[-1])
    return re.compile(rf"(?<!{before})" + "[-/.,]?".join(chars) + rf"(?!{after})", re.I)


@dataclass(frozen=True)
class Look:
    """What a query's emails show besides their headers and the start of the
    body: the same for every email of the query, whichever it is."""

    filters: Mapping[str, Any] = field(default_factory=dict)
    # The query's own codes, each listed first in an email that holds it (None: no list).
    codes: tuple[str, ...] | None = None
    terms: tuple[re.Pattern[str], ...] = ()  # looked for past the excerpt, rarest first


def look_of(query: Mapping[str, Any], df: Mapping[str, int]) -> Look:
    """`df`: how many of the queries' own emails hold each word."""
    text, style = query["query"], query["style"]
    codes: tuple[str, ...] | None = None
    terms: list[re.Pattern[str]] = []
    if style == "codes":
        tokens = [t for t in (w.strip("\"'.,;:()#") for w in text.split()) if t]
        codes = tuple(dict.fromkeys([*(t.lower() for t in tokens), *extract_codes(text).split()]))
        terms = [_code(t) for t in sorted(tokens, key=len, reverse=True)]
    elif style in PASSAGE_STYLES:
        found = list(dict.fromkeys(leakage.content_words(text) or leakage.words(text)))
        terms = [_whole_word(t) for t in sorted(found, key=lambda t: df.get(t, 0))]
    return Look(filters_of(query), codes, tuple(terms))


def codes_line(doc: Mapping[str, Any], wanted: tuple[str, ...]) -> str:
    """The codes the index holds for the email, wherever in it they were found.
    The list is cut, but never before a code the search asks for."""
    held = str(doc.get("codes") or "").split()
    asked = [c for c in wanted if c in set(held)]
    rest = [c for c in held if c not in set(asked)]
    shown, size = list(asked), sum(len(c) + 1 for c in asked)
    for c in rest:
        size += len(c) + 1
        if size > CODES_CHARS:
            break
        shown.append(c)
    more = len(held) - len(shown)
    return f"Codes: {' '.join(shown) or 'none'}" + (f" (and {more} more)" if more > 0 else "")


def later_passage(doc: Mapping[str, Any], terms: tuple[re.Pattern[str], ...]) -> str:
    """PASSAGE characters around the first match of the rarest term that is in
    the email but not in what is already shown of it. Empty if there is none."""
    body = doc.get("body_en") or ""
    shown = "\n".join([*judgetop.header_lines(doc), body[:EXCERPT]])
    for term in terms if len(body) > EXCERPT else ():
        if not term.search(shown) and (m := term.search(body)):
            start = max(0, min(m.start() - PASSAGE // 2, len(body) - PASSAGE))
            return body[start : start + PASSAGE]
    return ""


def email_text(doc: Mapping[str, Any], look: Look) -> str:
    """An email as shown, to the model and the owner alike."""
    lines = judgetop.header_lines(doc)
    if look.filters.get("person"):
        person = str(look.filters["person"]).lower()
        to = sorted(doc.get("to") or [], key=lambda a: a != person)  # never cut the one asked for
        more = f" (and {len(to) - RECIPIENTS} more)" if len(to) > RECIPIENTS else ""
        lines.append(f"To: {', '.join(map(judgetop._line, to[:RECIPIENTS]))}{more}")
    if look.filters.get("label"):
        lines.append(f"Labels: {', '.join(map(judgetop._line, doc.get('labels') or []))}")
    if look.codes is not None:
        lines.append(codes_line(doc, look.codes))
    lines += ["", (doc.get("body_en") or "")[:EXCERPT]]
    if passage := later_passage(doc, look.terms):
        lines += ["", f"Later passage: ...{passage}..."]
    return "\n".join(lines)


def make_cases(
    stage: str,
    query: Mapping[str, Any],
    run: Mapping[str, Any],
    pool: list[str],
    docs: Mapping[str, Any],
    look: Look,
    seed: int,
    only: list[str] | None = None,
    used: Collection[str] = (),
) -> list[Case]:
    """The query's calls: its results in even batches, each with both controls.
    `only` gives the results of further calls, with no decoy from `used`."""
    qid, search = evaluate.query_id(query), search_text(query)
    label = "grade-top" if only is None else f"grade-top-{CHOSEN}"
    rng = random.Random(_seed_for(seed, label, qid, search))
    # One the index no longer holds can't be shown, so it stays ungraded.
    found = [k for k in (judgetop.candidates(run) if only is None else only) if k in docs]
    rng.shuffle(found)
    template = (PROMPTS / "grade_top.txt").read_text()
    spare = [k for k in pool if k not in used]
    out = []
    n = math.ceil(len(found) / (BATCH - 2))
    for b in range(n):
        decoy = judgetop.pick_decoy(rng, spare, run, docs)
        if decoy:
            spare.remove(decoy)
        keys = [*found[b::n], *([run["target"]] if run["target"] in docs else [])]
        keys += [decoy] if decoy else []
        rng.shuffle(keys)
        items = {f"r{i}": key for i, key in enumerate(keys, 1)}
        emails = "\n\n".join(
            f'<email id="{rid}">\n{judgetop._inert(email_text(docs[k], look))}\n</email>'
            for rid, k in items.items()
        )
        prompt = template.format(query=judgetop._inert(search), emails=emails)
        digest = evaluate._digest(search, template, str(EXCERPT), prompt, *keys)
        key = f"grade-top:{stage}:{qid}:{digest}"
        out.append(Case(qid, run["style"], search, run["target"], decoy, items, prompt, key))
    return out


def _only(run: Mapping[str, Any], chosen: bool) -> dict[str, Any]:
    """The query with `chosen`'s list alone, or with every list but that one."""
    lists = {name: keys for name, keys in run["lists"].items() if (name == CHOSEN) == chosen}
    return {**run, "lists": lists}


def plan(ctx: Any, stage: str, enron: bool = False) -> Plan:
    """Every call the step makes for the personal queries, or for the stage's
    Enron ones, with its real prompt. Reads only."""
    queries, m4 = evaluate.complete_runs(ctx, stage)
    by_id = {evaluate.query_id(q): q for q in queries}
    made = evaluate.read(ctx, stage, "rerank", ctx.cfg.llm)
    texts = {qid: q["query"] for qid, q in by_id.items()}
    if enron:
        ran = bool(made and made.get("enron"))
        reranked = rerank.saved_lists(ctx, stage, enron=True) if ran else {}
        runs = top_tens(m4, texts, reranked, evaluate.is_enron)
        before = runs
    else:
        ran = made is not None
        reranked = rerank.saved_lists(ctx, stage, rerank.covers_chosen(made)) if ran else {}
        runs = top_tens(m4, texts, reranked)
        before = {qid: _only(run, chosen=False) for qid, run in runs.items()}
    asked = [qid for qid, run in before.items() if judgetop.candidates(run)]
    missed = {
        qid: [] if enron else judgetop.candidates(_only(run, chosen=True))
        for qid, run in runs.items()
    }
    pool = sorted({r["target"] for r in runs.values()})
    wanted = [k for qid in asked for k in judgetop.candidates(before[qid])]
    wanted += [k for keys in missed.values() for k in keys]
    keys = list(dict.fromkeys([*wanted, *pool])) if wanted else []
    docs = judgetop.fetch(ctx, keys, BODY_LIMIT, (*judgetop.FIELDS, "to", "labels", "codes"))
    # Over the queries' own emails only, so a new list to grade changes no other prompt.
    own = [docs[k] for k in pool if k in docs]
    df = leakage.doc_freq(f"{d.get('subject') or ''}\n{d['body_en']}" for d in own)
    looks = {qid: look_of(by_id[qid], df) for qid in runs if qid in asked or missed[qid]}
    cases = [
        c
        for qid in asked
        for c in make_cases(stage, by_id[qid], before[qid], pool, docs, looks[qid], ctx.cfg.seed)
    ]
    # An email shown as another list's result, or as a decoy, has its grade already.
    shown: dict[str, set[str]] = defaultdict(set)
    for c in cases:
        shown[c.qid] |= set(c.items.values())
    added = [
        c
        for qid, keys in missed.items()
        if (new := [k for k in keys if k not in shown[qid]])
        for c in make_cases(
            stage, by_id[qid], runs[qid], pool, docs, looks[qid], ctx.cfg.seed, new, shown[qid]
        )
    ]
    return Plan(runs, [*cases, *added], docs, looks, ran, len(added))


# --- the price ---


def estimate(llm: Any, cases: list[Case]) -> dict[str, Any]:
    return judgetop.estimate(llm, cases, CHARS_PER_TOKEN, PARTS_TOKENS)


def grade_top_price(ctx: Any, stage: str) -> dict[str, Any]:
    """Price the step from its real prompts. No model client, and no write."""
    judgetop._need_real(ctx, stage, "grade-top-price")
    # Never saved: `producing` is here for its refusal of stale inputs.
    with evaluate.producing(ctx, stage, "grade-top", ctx.cfg.llm):
        p, e = plan(ctx, stage), plan(ctx, stage, enron=True)
        llm = evaluate._llm(ctx, stage, None)
        cost = estimate(llm, [*p.cases, *e.cases])
        mine = estimate(llm, p.cases)
        new = estimate(llm, p.cases[len(p.cases) - p.added :])
        public = estimate(llm, e.cases)
    covered = any(CHOSEN in r["lists"] for r in p.runs.values())
    old_calls, old_ask = mine["calls"] - new["calls"], mine["to_ask"] - new["to_ask"]
    after = cost["spent"] + cost["usd"]
    print(
        f"grade-top on {stage} with {ctx.cfg.llm}: priced only, nothing asked or written\n"
        f"- queries to grade: {len({c.qid for c in p.cases})} of {len(p.runs)}"
        + (
            f" personal, and {len({c.qid for c in e.cases})} of {len(e.runs)} Enron\n"
            if e.runs
            else "\n"
        )
        + ("" if p.reranked else "- rerank has not been run, so its lists are NOT included\n")
        + (
            ""
            if covered
            else f"- `{CHOSEN}` is NOT included: rerank has not covered every style yet\n"
        )
        + (
            "- rerank has not covered the Enron queries, so theirs are for hybrid and split only\n"
            if e.runs and not e.reranked
            else ""
        )
        + f"- model calls: {cost['calls']}, of up to {BATCH} emails each "
        f"({cost['calls'] - cost['to_ask']} already saved, {cost['to_ask']} to ask)\n"
        f"  - for the other systems: {old_calls} ({old_calls - old_ask} already saved, "
        f"{old_ask} to ask, about ${mine['usd'] - new['usd']:.2f})\n"
        f"  - added for `{CHOSEN}`, its results not graded yet: {new['calls']} "
        f"({new['calls'] - new['to_ask']} already saved, {new['to_ask']} to ask, about "
        f"${new['usd']:.2f})\n"
        + (
            f"  - for the Enron queries, every system: {public['calls']} "
            f"({public['calls'] - public['to_ask']} already saved, {public['to_ask']} to ask, "
            f"about ${public['usd']:.2f})\n"
            if e.runs
            else ""
        )
        + f"- input tokens to send: about {cost['input_tokens']:,} (estimated as prompt "
        f"characters / {CHARS_PER_TOKEN}: judge-top's {judgetop.CHARS_PER_TOKEN} came out 30% "
        "too low)\n"
        f"- output tokens: about {cost['output_tokens']:,} (assuming "
        f"{judgetop.REPLY_TOKENS_PER_ITEM} an email graded, and {PARTS_TOKENS} a call for the "
        "search's parts)\n"
        f"- cost: about ${cost['usd']:.2f}, at ${ctx.cfg.llm_price_in:.2f} in and "
        f"${ctx.cfg.llm_price_out:.2f} out per million tokens\n"
        f"- the stage's model spend so far: ${cost['spent']:.2f} of a ${cost['cap']:.2f} cap; "
        f"about ${after:.2f} after\n"
        + (
            "- it fits"
            if cost["fits"]
            else "- IT DOES NOT FIT: grade-top would refuse to start. If the owner agrees to "
            "spend more, add LLM_CAP_USD= to the make command"
        )
    )
    return cost


# --- the grades ---


def read_grades(case: Case, reply: str | None) -> dict[str, int]:
    """The reply's grades by message key. One that is missing, or isn't a plain
    0, 1 or 2, is left out: ungraded, never guessed."""
    try:
        parsed = parse_json_reply(reply or "")
    except ValueError:
        return {}
    grades = parsed.get("grades") if isinstance(parsed, dict) else None
    if not isinstance(grades, dict):
        return {}
    got = {key: grades.get(rid) for rid, key in case.items.items()}
    return {key: g for key, g in got.items() if type(g) is int and 0 <= g <= FULL}


def combine(cases: list[Case], graded: list[dict[str, int]]) -> Grades:
    """Each query's grades over its batches. The expected email is in every
    batch: it takes its lowest grade, or none if any batch left it ungraded."""
    out: Grades = defaultdict(dict)
    own: dict[str, list[int | None]] = defaultdict(list)
    for case, got in zip(cases, graded, strict=True):
        out[case.qid] |= {k: g for k, g in got.items() if k != case.target}
        own[case.qid].append(got.get(case.target))
        if None not in own[case.qid]:
            out[case.qid][case.target] = min(own[case.qid])
        else:
            out[case.qid].pop(case.target, None)
    return dict(out)


# --- the agreed rule ---


def outcome(ranked: list[str], run: Mapping[str, Any], grades: Mapping[str, int]) -> str:
    """One query's outcome for one system: pass, fail, set_aside or ungraded."""
    if evaluate._hit(ranked, run["hits"], DEPTH):
        return "pass"
    own = grades.get(run["target"])
    top = [grades.get(k) for k in ranked[:TOP]]
    if own is not None and own < FULL:
        return "set_aside"
    if own is not None and any(g == FULL and g >= own for g in top):
        return "pass"
    if None in top or (own is None and top):
        return "ungraded"
    return "fail"  # an empty list can't pass, whatever the expected email's grade


def _bounds(low: int, high: int, n: int) -> dict[str, Any] | None:
    """A rate, at least and at most, with a 95% interval around both."""
    if not n:
        return None
    ci = [wilson_ci(low, n)[0], wilson_ci(high, n)[1]]
    return {"n": n, "low": low / n, "high": high / n, "ci": ci}


def score_system(name: str, runs: Mapping[str, Any], grades: Grades) -> dict[str, Any]:
    """One system's figures over one style's queries."""
    n = len(runs)
    got = {qid: outcome(r["lists"][name], r, grades.get(qid, {})) for qid, r in runs.items()}
    count = Counter(got.values())
    hits = {
        k: {qid for qid, r in runs.items() if evaluate._hit(r["lists"][name], r["hits"], k)}
        for k in (TOP, DEPTH)
    }
    passed, unsure = count["pass"], count["ungraded"]
    near = len(hits[TOP]) + passed - len(hits[DEPTH])  # the rule only ever looks at the top 3
    results = at_least = partial = 0
    for qid, r in runs.items():
        g = grades.get(qid, {})
        own = g.get(r["target"])
        if qid in hits[DEPTH] or own is None:
            continue
        seen = [g[k] for k in r["lists"][name] if k in g]
        results += len(seen)
        at_least += sum(x >= own for x in seen)
        partial += seen.count(PARTIAL)
    return {
        "n": n,
        "strict": len(hits[DEPTH]) / n,
        "pass": passed,
        "fail": count["fail"],
        "set_aside": count["set_aside"],
        "ungraded": unsure,
        "as_fails": _bounds(passed, passed + unsure, n),  # the mark uses its low end
        "excluded": _bounds(passed, passed + unsure, n - count["set_aside"]),
        "top3": _bounds(near, near + unsure, n),
        "missed_results": results,
        "at_least_expected": at_least / results if results else None,
        "partial": partial / results if results else None,
    }


def _minus(name: str, runs: Mapping[str, Any], grades: Grades) -> dict[str, list[float]]:
    """A system's passes minus each baseline's, paired by query. A query set
    aside or ungraded is a fail, as in the mark."""

    def passes(system: str) -> list[int]:
        return [
            int(outcome(r["lists"][system], r, grades.get(qid, {})) == "pass")
            for qid, r in runs.items()
        ]

    return {base: list(paired_bootstrap_diff(passes(name), passes(base))) for base in SYSTEMS}


def added_effect(p: Plan, graded: list[dict[str, int]]) -> dict[str, Any]:
    """What the calls added for `chosen` did to queries already graded: each is
    one more chance for the expected email to get a lower grade, or none."""
    n = len(p.cases) - p.added
    first, final = combine(p.cases[:n], graded[:n]), combine(p.cases, graded)
    added = {c.qid for c in p.cases[n:]}
    again = added & set(first)
    lowered = [
        qid
        for qid in again
        if final[qid].get(p.runs[qid]["target"]) != first[qid].get(p.runs[qid]["target"])
    ]
    changed: Counter[str] = Counter()
    for qid in lowered:
        run = p.runs[qid]
        # As it would be if the added call had left the expected email's grade alone.
        kept = {**final[qid], run["target"]: first[qid][run["target"]]}
        for name, keys in run["lists"].items():
            changed[name] += outcome(keys, run, kept) != outcome(keys, run, final[qid])
    return {
        "calls": p.added,
        "queries": len(added),
        "again": len(again),
        "lowered": len(lowered),
        "changed": {name: n for name, n in changed.items() if n},
    }


def _spread(grades: list[int | None]) -> dict[str, int]:
    out = {str(g): grades.count(g) for g in (FULL, PARTIAL, 0)}
    return out | {"ungraded": grades.count(None)}


def _figures(p: Plan, graded: list[dict[str, int]], mine: Mapping[str, Any]) -> dict[str, Any]:
    """The figures of some of the plan's queries, taken together."""
    grades = combine(p.cases, graded)
    calls = [(c, got) for c, got in zip(p.cases, graded, strict=True) if c.qid in mine]
    asked = list(dict.fromkeys(c.qid for c, _ in calls))
    shown = {qid: {k for keys in r["lists"].values() for k in keys} for qid, r in mine.items()}
    # A base call's decoy that `chosen` returned is one of its results.
    decoys = [got.get(c.decoy) for c, got in calls if c.decoy and c.decoy not in shown[c.qid]]
    systems = tuple(next(iter(mine.values()))["lists"])
    return {
        "n": len(mine),
        "asked": len(asked),
        "systems": {name: score_system(name, mine, grades) for name in systems},
        **({f"{CHOSEN}_minus": _minus(CHOSEN, mine, grades)} if CHOSEN in systems else {}),
        "expected": _spread([grades[qid].get(mine[qid]["target"]) for qid in asked]),
        "decoys": _spread(decoys),
    }


def _batched(p: Plan, graded: list[dict[str, int]]) -> dict[str, int]:
    own: dict[str, list[int | None]] = defaultdict(list)
    for case, got in zip(p.cases, graded, strict=True):
        own[case.qid].append(got.get(case.target))
    batched = [v for v in own.values() if len(v) > 1 and None not in v]
    return {"n": len(batched), "differ": sum(len(set(v)) > 1 for v in batched)}


def score_enron(e: Plan, graded: list[dict[str, int]]) -> dict[str, Any]:
    """The Enron queries' own figures, over every style together: with 20 a
    style, a style's own rate would be too uncertain to report."""
    return {
        **_figures(e, graded, e.runs),
        "calls": len(e.cases),
        "reranked": e.reranked,
        "batched": _batched(e, graded),
    }


def score(p: Plan, graded: list[dict[str, int]]) -> dict[str, Any]:
    """The step's result: aggregates only."""
    covered = False
    styles: dict[str, Any] = {}
    for style in STYLES:
        mine = {qid: r for qid, r in p.runs.items() if r["style"] == style}
        if not mine:
            continue
        styles[style] = _figures(p, graded, mine)
        covered = covered or CHOSEN in styles[style]["systems"]
    return {
        "n": len(p.runs),
        "asked": len({c.qid for c in p.cases}),
        "calls": len(p.cases),
        "excerpt": EXCERPT,
        "split": SYSTEMS["split"],
        "reranked": p.reranked,
        "batched": _batched(p, graded),
        **({"added": added_effect(p, graded)} if covered else {}),
        "styles": styles,
    }


# --- the step ---


def grade_top(ctx: Any, stage: str) -> None:
    """Always remade, like judge-top: with every reply saved, that is free."""
    judgetop._need_real(ctx, stage, "grade-top")
    with evaluate.producing(ctx, stage, "grade-top", ctx.cfg.llm) as made:
        p, e = plan(ctx, stage), plan(ctx, stage, enron=True)
        cases = [*p.cases, *e.cases]
        llm = evaluate.llm_for(ctx, stage)
        cost = estimate(llm, cases)
        if not cost["fits"]:
            raise BudgetExceeded(
                f"{stage} grade-top: nothing was asked. Its {cost['to_ask']} calls would cost "
                f"about ${cost['usd']:.2f}; with ${cost['spent']:.2f} already spent, that passes "
                f"the stage's ${cost['cap']:.2f} cap. If the owner agrees to spend more, add "
                "LLM_CAP_USD= to the make command (spike-local only)"
            )
        graded = []
        for i, case in enumerate(cases, 1):
            chain.check(f"grading call {i} of {len(cases)}")  # each reply is saved
            graded.append(read_grades(case, llm.complete(case.prompt, case.cache_key)))
            if i % 10 == 0 or i == len(cases):
                ctx.progress.update(f"grade-top-{stage}", done=i, total=len(cases))
        out = score(p, graded[: len(p.cases)])
        if e.runs:
            out["enron"] = score_enron(e, graded[len(p.cases) :])
        made.save(out)
    print("\n".join(grade_top_lines(out)))


# --- the owner's check, in their own terminal ---

ANSWERS = {"f": "full", "full": "full", "p": "partial", "partial": "partial", "n": "no", "no": "no"}


def _sample(
    cases: list[Case], graded: list[dict[str, int]], seed: int
) -> list[tuple[Case, str, int]]:
    """Up to CHECK_EACH results of each grade, taken from each style in turn,
    then shuffled. Never a control."""
    rng = random.Random(_seed_for(seed, "grade-top-check"))
    out: list[tuple[Case, str, int]] = []
    for grade in (FULL, PARTIAL, 0):
        by_style: dict[str, list[tuple[Case, str, int]]] = defaultdict(list)
        for case, got in zip(cases, graded, strict=True):
            for key in case.candidates:
                if got.get(key) == grade:
                    by_style[case.style].append((case, key, grade))
        for found in by_style.values():
            rng.shuffle(found)
        # Which styles go first is random too: there are fewer turns than styles.
        order = rng.sample(STYLES, len(STYLES))
        taken: list[tuple[Case, str, int]] = []
        while len(taken) < CHECK_EACH and any(by_style.values()):
            taken += [by_style[s].pop() for s in order if by_style[s]]
        out += taken[:CHECK_EACH]
    rng.shuffle(out)
    return out


def _ask(case: Case, text: str, number: int, total: int) -> str:
    show_email(number, total, case.query, text)
    while True:
        ans = input("Does it match the full search, part of it, or no part? [f/p/n] > ")
        if found := ANSWERS.get(ans.strip().lower()):
            return found


def grade_top_check(ctx: Any, stage: str) -> None:
    """The owner grades a sample without seeing the model's grades. Shows
    personal mail: for the owner only. Saves counts only. Enron results aren't
    sampled: it checks the grades of the owner's own searches."""
    judgetop._need_real(ctx, stage, "grade-top-check")
    ctx = judgetop.as_judged(ctx, stage, "grade-top")
    with evaluate.producing(ctx, stage, "grade-top-check", ctx.cfg.llm) as made:
        p, replies = judgetop.replies_to_check(ctx, stage, "grade-top", plan)
        graded = [read_grades(c, r) for c, r in zip(p.cases, replies, strict=True)]
        sample = _sample(p.cases, graded, ctx.cfg.seed)
        print(f"{len(sample)} emails to judge, each for the search shown with it.")
        counts = {str(g): {"full": 0, "partial": 0, "no": 0} for g in (FULL, PARTIAL, 0)}
        for i, (case, key, grade) in enumerate(sample, 1):
            text = email_text(p.docs[key], p.looks[case.qid])
            counts[str(grade)][_ask(case, text, i, len(sample))] += 1
        out = {"counts": counts}
        made.save(out)
    print("\n" + "\n".join(grade_top_check_lines(out)))
