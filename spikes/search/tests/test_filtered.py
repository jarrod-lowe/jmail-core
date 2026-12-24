"""The filtered steps: date windows that cover a filter exactly, a fake S3 Vectors
that silently returns part of a broad filter's matches (as the real one does),
the price, the owner's agreement, and results that are aggregates only."""

import json
import random
import re
import threading

import numpy as np
import pytest
from hypothesis import given, settings
from hypothesis import strategies as st

from searchspike import chain, cli, evaluate, filtered, lineage, paths, report, rerank
from searchspike.chunks import message_key, vector_key
from searchspike.config import ConfigError
from searchspike.filtered import Message
from searchspike.llm import BudgetExceeded
from searchspike.pipeline import Ctx, gz_json_lines, npy_bytes
from tests import world
from tests.test_deadline_loops import AfterChecks
from tests.test_evaluate import _ctx, save

H55 = world.H55
STAGE = "stage2a"
OREGON = f"bedrock-runtime@{rerank.REGION}"
DAY = 86_400
WORDS = world.WORDS


# --- windows ---


def _matches(flt, md):
    """S3 Vectors' filter rules, as far as the step uses them."""
    for key, value in flt.items():
        if key == "$and":
            if not all(_matches(f, md) for f in value):
                return False
            continue
        have = md.get(key)
        ops = value if isinstance(value, dict) else {"$eq": value}
        for op, want in ops.items():
            ok = {
                "$eq": lambda h, w: h == w,
                "$in": lambda h, w: h in w,
                "$nin": lambda h, w: h not in w,
                "$gte": lambda h, w: h >= w,
                "$lte": lambda h, w: h <= w,
            }[op]
            if not ok(have, want):
                return False
    return True


def _vectors(messages):
    """Each vector's metadata, as chunks.entries gives it."""
    out = []
    for m in messages:
        out += [{"msg": m.key, "date": m.date, "chunk": i} for i in range(m.body)]
        out += [{"msg": m.key, "date": m.date, "chunk": 0}] * m.subject
    return out


MESSAGES = st.lists(
    st.tuples(st.integers(0, 12), st.integers(1, 30), st.integers(0, 1)), max_size=40
).map(lambda rows: [Message(100 + d, f"m{i}", b, s) for i, (d, b, s) in enumerate(rows)])


@settings(max_examples=150, deadline=None)
@given(MESSAGES, st.integers(2, 25))
def test_windows_hold_every_vector_once_and_none_holds_too_many(messages, size):
    """Shared timestamps, and messages longer than a window, included."""
    split = filtered.windows(messages, 100, 112, size)
    vectors = _vectors(messages)
    seen = [[_matches(flt, v) for v in vectors] for flt, _ in split]
    assert all(sum(col) == 1 for col in zip(*seen, strict=True))
    assert [sum(row) for row in seen] == [n for _, n in split]
    assert all(n <= size for _, n in split)


@settings(max_examples=100, deadline=None)
@given(MESSAGES, st.integers(2, 25))
def test_date_windows_leave_no_gap_for_a_message_not_yet_counted(messages, size):
    split = filtered.windows(messages, 100, 112, size)
    by_date = {}
    for m in messages:
        by_date[m.date] = by_date.get(m.date, 0) + m.vectors
    for date in range(100, 113):
        whole = [f for f, _ in split if "date" in f and _matches(f, {"date": date})]
        assert len(whole) == (0 if by_date.get(date, 0) > size else 1), date


def test_windows_are_filled_as_far_as_whole_timestamps_allow():
    messages = [Message(i, f"m{i}", 1, 1) for i in range(500)]
    split = filtered.windows(messages, 0, 499)
    assert [n for _, n in split] == [100] * 10


def test_a_crowded_timestamp_is_split_by_message_and_a_long_message_by_chunk():
    crowd = [Message(5, f"m{i}", 1, 0) for i in range(120)]
    split = filtered.windows([*crowd, Message(5, "z-long", 150, 1), Message(6, "n", 1, 0)], 5, 6)
    assert [n for _, n in split] == [50, 50, 100, 51, 20, 1]
    named = [f["$and"][1]["msg"]["$in"] for f, _ in split if "$in" in str(f)]
    assert max(map(len, named)) <= filtered.IDS


