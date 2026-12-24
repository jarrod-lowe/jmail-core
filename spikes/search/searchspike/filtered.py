"""The filtered steps: does a search by meaning with a broad filter work, if it
is split into date windows?

S3 Vectors silently returns only part of the matches of a filtered vector query
once more than about 100 to 300 vectors match (SEARCH-SPIKE-STATUS.md, stage
2a). The workaround tested here splits the filter's date range into windows of
at most WINDOW matching vectors, queries them side by side and merges them by
distance. The boundaries come from match counts, which an app would take from
its database and this step takes from the saved records.

Stage 2a's personal meaning, paraphrase and sender queries are used, lookups
aside, as they never use the vector half. Each gets a date range true of its
target in each of BANDS (matching vectors), the target anywhere inside. Dates
are the only filter: a sender or recipient rarely matches this many messages,
and labels and read state aren't filter metadata in the real design.

Three arms differ only in the vector list: `exact` (scored here from the saved
vectors: the truth), `plain` (one filtered query, as M4 and deep make it) and
`windowed`. Each is merged with the same filtered text list by the chosen
setup's merge, whose first 50 are reranked.

- `filtered` searches and times it: in a build, so the times are in-Region.
- `filtered-rerank` sends the candidates to Oregon: the rerank step's consent,
  cap, ledger and saved scores, and never in a build.
- `filtered-price` prices both. It writes and sends nothing.

It is a result of its own: no verdict or mark reads it. Per-query lists stay in
the spike bucket; results and output are aggregates only.
"""

from __future__ import annotations

import os
import random
import time
from collections import Counter
from collections.abc import Iterable, Mapping
from concurrent.futures import ThreadPoolExecutor
from dataclasses import dataclass
from itertools import groupby
from typing import Any

import numpy as np

from . import chain, chunks, evaluate, judgetop, lineage, rerank, rescore
from .config import S3V_QUERY_PER_M, ConfigError
from .llm import BudgetExceeded
from .metrics import bootstrap_ci, mean, paired_bootstrap_diff, percentile, wilson_ci
from .paths import chunk_vector_key
from .pipeline import CHUNK, STAGE_SETS, _seed_for, _shards, npy_load, read_json_lines
from .report import filtered_lines
from .testsets import is_test_key, is_test_record

BANDS = (100, 300, 1000, 3000)  # vectors each filter matches: at most this, and
MIN_FILL = 0.75  # at least this share of it
QUERIES = {"meaning": 50, "paraphrase": 25, "sender": 25}  # each used in every band
WINDOW = 100  # matching vectors a window: every trial filter up to here was complete
IDS = 50  # messages named in one filter, where one timestamp holds over WINDOW vectors
# All of a window's matches are asked for, so a short reply shows itself, and what
# is merged is exact if every window is complete.
TOP_K = WINDOW
PARALLEL = 16  # queries under way at once for one search, the text query among them
DEPTH = 100  # messages kept of each list, as the deep step keeps
POOL = rerank.POOLS[rerank.CHOSEN_POOL]
ARMS = ("exact", "plain", "windowed")
CUTS = (10, 50)
SAVE_EVERY = 10
PLACES = 6  # distances are compared to this many decimals; ties go by key
DESIGN = {
    "bands": list(BANDS),
    "min_fill": MIN_FILL,
    "queries": QUERIES,
    "window": WINDOW,
    "ids": IDS,
}


# --- windows ---


@dataclass(frozen=True)
class Message:
    """What the app's database would know of a message."""

    date: int
    key: str
    body: int  # body chunks
    subject: int  # 1 if it has a subject vector

    @property
    def vectors(self) -> int:
        return self.body + self.subject


def between(lo: int, hi: int) -> dict[str, Any]:
    return {"date": {"$gte": int(lo), "$lte": int(hi)}}


Window = tuple[dict[str, Any], int]  # a filter, and the vectors it matches