@pytest.mark.parametrize("size", [100, 300, 1000])
def test_a_range_holds_the_target_anywhere_and_about_the_size_asked(size):
    rng = random.Random(1)
    counts = [rng.randrange(1, 8) for _ in range(1500)]
    dates, before = np.arange(1500) * 10, np.concatenate([[0], np.cumsum(counts)])
    places = []
    for at in (0, 3, 700, 1498, 1499):
        for _ in range(60):
            lo, hi = filtered.pick_range(dates, before, at, size, rng)
            n = sum(c for d, c in zip(dates, counts, strict=True) if lo <= d <= hi)
            assert lo <= at * 10 <= hi and filtered.MIN_FILL * size <= n <= size
            if at == 700:
                places.append((at * 10 - lo) / (hi - lo))
    assert min(places) < 0.2 and max(places) > 0.8 and 0.35 < sum(places) / 60 < 0.65


def test_no_range_where_the_targets_own_timestamp_is_too_crowded():
    dates, before = np.arange(3), np.array([0, 5, 300, 305])
    assert filtered.pick_range(dates, before, 1, 100, random.Random(0)) is None


def test_recall_counts_a_tie_with_the_last_place_and_nothing_outside_the_filter():
    truth = {"a": 0.1, "b": 0.2, "c": 0.2, "d": 0.5}
    assert filtered.recall(["a", "c"], truth, 2) == 1
    assert filtered.recall(["a", "d"], truth, 2) == 0.5
    assert filtered.recall(["a", "outside"], truth, 2) == 0.5
    assert filtered.recall(["d", "c", "b", "a"], truth, 10) == 1  # all there are


# --- a world whose engine truncates ---


class Engine:
    """S3 Vectors for one index. A vector query whose filter matches more than
    `complete` vectors silently ranks only a third of them."""

    def __init__(self, vectors, complete=200):
        self.md = [md for _, md, _ in vectors]
        self.keys = [k for k, _, _ in vectors]
        self.data = np.array([v for _, _, v in vectors])
        self.dates = np.array([md["date"] for md in self.md])
        self.by_key = dict(zip(self.keys, self.md, strict=True))
        self.complete = complete
        self.asked = []  # each query's arguments
        self.now, self.most, self.lock = 0, 0, threading.Lock()

    def query_vectors(self, topK, filter=None, queryVector=None, queryTexts=None, **kw):
        with self.lock:
            self.asked.append({"filter": filter, "topK": topK, "vector": bool(queryVector), **kw})
            self.now += 1
            self.most = max(self.most, self.now)
        try:
            return self._answer(topK, filter, queryVector, queryTexts, kw)
        finally:
            with self.lock:
                self.now -= 1

    def _answer(self, topK, flt, queryVector, queryTexts, kw):
        ok = [i for i in range(len(self.md)) if _matches(flt, self.md[i])] if flt else []
        if queryVector:
            if len(ok) > self.complete:
                ok = [i for i in ok if i % 3 == 0]
            near = 1 - self.data[ok] @ np.array(queryVector["float32"])
            best = [ok[i] for i in np.argsort(near)][:topK]
            dist = dict(zip(ok, near.tolist(), strict=True))
            extra = (lambda i: {"distance": dist[i]}) if kw.get("returnDistance") else lambda i: {}
            return {"vectors": [{"key": self.keys[i], **extra(i)} for i in best]}
        words = set(queryTexts[0]["text"].lower().split())
        docs = [i for i in ok if "body_en" in self.md[i]]
        score = {i: len(words & set(self.md[i]["body_en"].split())) for i in docs}
        ranked = sorted((i for i in docs if score[i]), key=lambda i: -score[i])
        return {"vectors": [{"key": self.keys[i]} for i in ranked[:topK]]}

    def get_vectors(self, keys, **kw):
        return {"vectors": [{"key": k, "metadata": self.by_key[k]} for k in keys]}


class Embedder:
    """Titan: each query lies near its target's first vector."""

    def __init__(self, near):
        self.near = near
        self.asked = []

    def embed(self, text):
        self.asked.append(text)
        return self.near[text].tolist()


def _unit(v):
    return v / np.linalg.norm(v, axis=-1, keepdims=True)


STYLES = ("meaning", "paraphrase", "sender")
NUMBERS = ("one", "two", "three", "four", "five", "six")
TARGETS = [300, 900, 1500, 1800, 2100, 2399]