def _one_timestamp(date: int, group: list[Message], size: int) -> list[Window]:
    """One timestamp holding over `size` vectors: no date range can split it, so
    its messages are named, and a message that is itself too long goes by chunk."""
    at = between(date, date)
    out: list[Window] = []
    ids: list[str] = []
    used = 0

    def flush() -> None:
        nonlocal ids, used
        if ids:
            out.append(({"$and": [at, {"msg": {"$in": ids}}]}, used))
        ids, used = [], 0

    for m in group:
        if m.vectors > size:
            first = 0
            while first < m.body:
                extra = m.subject if first == 0 else 0  # the subject vector is chunk 0 too
                last = min(first + size - extra, m.body) - 1
                part = {"chunk": {"$gte": first, "$lte": last}}
                out.append(({"$and": [at, {"msg": m.key}, part]}, last - first + 1 + extra))
                first = last + 1
            continue
        if used + m.vectors > size or len(ids) == IDS:
            flush()
        ids.append(m.key)
        used += m.vectors
    flush()
    return out


def windows(messages: Iterable[Message], lo: int, hi: int, size: int = WINDOW) -> list[Window]:
    """Filters that between them match each vector dated lo to hi once, each at
    most `size`. Date windows meet with no gap, so a message the database hasn't
    counted yet is still searched; timestamps are never cut in two."""
    if size < 2:
        raise ValueError("a window must hold a chunk and its subject vector")
    out: list[Window] = []
    start, used = lo, 0
    ordered = sorted(messages, key=lambda m: (m.date, m.key))
    for date, grouped in groupby(ordered, key=lambda m: m.date):
        group = list(grouped)
        n = sum(m.vectors for m in group)
        if n > size:
            if start < date:
                out.append((between(start, date - 1), used))
            out += _one_timestamp(date, group, size)
            start, used = date + 1, 0
            continue
        if used + n > size:
            out.append((between(start, date - 1), used))
            start, used = date, 0
        used += n
    if start <= hi:
        out.append((between(start, hi), used))
    return out


def pick_range(
    dates: np.ndarray, before: np.ndarray, at: int, size: int, rng: random.Random
) -> tuple[int, int] | None:
    """A date range round timestamp `at` that matches at most `size` vectors, and
    at least MIN_FILL of that; the target is anywhere inside. `before[i]` is the
    vectors dated before the i-th distinct timestamp. None if there isn't one."""
    own = before[at + 1] - before[at]
    if own > size:
        return None
    for _ in range(20):
        first = int(np.searchsorted(before, before[at] - rng.random() * (size - own)))
        last = int(np.searchsorted(before, before[first] + size, side="right")) - 2
        # Against the end of the mail, the range grows the other way.
        first = int(np.searchsorted(before, before[last + 1] - size))
        if first <= at <= last and before[last + 1] - before[first] >= MIN_FILL * size:
            return int(dates[first]), int(dates[last])
    return None


# --- the saved records, and exact search over their vectors ---


class Catalogue:
    """Every message in the index by date: its key, its vector counts, and where
    its vectors are saved. No text is kept."""

    def __init__(self, rows: list[tuple[Message, int, int]], files: list[str]) -> None:
        rows.sort(key=lambda r: (r[0].date, r[0].key))
        self.messages = [m for m, _, _ in rows]
        self.files = files
        self.file = np.array([f for _, f, _ in rows], dtype=np.int64)
        self.row = np.array([r for _, _, r in rows], dtype=np.int64)
        self.dates = np.array([m.date for m in self.messages], dtype=np.int64)
        self.counts = np.array([m.vectors for m in self.messages], dtype=np.int64)
        self.at = {m.key: i for i, m in enumerate(self.messages)}

    def within(self, lo: int, hi: int) -> tuple[int, int]:
        """The messages dated lo to hi, as a slice."""
        first = np.searchsorted(self.dates, lo, side="left")
        return int(first), int(np.searchsorted(self.dates, hi, side="right"))


def catalogue(ctx: Any, stage: str) -> Catalogue:
    corpus = lineage.untracked(ctx.store, "corpus")
    rows: list[tuple[Message, int, int]] = []
    files: list[str] = []
    for s in STAGE_SETS[stage]:
        for shard_key in _shards(corpus, s):
            chain.check("reading the saved records")
            shard = shard_key.rsplit("/", 1)[-1].removesuffix(".jsonl.gz")
            recs = read_json_lines(corpus.get_bytes(shard_key))
            for c in range(0, len(recs), CHUNK):
                part = recs[c : c + CHUNK]
                key = chunk_vector_key(
                    ctx.set_mode(s), ctx.cfg.chunking.scheme, s, shard, c // CHUNK
                )
                lays = corpus.get_json(key.replace(".npy", ".json"))["layouts"]
                files.append(key)
                row = 0
                for r, (body, subject) in zip(part, lays, strict=True):
                    if r.get("date") is not None and not is_test_record(r):
                        m = Message(int(r["date"]), r["key"], body, subject)
                        rows.append((m, len(files) - 1, row))
                    row += body + subject
    return Catalogue(rows, files)


class Exact:
    """The saved vectors of some messages only (a build has 4 GiB), scored here."""

    def __init__(self, ctx: Any, cat: Catalogue, slices: Iterable[tuple[int, int]]) -> None:
        self.cat = cat
        want = np.zeros(len(cat.messages), dtype=bool)
        for a, b in slices:
            want[a:b] = True
        self.wanted = np.flatnonzero(want)
        counts = cat.counts[self.wanted]
        self.starts = np.concatenate([[0], np.cumsum(counts)[:-1]]).astype(np.int64)
        corpus = lineage.untracked(ctx.store, "corpus")
        found: np.ndarray | None = None
        for f in np.unique(cat.file[self.wanted]):
            chain.check("reading the saved vectors")
            arr = npy_load(corpus.get_bytes(cat.files[f]))
            if found is None:
                found = np.empty((int(counts.sum()), arr.shape[1]), dtype=np.float32)
            for j in np.flatnonzero(cat.file[self.wanted] == f):
                at, row, n = self.starts[j], cat.row[self.wanted[j]], counts[j]
                found[at : at + n] = arr[row : row + n]
        assert found is not None, "no messages to score"
        self.vectors = found
        self.norms = np.linalg.norm(found, axis=1)

    def distances(self, vector: list[float], within: tuple[int, int]) -> dict[str, float]:
        """Each message's cosine distance: its nearest vector's."""
        q = np.array(vector, dtype=np.float32)
        a, b = within
        first = int(np.searchsorted(self.wanted, a))
        starts = self.starts[first : first + b - a]
        end = self.starts[first + b - a] if first + b - a < len(self.starts) else len(self.vectors)
        rows = slice(starts[0], end)
        near = 1 - self.vectors[rows] @ q / (self.norms[rows] * np.linalg.norm(q))
        best = np.minimum.reduceat(near, starts - starts[0])
        return {self.cat.messages[a + i].key: float(d) for i, d in enumerate(best)}


def nearest(distances: Mapping[str, float]) -> list[str]:
    """Messages by distance, nearest first."""
    return sorted(distances, key=lambda k: (round(distances[k], PLACES), k))


def recall(found: list[str], truth: Mapping[str, float], k: int) -> float:
    """The share of the true first k in `found`'s first k. A message exactly as
    near as the k-th counts too, so a tie is never a miss."""
    k_true = min(k, len(truth))
    worst = sorted(truth.values())[k_true - 1] + 10**-PLACES
    return sum(truth.get(key, np.inf) <= worst for key in found[:k]) / k_true


# --- the plan: which queries, with which filters ---


def _need(ctx: Any, stage: str, step: str) -> None:
    if stage == "stage1":
        raise ConfigError(f"{step} tests stage 2's index: add STAGE=stage2a")
    if ctx.mode(stage) != "real":
        raise ConfigError(f"{stage} {step} needs real vectors: synthetic ones rank nothing")