def _corpus(ctx):
    """2,400 personal messages over years, 300 of Enron, and one crowded hour."""
    rng = np.random.default_rng(3)
    vectors, first = [], {}
    for s, n in (("jmap", 2400), ("needles", 5), ("enron-a", 300)):
        recs, lays, rows = [], [], []
        for i in range(n):
            crowded = s == "jmap" and 1200 <= i < 1290  # 180 vectors at one timestamp
            r = {
                "key": f"{s}:{i}",
                "set": s,
                "subject": f"{WORDS[i % 10]} SECRET {i}",
                "from": f"person{i % 5}@example.com",
                "body": f"{WORDS[i % 10]} {WORDS[(i // 10) % 10]} private{i}",
                "date": 1_600_000_000 + (1200 if crowded else i) * DAY - 7 * (s != "jmap"),
            }
            if s == "enron-a":
                r["date"] -= 7000 * DAY
            lay = [1 + (i % 7 == 0), 1]
            vecs = _unit(rng.normal(size=(sum(lay), 16))).astype(np.float32)
            recs.append(r)
            lays.append(lay)
            rows.append(vecs)
            first[r["key"]] = vecs[0]
            for suffix, v in zip([*range(lay[0]), "subject"], vecs, strict=True):
                md = {
                    "msg": r["key"],
                    "date": r["date"],
                    "chunk": 0 if suffix == "subject" else suffix,
                }
                if suffix == 0:
                    md |= {"subject": r["subject"], "body_en": r["body"], "from": r["from"]}
                vectors.append((vector_key(r["key"], suffix), md, v))
        ctx.store.put_bytes(f"parsed/{s}/shard-00000.jsonl.gz", gz_json_lines(recs))
        for c in range(0, n, 500):
            k = paths.chunk_vector_key("real", ctx.cfg.chunking.scheme, s, "shard-00000", c // 500)
            ctx.store.put_bytes(k, npy_bytes(np.concatenate(rows[c : c + 500])))
            ctx.store.put_json(k.replace(".npy", ".json"), {"layouts": lays[c : c + 500]})
    return vectors, first


_CORPUS = {}


@pytest.fixture
def ctx(monkeypatch):
    if not _CORPUS:
        made = _ctx("real", llm=H55)
        _CORPUS["vectors"], _CORPUS["first"] = _corpus(made)
        _CORPUS["data"] = dict(made.store.data)
    ctx = _ctx("real", llm=H55)
    ctx.store.data.update(_CORPUS["data"])
    first = _CORPUS["first"]
    rng = np.random.default_rng(9)
    queries, near = [], {}
    for n, t in enumerate(TARGETS):
        # The word is shared with one message in ten: text alone can't find it.
        text = f"about the {WORDS[t % 10]} thing number {NUMBERS[n]}"
        key = f"jmap:{t}"
        near[text] = _unit(first[key] + rng.normal(size=16) * 0.12)
        style = STYLES[n % 3]
        queries.append({"set": "jmap", "target": key, "style": style, "query": text, "hits": [key]})
    lookup = {**queries[0], "target": "jmap:77", "query": "sender person0@example.com"}
    keyword = {**queries[0], "target": "jmap:78", "query": "garden", "style": "keyword"}
    sets = {"items": [*queries, lookup, keyword]}
    save(ctx, "stage1", "personal-queries", sets, H55)
    save(ctx, "stage1", "topup-done", {"styles": []}, H55)
    save(ctx, STAGE, "topup-done", {"styles": []}, H55)
    ctx.store.put_json(paths.model_key("real", STAGE), {"llm": H55})
    ctx._clients["s3vectors"] = Engine(_CORPUS["vectors"])
    ctx._clients["embedder"] = Embedder(near)
    ctx._clients[OREGON] = world.FakeRerank()
    monkeypatch.setenv(rerank.CONSENT, "1")
    monkeypatch.delenv("CODEBUILD_BUILD_ID", raising=False)
    monkeypatch.setitem(report.FILTERED_MARKS, "min_n", len(TARGETS))
    return ctx


def _in_a_build(monkeypatch):
    monkeypatch.setenv("CODEBUILD_BUILD_ID", "b:1")


def _search(ctx, monkeypatch):
    with monkeypatch.context() as mp:
        _in_a_build(mp)
        filtered.filtered(ctx, STAGE)


def _read(ctx, name="filtered"):
    return evaluate.read(ctx, STAGE, name, H55)


def _engine(ctx):
    return ctx._clients["s3vectors"]


def _seen(ctx):
    return ctx._clients[OREGON].seen


# --- the searches ---


def test_one_broad_filter_loses_matches_and_windows_do_not(ctx, monkeypatch):
    _search(ctx, monkeypatch)
    out = _read(ctx)
    assert list(out["bands"]) == ["100", "300", "1000", "3000"]
    for band, d in out["bands"].items():
        assert d["n"] == len(TARGETS)
        assert d["windows_full"] == 1
        assert [d["recall"]["windowed"][k]["mean"] for k in ("10", "50")] == [1, 1]
        assert d["found"]["windowed"] == d["found"]["exact"] and d["lost"]["n"] == 0
        plain = d["recall"]["plain"]["10"]["mean"]
        assert plain == 1 if band == "100" else plain < 0.6
    big = out["bands"]["1000"]
    assert big["vectors"]["mean"] > 900 and 10 <= big["windows"]["mean"] <= 14
    assert big["found"]["exact"]["rate"] > big["found"]["plain"]["rate"]


def test_the_filters_are_true_of_their_targets_and_the_same_queries_fill_each_size(ctx):
    plan = filtered.make_plan(ctx, STAGE, filtered.catalogue(ctx, STAGE))
    queries = {evaluate.run_id(q): q for q in evaluate.known_items(ctx, STAGE, H55)}
    dates = {md["msg"]: md["date"] for md in _engine(ctx).md}
    used = {}
    for c in plan["cases"]:
        q = queries[c["run"]]
        assert q["style"] in filtered.QUERIES and "@" not in q["query"]  # no lookup
        assert c["lo"] <= dates[q["target"]] <= c["hi"]
        assert c["vectors"] == sum(c["lo"] <= d <= c["hi"] for d in _engine(ctx).dates)
        used.setdefault(c["band"], set()).add(c["run"])
    assert set(used) == set(filtered.BANDS) and len({frozenset(v) for v in used.values()}) == 1
    # The crowded timestamp is inside some range, so windows by message id are used.
    assert any("$and" in w[0] for c in plan["cases"] for w in c["windows"])


def test_windows_are_asked_side_by_side_within_the_limit(ctx, monkeypatch):
    _search(ctx, monkeypatch)
    assert 1 < _engine(ctx).most <= filtered.PARALLEL
    windows = [a for a in _engine(ctx).asked if a.get("returnDistance")]
    assert {a["topK"] for a in windows} == {filtered.WINDOW}


def test_a_rerun_searches_nothing_and_saves_the_same(ctx, monkeypatch):
    _search(ctx, monkeypatch)
    before, asked = dict(ctx.store.data), len(_engine(ctx).asked)
    monkeypatch.setattr(filtered, "catalogue", lambda *a: pytest.fail("read the corpus"))
    monkeypatch.setattr(evaluate, "Searcher", lambda ctx: pytest.fail("searched"))
    _search(ctx, monkeypatch)
    assert len(_engine(ctx).asked) == asked
    changed = {k for k, v in ctx.store.data.items() if before.get(k) != v}
    assert not {k for k in changed if not k.startswith("state/")}


def test_a_run_cut_by_the_deadline_resumes_and_searches_only_the_rest(ctx, monkeypatch):
    _in_a_build(monkeypatch)
    with chain.working_to(AfterChecks(150)), pytest.raises(chain.Deadline):
        filtered.filtered(ctx, STAGE)
    kept = ctx.store.get_json(evaluate.artifact_key(ctx, STAGE, "filtered-runs"))
    assert 0 < len(kept) < len(TARGETS) * 4 and _read(ctx) is None
    made = []
    real = filtered.search_case
    monkeypatch.setattr(filtered, "search_case", lambda *a: made.append(1) or real(*a))
    filtered.filtered(ctx, STAGE)
    assert len(made) == len(TARGETS) * 4 - len(kept)
    runs = ctx.store.get_json(evaluate.artifact_key(ctx, STAGE, "filtered-runs"))
    assert all(runs[k] == v for k, v in kept.items())


def test_only_the_vectors_that_match_a_filter_are_kept_in_memory(ctx):
    cat = filtered.catalogue(ctx, STAGE)
    a, b = cat.within(1_600_000_000, 1_600_000_000 + 20 * DAY)
    exact = filtered.Exact(ctx, cat, [(a, b), (a + 100, b + 100)])
    assert len(exact.vectors) == cat.counts[a:b].sum() + cat.counts[a + 100 : b + 100].sum()
    q = _CORPUS["first"][cat.messages[a + 103].key]
    got = exact.distances(q.tolist(), (a + 100, b + 100))
    assert filtered.nearest(got)[0] == cat.messages[a + 103].key
    assert len(got) == b - a


# --- the marks ---


def test_the_marks_are_the_ones_fixed_before_the_run():
    assert report.FILTERED_MARKS == {
        "bands": (100, 300, 1000),
        "recall10": 0.95,
        "lost": 0.02,
        "p95": 1.2,
        "min_n": 80,
    }
    assert set(report.FILTERED_MARKS["bands"]) < set(filtered.BANDS)
    assert sum(filtered.QUERIES.values()) == 100


def _met(ctx):
    return [m for _, _, m in report.filtered_marks(_read(ctx), _read(ctx, "filtered-rerank"))]


def test_the_marks_need_the_reranked_lists_and_times_from_a_build(ctx, monkeypatch):
    filtered.filtered(ctx, STAGE)
    assert _met(ctx) == [True, None, None]  # timed here, not in-Region
    ctx.store.delete(evaluate.artifact_key(ctx, STAGE, "filtered-runs"))
    _search(ctx, monkeypatch)
    assert _met(ctx) == [True, None, True]
    filtered.filtered_rerank(ctx, STAGE)
    assert _met(ctx) == [True, True, True]


def test_a_miss_in_one_size_misses_the_mark_but_not_in_the_largest(ctx, monkeypatch):
    _search(ctx, monkeypatch)
    m = _read(ctx)
    m["bands"]["3000"]["recall"]["windowed"]["10"]["mean"] = 0.1
    m["bands"]["3000"]["seconds"]["windowed"]["p95"] = 9
    assert [x for _, _, x in report.filtered_marks(m)] == [True, None, True]
    m["bands"]["300"]["recall"]["windowed"]["10"]["mean"] = 0.94
    assert [x for _, _, x in report.filtered_marks(m)] == [False, None, True]
    assert "The windows MISS a mark" in "\n".join(report.filtered_lines(m))
    m["bands"]["1000"]["n"] = 1  # too few to judge
    assert [x for _, _, x in report.filtered_marks(m)] == [False, None, None]


def test_windows_the_engine_does_not_return_in_full_are_seen_and_miss_the_mark(ctx, monkeypatch):
    _engine(ctx).complete = 60  # less than a window
    _search(ctx, monkeypatch)
    d = _read(ctx)["bands"]["1000"]
    assert d["windows_full"] < 0.5 and d["recall"]["windowed"]["10"]["mean"] < 0.95
    assert _met(ctx)[0] is False


# --- reranking ---


def test_reranking_asks_once_a_search_for_every_arm_and_a_rerun_asks_nothing(ctx, monkeypatch):
    _search(ctx, monkeypatch)
    filtered.filtered_rerank(ctx, STAGE)
    asked = len(_seen(ctx))
    assert asked == len({json.dumps(b) for b in _seen(ctx)}) <= len(TARGETS) * 4
    out = _read(ctx, "filtered-rerank")
    assert out["requests"] == asked == out["latency"]["n"]
    for d in out["bands"].values():
        assert d["found"]["windowed"] == d["found"]["exact"] and d["lost"]["n"] == 0
    monkeypatch.setattr(rerank, "ask", lambda *a: pytest.fail("asked again"))
    filtered.filtered_rerank(ctx, STAGE)


def test_an_email_only_exact_search_finds_counts_as_lost():
    got = filtered._found({"exact": [1, 1, 0, 0], "plain": [0] * 4, "windowed": [1, 0, 1, 0]}, 0)
    assert (got["lost"]["n"], got["lost"]["rate"], got["gained"]) == (1, 0.25, 1)
    assert got["windowed_minus"]["exact"][0] == 0 and got["windowed_minus"]["plain"][0] == 0.5


@pytest.mark.parametrize("why", ["no agreement", "a build"])
def test_reranking_refuses_without_the_owners_agreement_and_in_a_build(ctx, monkeypatch, why):
    if why == "a build":
        _in_a_build(monkeypatch)
    else:
        monkeypatch.delenv(rerank.CONSENT)
    before = dict(ctx.store.data)
    with pytest.raises(ConfigError, match=r"never runs in a build|STEP=filtered-price"):
        filtered.filtered_rerank(ctx, STAGE)
    assert not _seen(ctx) and ctx.store.data == before


def test_the_cli_refuses_before_it_makes_any_client(monkeypatch, capsys):
    monkeypatch.delenv(rerank.CONSENT, raising=False)
    monkeypatch.setattr(cli, "build_ctx", lambda *a: pytest.fail("a session"))
    with pytest.raises(SystemExit) as exc:
        cli.main(["filtered-rerank", "--stage", STAGE])
    assert exc.value.code == 2 and "nothing was sent" in capsys.readouterr().err


def test_the_search_part_calls_no_other_region_and_no_claude(ctx, monkeypatch):
    made = []
    real = Ctx.client
    monkeypatch.setattr(
        Ctx,
        "client",
        lambda s, name, region=None: made.append((name, region)) or real(s, name, region),
    )
    monkeypatch.delenv(rerank.CONSENT)  # it needs no agreement
    _search(ctx, monkeypatch)
    assert set(made) == {("s3vectors", None)}


def test_it_refuses_to_pass_the_cap_before_sending_anything(ctx, monkeypatch):
    _search(ctx, monkeypatch)
    ledger = {"requests": 1, "units": 1, "usd": 0.98}
    ctx.store.put_json(rerank.ledger_key(ctx, STAGE), ledger)
    with pytest.raises(BudgetExceeded, match=r"nothing was sent.*RERANK_CAP_USD="):
        filtered.filtered_rerank(ctx, STAGE)
    assert not _seen(ctx)


# --- the price ---


def test_the_price_before_the_search_is_a_range_and_writes_nothing(ctx, monkeypatch, capsys):
    before = dict(ctx.store.data)
    got = filtered.filtered_price(ctx, STAGE)
    assert ctx.store.data == before and not _engine(ctx).asked and not _seen(ctx)
    assert not got["exact"] and got["to_search"] == len(TARGETS) * 4
    assert "priced only, nothing searched, sent or written" in capsys.readouterr().out
    low, high = got["queries"]
    _search(ctx, monkeypatch)
    assert low <= len(_engine(ctx).asked) <= high
    filtered.filtered_rerank(ctx, STAGE)
    assert got["units"][0] <= rerank.read_ledger(ctx, STAGE)["units"] <= got["units"][1]


def test_the_price_after_the_search_is_exactly_what_is_sent(ctx, monkeypatch):
    _search(ctx, monkeypatch)
    monkeypatch.delenv(rerank.CONSENT)  # pricing sends nothing
    before = dict(ctx.store.data)
    got = filtered.filtered_price(ctx, STAGE)
    assert ctx.store.data == before and not _seen(ctx)
    assert got["exact"] and got["queries"] == [0, 0]
    monkeypatch.setenv(rerank.CONSENT, "1")
    filtered.filtered_rerank(ctx, STAGE)
    assert len(_seen(ctx)) == got["to_ask"]
    assert sum(len(b["documents"]) for b in _seen(ctx)) == got["documents"]
    ledger = rerank.read_ledger(ctx, STAGE)
    assert (ledger["units"], ledger["usd"]) == (got["units"], pytest.approx(got["usd"]))
    assert filtered.filtered_price(ctx, STAGE)["to_ask"] == 0


def test_the_cli_prices_with_no_progress_record_and_no_local_mirror(ctx, monkeypatch):
    seen = {}
    monkeypatch.setattr(cli, "build_ctx", lambda args, stage: seen.update(vars(args)) or ctx)
    before = dict(ctx.store.data)
    cli.main(["filtered-price", "--stage", STAGE, "--cache", "data"])
    assert seen["cache"] is None and ctx.store.data == before


# --- lineage, and what is shown ---


def test_every_result_records_what_it_read_and_goes_stale_with_it(ctx, monkeypatch):
    logged = world.LoggingStore()
    logged.data = ctx.store.data
    ctx.store = logged
    _search(ctx, monkeypatch)
    filtered.filtered_rerank(ctx, STAGE)
    names = ("filtered-plan", "filtered", "filtered-rerank")
    queries = evaluate.artifact_key(ctx, "stage1", "personal-queries")
    runs = evaluate.artifact_key(ctx, STAGE, "filtered-runs")
    stamps = {n: _read(ctx, n)[lineage.FIELD]["inputs"] for n in names}
    for name, inputs in stamps.items():
        key = evaluate.artifact_key(ctx, STAGE, name)
        read = {k for k, active, why in logged.log if key in active and why is None and k != key}
        assert set(inputs) == read, name
    assert all(queries in s for s in stamps.values())
    assert runs in stamps["filtered"] and runs in stamps["filtered-rerank"]
    assert evaluate.artifact_key(ctx, STAGE, "filtered") in stamps["filtered-rerank"]
    assert not any(k.startswith(("parsed/", "vectors/")) for s in stamps.values() for k in s)
    ctx.store.put_json(queries, {**ctx.store.get_json(queries), "more": 1})
    assert all(evaluate.stale(ctx, STAGE, n, H55) for n in names)
    with pytest.raises(evaluate.Stale):
        filtered.filtered_rerank(ctx, STAGE)


def test_reranking_refuses_before_the_searches_are_finished(ctx, monkeypatch):
    with pytest.raises(evaluate.Incomplete, match="make spike-run STEP=filtered STAGE=stage2a"):
        filtered.filtered_rerank(ctx, STAGE)
    with chain.working_to(AfterChecks(150)), pytest.raises(chain.Deadline):
        filtered.filtered(ctx, STAGE)
    with pytest.raises(evaluate.Incomplete, match="make spike-run STEP=filtered STAGE=stage2a"):
        filtered.filtered_rerank(ctx, STAGE)
    assert not _seen(ctx)


def test_it_makes_nothing_else_stale_and_touches_no_other_steps_work(ctx, monkeypatch):
    save(ctx, STAGE, "deep", {}, H55)
    save(ctx, STAGE, "rerank", {}, H55)
    evaluate.report(ctx, STAGE)
    before = dict(ctx.store.data)
    _search(ctx, monkeypatch)
    filtered.filtered_rerank(ctx, STAGE)
    for name in ("deep", "rerank"):  # the report is remade every run, and reads the new results
        assert evaluate.stale(ctx, STAGE, name, H55) is None, name
    changed = {k for k, v in ctx.store.data.items() if before.get(k) != v}
    named = {evaluate.artifact_key(ctx, STAGE, a.name) for a in lineage.ARTIFACTS
             if a.name.startswith("filtered")}  # fmt: skip
    rest = {k for k in changed - named if not k.startswith("rerank-cache/")}
    assert rest <= {rerank.ledger_key(ctx, STAGE), "state/progress.json"}


def test_the_report_shows_it_apart_and_the_verdict_stands(ctx, monkeypatch):
    evaluate.report(ctx, STAGE)
    verdict = _read(ctx, "report")
    _search(ctx, monkeypatch)
    evaluate.report(ctx, STAGE)
    md = ctx.store.get_bytes(evaluate._res(ctx, STAGE, "report.md")).decode()
    assert "## Filtered search in date windows (a result of its own, not a verdict" in md
    assert "Not every mark is measured yet" in md and "Not reranked yet" in md
    filtered.filtered_rerank(ctx, STAGE)
    evaluate.report(ctx, STAGE)
    md = ctx.store.get_bytes(evaluate._res(ctx, STAGE, "report.md")).decode()
    assert "The windows meet every mark" in md and "neither the verdict above nor M2's" in md
    after = _read(ctx, "report")
    assert (after["verdict"], after["reasons"]) == (verdict["verdict"], verdict["reasons"])


def test_results_and_output_hold_no_query_key_or_text(ctx, monkeypatch, capsys):
    filtered.filtered_price(ctx, STAGE)
    _search(ctx, monkeypatch)
    filtered.filtered_price(ctx, STAGE)
    filtered.filtered_rerank(ctx, STAGE)
    shown = capsys.readouterr().out
    for name in ("filtered", "filtered-rerank"):
        body = _read(ctx, name)
        del body[lineage.FIELD]
        shown += json.dumps(body)
    for word in ("jmap:", "SECRET", "private", "about the", "example.com"):
        assert word not in shown, word
    assert not re.search(r"(?<![\d.])1[67]\d{8}(?![\d.])", shown)  # nor a date
    assert message_key("a#0") == "a"


@pytest.mark.parametrize("step", ["filtered", "filtered_rerank", "filtered_price"])
def test_stage_1_and_synthetic_vectors_are_refused(ctx, step):
    with pytest.raises(ConfigError, match="STAGE=stage2a"):
        getattr(filtered, step)(ctx, "stage1")
    synthetic = _ctx("synthetic", llm=H55)
    with pytest.raises(ConfigError, match="real"):
        getattr(filtered, step)(synthetic, STAGE)