def _queries(ctx: Any, stage: str) -> dict[str, dict[str, Any]]:
    """The stage's personal queries of the styles used, by run id, lookups aside."""
    return {
        evaluate.run_id(q): q
        for q in evaluate.known_items(ctx, stage, ctx.cfg.llm)
        if evaluate.is_personal(q) and q["style"] in QUERIES and not rescore.is_lookup(q["query"])
    }


def make_plan(ctx: Any, stage: str, cat: Catalogue) -> dict[str, Any]:
    """Every search the step makes. The same queries are in every band."""
    dates, first = np.unique(cat.dates, return_index=True)
    before = np.concatenate([[0], np.cumsum(cat.counts)])[np.append(first, len(cat.dates))]
    eligible: dict[str, list[list[dict[str, Any]]]] = {s: [] for s in QUERIES}
    skipped = 0
    for rid, q in sorted(_queries(ctx, stage).items()):
        i = cat.at.get(q["target"])
        ranges = [
            None
            if i is None
            else pick_range(
                dates,
                before,
                int(np.searchsorted(dates, cat.dates[i])),
                band,
                random.Random(_seed_for(ctx.cfg.seed, "filtered", rid, band)),
            )
            for band in BANDS
        ]
        if any(r is None for r in ranges):
            skipped += 1
            continue
        cases = []
        for band, (lo, hi) in zip(BANDS, ranges, strict=True):  # type: ignore[misc]
            a, b = cat.within(lo, hi)
            split = windows(cat.messages[a:b], lo, hi)
            cases.append(
                {
                    "run": rid,
                    "style": q["style"],
                    "band": band,
                    "lo": lo,
                    "hi": hi,
                    "messages": b - a,
                    "vectors": int(cat.counts[a:b].sum()),
                    "windows": [list(w) for w in split],
                }
            )
        eligible[q["style"]].append(cases)
    rng = random.Random(_seed_for(ctx.cfg.seed, "filtered queries"))
    chosen: list[list[dict[str, Any]]] = []
    spare: list[list[dict[str, Any]]] = []
    for style, n in QUERIES.items():
        order = rng.sample(eligible[style], len(eligible[style]))
        chosen += order[:n]
        spare += order[n:]
    # A style with too few leaves its places to the others.
    chosen += rng.sample(spare, min(len(spare), sum(QUERIES.values()) - len(chosen)))
    if not chosen:
        raise ConfigError(f"{stage}: no query's target fits a filter of every size")
    return {"design": DESIGN, "skipped": skipped, "cases": [c for cs in chosen for c in cs]}


def case_id(case: Mapping[str, Any]) -> str:
    """A run's address: the query, its filter, and how it was split and asked."""
    return evaluate._digest(
        case["run"], *map(str, (case["lo"], case["hi"], case["windows"], TOP_K, DEPTH))
    )


def saved_plan(ctx: Any, stage: str) -> dict[str, Any] | None:
    found = evaluate.read(ctx, stage, "filtered-plan", ctx.cfg.llm)
    return found if found and found["design"] == DESIGN else None


def _saved_runs(ctx: Any, stage: str) -> dict[str, Any]:
    key = evaluate.artifact_key(ctx, stage, "filtered-runs")
    return ctx.store.get_json(key) if ctx.store.exists(key) else {}


# --- the searches ---


def windowed(
    search: Any, pool: ThreadPoolExecutor, query: str, vector: list[float], case: Mapping[str, Any]
) -> dict[str, Any]:
    """The filtered text query and every window side by side, merged."""

    def one(flt: dict[str, Any]) -> list[dict[str, Any]]:
        chain.check("a window's search")
        return search.idx.query(vector=vector, flt=flt, top_k=TOP_K, distance=True)[0]

    whole = between(case["lo"], case["hi"])
    t0 = time.perf_counter()
    asked = pool.submit(search.run, "text", query, flt=whole, top_k=DEPTH)
    parts = [pool.submit(one, flt) for flt, _ in case["windows"]]
    text = asked.result()
    best: dict[str, float] = {}
    full = 0
    for part, (_, expected) in zip(parts, case["windows"], strict=True):
        got = part.result()
        full += len(got) >= expected
        for r in got:
            key = chunks.message_key(r["key"])
            best[key] = min(best.get(key, np.inf), r["distance"])
    keys = nearest(best)
    return {"keys": keys, "text": text, "seconds": time.perf_counter() - t0, "full": full}


def _own(keys: list[str]) -> list[str]:
    return [k for k in keys if not is_test_key(k)][:DEPTH]


def search_case(
    search: Any, pool: ThreadPoolExecutor, exact: Exact, case: Mapping[str, Any], query: str
) -> dict[str, Any]:
    vector, embed_s = search.vector(query)
    whole = between(case["lo"], case["hi"])
    got: dict[str, Any] = {}
    arms = {
        "plain": lambda: search.run("vector", query, flt=whole, top_k=DEPTH),
        "windowed": lambda: windowed(search, pool, query, vector, case),
    }
    # Either may warm the index for the other, so neither always goes first.
    for arm in random.Random(case_id(case)).sample(sorted(arms), len(arms)):
        got[arm] = arms[arm]()
    truth = exact.distances(vector, exact.cat.within(case["lo"], case["hi"]))
    lists = {
        "exact": nearest(truth)[:DEPTH],
        "plain": _own(got["plain"]["keys"]),
        "windowed": _own(got["windowed"]["keys"]),
    }
    text = got["windowed"]["text"]
    return {
        "text": _own(text["keys"]),
        **lists,
        "recall": {
            arm: {str(k): recall(lists[arm], truth, k) for k in CUTS}
            for arm in ("plain", "windowed")
        },
        "full": got["windowed"]["full"],
        "queries": {
            "plain": got["plain"]["rounds"] + text["rounds"],
            "windowed": len(case["windows"]) + text["rounds"],
        },
        # Embedding, then the searches side by side: the slower one counts.
        "seconds": {
            "plain": embed_s + max(got["plain"]["s3v"], text["s3v"]),
            "windowed": embed_s + got["windowed"]["seconds"],
        },
        "in_build": bool(os.environ.get("CODEBUILD_BUILD_ID")),
    }


def search_all(
    ctx: Any,
    stage: str,
    cases: list[dict[str, Any]],
    queries: Mapping[str, dict[str, Any]],
    cat: Catalogue | None,
) -> dict[str, Any]:
    """Each case's run, by case id: the saved ones, and the rest searched one
    search at a time, so that the times are one user's."""
    runs = _saved_runs(ctx, stage)
    todo = [c for c in cases if case_id(c) not in runs]
    if not todo:
        return runs
    cat = cat or catalogue(ctx, stage)
    exact = Exact(ctx, cat, [cat.within(c["lo"], c["hi"]) for c in todo])
    search = evaluate.Searcher(ctx)

    def save() -> None:
        ctx.store.put_json(evaluate.artifact_key(ctx, stage, "filtered-runs"), runs)
        ctx.progress.update(f"filtered-{stage}", done=len(runs), total=len(cases))

    with ThreadPoolExecutor(PARALLEL) as pool:
        for i, case in enumerate(todo, 1):
            try:
                chain.check(f"filtered search {i} of {len(todo)}")
                query = queries[case["run"]]["query"]
                runs[case_id(case)] = search_case(search, pool, exact, case, query)
            except chain.Deadline:
                save()  # the next build carries on from here
                raise
            if i % SAVE_EVERY == 0 or i == len(todo):
                save()
    return runs


# --- scoring ---


def merged(run: Mapping[str, Any], arm: str) -> list[str]:
    """What the reranker is given: the chosen setup's merge of text and this arm."""
    return rerank.candidates({"text": run["text"], "vector": run[arm]})[:POOL]


def _right(q: Mapping[str, Any]) -> set[str]:
    return {*q["hits"], q["target"]}


def _found(hits: Mapping[str, list[int]], seed: int) -> dict[str, Any]:
    """Each arm's rate, and the windowed arm against the others, paired."""
    n = len(hits["exact"])
    pairs = list(zip(hits["exact"], hits["windowed"], strict=True))
    lost = sum(e > w for e, w in pairs)
    return {
        "n": n,
        "found": {arm: {"rate": sum(v) / n, "ci": list(wilson_ci(sum(v), n))}
                  for arm, v in hits.items()},
        "lost": {"n": lost, "rate": lost / n, "ci": list(wilson_ci(lost, n))},
        "gained": sum(w > e for e, w in pairs),
        "windowed_minus": {
            arm: list(paired_bootstrap_diff(hits["windowed"], hits[arm], seed=seed))
            for arm in ("exact", "plain")
        },
    }  # fmt: skip


def _spread(values: list[float]) -> dict[str, Any]:
    return {
        "n": len(values),
        "mean": mean(values),
        "p50": percentile(values, 50),
        "p95": percentile(values, 95),
        "max": max(values),
    }


def score(
    cases: list[dict[str, Any]],
    runs: Mapping[str, Any],
    queries: Mapping[str, dict[str, Any]],
    seed: int,
) -> dict[str, Any]:
    """The search part's result: aggregates only."""
    out: dict[str, Any] = {}
    for band in BANDS:
        mine = [(c, runs[case_id(c)]) for c in cases if c["band"] == band]
        hits = {
            arm: [
                evaluate._hit(merged(r, arm), _right(queries[c["run"]]), 10) for c, r in mine
            ]
            for arm in ARMS
        }  # fmt: skip
        split = [len(c["windows"]) for c, _ in mine]
        recalls = {
            arm: {
                str(k): {"mean": mean(v), "ci": list(bootstrap_ci(v, seed=seed))}
                for k in CUTS
                for v in [[r["recall"][arm][str(k)] for _, r in mine]]
            }
            for arm in ("plain", "windowed")
        }
        out[str(band)] = _found(hits, seed) | {
            "vectors": _spread([c["vectors"] for c, _ in mine]),
            "messages": _spread([c["messages"] for c, _ in mine]),
            "windows": _spread(split),
            "windows_full": sum(r["full"] for _, r in mine) / sum(split),
            "recall": recalls,
            "queries": {
                a: _spread([r["queries"][a] for _, r in mine]) for a in ("plain", "windowed")
            },
            "seconds": {
                a: _spread([r["seconds"][a] for _, r in mine]) for a in ("plain", "windowed")
            },
            "in_build": all(r["in_build"] for _, r in mine),
        }
    styles = Counter(c["style"] for c in cases if c["band"] == BANDS[0])
    return {"styles": dict(styles), "window": WINDOW, "parallel": PARALLEL, "bands": out}


def filtered(ctx: Any, stage: str) -> None:
    """The search part. Always re-scored; only searches not yet saved are made."""
    _need(ctx, stage, "filtered")
    llm = ctx.cfg.llm
    cat = None
    if saved_plan(ctx, stage) is None:
        with evaluate.producing(ctx, stage, "filtered-plan", llm) as made:
            _queries(ctx, stage)  # refused here if they are stale, before a long read
            cat = catalogue(ctx, stage)
            made.save(make_plan(ctx, stage, cat))
    with evaluate.producing(ctx, stage, "filtered", llm) as made:
        plan = saved_plan(ctx, stage)
        assert plan is not None, "the plan was just saved"
        queries = _queries(ctx, stage)
        runs = search_all(ctx, stage, plan["cases"], queries, cat)
        out = score(plan["cases"], runs, queries, ctx.cfg.seed)
        out["skipped"] = plan["skipped"]
        made.save(out)
    print("\n".join(filtered_lines(out)))


# --- reranking, in Oregon ---


@dataclass(frozen=True)
class Asked:
    """One case's request: the first 50 of all three arms together. The model
    scores each document against the query, so one request serves every arm, as
    the rerank step's 100 documents served its first 50."""

    case: dict[str, Any]
    query: dict[str, Any]
    pools: dict[str, list[str]]  # arm -> its candidates still in the index
    request: rerank.Case


def requests(ctx: Any, stage: str) -> list[Asked]:
    """Every request, from the saved searches. Reads only."""
    plan = saved_plan(ctx, stage)
    runs = _saved_runs(ctx, stage)
    queries = _queries(ctx, stage)
    cases = plan["cases"] if plan else []
    if not cases or any(case_id(c) not in runs for c in cases):
        raise evaluate.Incomplete(
            f"{stage}: the filtered searches aren't all saved. Run filtered first: "
            + lineage.step_command(stage, "filtered", ctx.cfg.llm, ctx.mode(stage))
        )
    pools = [{arm: merged(runs[case_id(c)], arm) for arm in ARMS} for c in cases]
    unions = [list(dict.fromkeys(k for arm in ARMS for k in p[arm])) for p in pools]
    wanted = list(dict.fromkeys(k for u in unions for k in u))
    docs = judgetop.fetch(ctx, wanted, rerank.DOC_CHARS)
    return [
        Asked(
            c,
            queries[c["run"]],
            {arm: [k for k in keys if k in docs] for arm, keys in p.items()},
            rerank.make_case(case_id(c), queries[c["run"]]["query"], u, docs),
        )
        for c, p, u in zip(cases, pools, unions, strict=True)
    ]


def _distinct(asked: list[Asked]) -> list[rerank.Case]:
    """Two filters can give the same request: it is sent once."""
    return list({a.request.digest: a.request for a in asked}.values())


def score_reranked(
    asked: list[Asked], replies: Mapping[str, dict[str, Any]], seed: int
) -> dict[str, Any]:
    bands: dict[str, Any] = {}
    for band in BANDS:
        mine = [a for a in asked if a.case["band"] == band]
        hits = {
            arm: [
                evaluate._hit(
                    rerank.reorder(a.pools[arm], replies[a.request.qid]["scores"]),
                    _right(a.query),
                    10,
                )
                for a in mine
            ]
            for arm in ARMS
        }
        bands[str(band)] = _found(hits, seed)
    sent = {a.request.digest: replies[a.request.qid]["seconds"] for a in asked if a.request.keys}
    return {
        "model": rerank.MODEL,
        "region": rerank.REGION,
        "requests": len(sent),
        "units": sum(r.units for r in _distinct(asked)),
        "documents": _spread([len(a.request.keys) for a in asked]),
        "dropped": sum(a.request.dropped for a in asked),
        "latency": rerank._times(list(sent.values())),
        "bands": bands,
    }


def filtered_rerank(ctx: Any, stage: str) -> None:
    rerank.need_consent(step="filtered")
    _need(ctx, stage, "filtered-rerank")
    with evaluate.producing(ctx, stage, "filtered-rerank", ctx.cfg.llm) as made:
        asked = requests(ctx, stage)
        cost = rerank.estimate(ctx, stage, _distinct(asked))
        if not cost["fits"]:
            raise BudgetExceeded(
                f"{stage} filtered-rerank: nothing was sent. Its {cost['to_ask']} requests would "
                f"cost about ${cost['usd']:.2f}; with ${cost['spent']:.2f} already spent on "
                f"reranking, that passes the ${cost['cap']:.2f} cap. {rerank._RAISE}"
            )
        replies: dict[str, dict[str, Any]] = {}
        for i, a in enumerate(asked, 1):
            chain.check(f"reranking filtered search {i} of {len(asked)}")
            case = a.request
            found = rerank.saved(ctx, stage, case) if case.keys else rerank.UNASKED
            replies[case.qid] = found or rerank.ask(ctx, stage, case)
            if i % 10 == 0 or i == len(asked):
                ctx.progress.update(f"filtered-rerank-{stage}", done=i, total=len(asked))
        out = score_reranked(asked, replies, ctx.cfg.seed)
        searched = evaluate.read(ctx, stage, "filtered", ctx.cfg.llm)
        made.save(out)
    assert searched is not None, "producing refuses a stale one"
    print("\n".join(filtered_lines(searched, out)))
    ledger = rerank.read_ledger(ctx, stage)
    print(
        f"\nReranking has cost ${ledger['usd']:.2f} in all: {ledger['units']} search units, "
        f"{ledger['requests']} requests"
    )


# --- the price ---


def filtered_price(ctx: Any, stage: str) -> dict[str, Any]:
    """Price both parts. Nothing is sent to Oregon or searched, and no write.
    The rerank price is exact once `filtered` has saved its searches; before
    that it is a range, as the candidates aren't known."""
    _need(ctx, stage, "filtered-price")
    # Never saved: `producing` is here for its refusal of stale inputs.
    with evaluate.producing(ctx, stage, "filtered", ctx.cfg.llm):
        _queries(ctx, stage)
        plan = saved_plan(ctx, stage) or make_plan(ctx, stage, catalogue(ctx, stage))
        cases = plan["cases"]
        runs = _saved_runs(ctx, stage)
        todo = [c for c in cases if case_id(c) not in runs]
        split = sum(len(c["windows"]) for c in todo)
        most = split + len(todo) * (1 + chunks.MAX_ROUNDS)
        ledger = rerank.read_ledger(ctx, stage)
        out: dict[str, Any] = {
            "searches": len(cases),
            "to_search": len(todo),
            "windows": split,
            "queries": [split + 2 * len(todo), most],
            "queries_usd": most * S3V_QUERY_PER_M / 1e6,
            "exact": not todo,
        }
        if todo:
            likely = len(cases)
            unit = rerank.DOCS_PER_UNIT
            units = [-(-min(len(ARMS) * POOL, c["messages"]) // unit) for c in cases]
            out |= {"units": [likely, sum(units)], "spent": ledger["usd"]}
        else:
            out |= rerank.estimate(ctx, stage, _distinct(requests(ctx, stage)))
    n = len({c["run"] for c in cases})
    print(
        f"filtered on {stage}: priced only, nothing searched, sent or written\n"
        f"- searches: {len(cases)} ({n} queries, each with filters matching up to "
        f"{', '.join(f'{b:,}' for b in BANDS)} vectors), {len(todo)} still to make\n"
        f"- S3 Vectors queries for them: {out['queries'][0]:,} to {most:,} ({split:,} of them "
        f"date windows): at most ${out['queries_usd']:.2f} at ${S3V_QUERY_PER_M:.2f} a million. "
        "Any charge for data scanned, and one short Titan embedding a query, are extra and not "
        "counted here"
    )
    if todo:
        low, high = (u * rerank.USD_PER_UNIT for u in out["units"])
        print(
            f"- reranking (filtered-rerank): {len(cases)} requests, one a search for every arm "
            f"together, at ${rerank.USD_PER_UNIT:.3f} for each 100 documents: about ${low:.2f}, "
            f"at most ${high:.2f}. Run this again after filtered for the exact price\n"
            f"- spent on reranking so far: ${out['spent']:.2f} of a "
            f"${ctx.cfg.rerank_cap_usd:.2f} cap"
        )
        return out
    print(
        f"- reranking (filtered-rerank): {out['requests']} requests, {out['to_ask']} to ask, "
        f"{out['documents']:,} email excerpts, {out['units']} search units at "
        f"${rerank.USD_PER_UNIT:.3f}: ${out['usd']:.2f}\n"
        f"- spent on reranking so far: ${out['spent']:.2f} of a ${out['cap']:.2f} cap; about "
        f"${out['spent'] + out['usd']:.2f} after\n"
        + (
            "- it fits"
            if out["fits"]
            else f"- IT DOES NOT FIT: filtered-rerank would refuse to start. {rerank._RAISE}"
        )
    )
    return out
