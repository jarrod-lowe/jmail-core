"""Every long loop stops at the deadline between units of work, with its
progress saved, and a rerun (the successor build) carries on from there."""

import dataclasses
import io
import json

import pytest

from searchspike import aws, chain, evaluate, paths, pipeline
from searchspike.checkpoint import MemoryStore, Progress, run_units
from searchspike.llm import Llm
from tests import world
from tests.test_evaluate import _ctx

T0 = 1_800_000_000.0


class AfterChecks(chain.Clock):
    """A deadline that passes after `n` checks: one per unit of work."""

    def __init__(self, n):
        super().__init__(deadline=float("inf"), budget_s=37 * 60)
        self.left = n

    def passed(self):
        self.left -= 1
        return self.left < 0


class FakeTime:
    def __init__(self, t=T0):
        self.t = t

    def now(self):
        return self.t

    def sleep(self, s):
        self.t += s


def at(t, deadline, budget=37 * 60):
    return chain.Clock(deadline=deadline, budget_s=budget, now=t.now, sleep=t.sleep)


def progress(ctx):
    return Progress(ctx.store)._load()


# --- corpus steps ---


def test_run_units_stops_between_units():
    store = MemoryStore()
    units = [(f"u{i}", lambda i=i: str(i).encode()) for i in range(5)]
    with chain.working_to(AfterChecks(2)), pytest.raises(chain.Deadline):
        run_units(store, units)
    assert store.list("u") == ["u0", "u1"]
    assert run_units(store, units) == {"done": 3, "skipped": 2}


class FakeEmbedder:
    def __init__(self):
        self.tokens = self.shortened = 0

    def embed(self, text):
        self.tokens += 1
        return [1.0] * 4


def _parsed(ctx, set_name, n):
    recs = [{"key": f"{set_name}:{i}", "embed_text": f"text {i}"} for i in range(n)]
    ctx.store.put_bytes(f"parsed/{set_name}/shard-00000.jsonl.gz", pipeline.gz_json_lines(recs))


def test_embed_stops_between_chunks_and_resumes(monkeypatch):
    monkeypatch.setattr(pipeline, "CHUNK", 2)
    ctx = _ctx("real")
    ctx._clients["embedder"] = FakeEmbedder()
    _parsed(ctx, "jmap", 6)
    _parsed(ctx, "needles", 1)
    with chain.working_to(AfterChecks(1)), pytest.raises(chain.Deadline):
        pipeline.embed(ctx, "stage1")
    keys = [k for k in ctx.store.list(paths.vector_prefix("real", "jmap")) if k.endswith(".npy")]
    assert len(keys) == 1
    assert progress(ctx)["embed-jmap"]["done"] == 2
    assert not progress(ctx)["embed-jmap"].get("finished")
    pipeline.embed(ctx, "stage1")
    assert progress(ctx)["embed-jmap"]["finished"]
    assert ctx._clients["embedder"].tokens == 7  # no chunk embedded twice


class FakeIndex:
    def __init__(self):
        self.puts = 0

    def put_records(self, recs, vecs):
        self.puts += 1
        return aws.PutStats(seconds=0.1, bytes=10, calls=1)


def test_load_stops_between_chunks_and_resumes(monkeypatch):
    monkeypatch.setattr(pipeline, "CHUNK", 2)
    ctx = _ctx("real")
    ctx._clients["embedder"] = FakeEmbedder()
    _parsed(ctx, "jmap", 6)
    _parsed(ctx, "needles", 1)
    pipeline.embed(ctx, "stage1")
    idx = FakeIndex()
    monkeypatch.setattr(pipeline.Ctx, "index", lambda self: idx)
    with chain.working_to(AfterChecks(2)), pytest.raises(chain.Deadline):
        pipeline.load(ctx, "stage1")
    assert idx.puts == 2
    assert progress(ctx)["load-stage1"]["done"] == 4
    pipeline.load(ctx, "stage1")
    assert idx.puts == 4 and progress(ctx)["load-stage1"]["finished"]


class FakeDynamo:
    def __init__(self, pages):
        self.pages = pages
        self.calls = 0

    def query(self, **kw):
        n = kw.get("ExclusiveStartKey", {}).get("n", 0)
        self.calls += 1
        resp = {"Items": [{"emailId": {"S": f"e{n}"}, "blobId": {"S": f"b{n}"}}]}
        if n + 1 < self.pages:
            resp["LastEvaluatedKey"] = {"n": n + 1}
        return resp


def test_extract_stops_between_pages_with_its_cursor_saved():
    ctx = _ctx("real")
    ctx.store.put_json("state/jmap-account.json", {"account": "a"})
    ddb = FakeDynamo(4)
    ctx._clients["dynamodb"] = ddb
    with chain.working_to(AfterChecks(2)), pytest.raises(chain.Deadline):
        pipeline.extract_jmap(ctx)
    assert len(ctx.store.list("raw/jmap/items-")) == 2
    assert ctx.store.get_json("state/cursor-jmap-items.json")["page"] == 2


def test_parse_enron_stops_at_a_shard_boundary(monkeypatch):
    monkeypatch.setattr(pipeline, "SHARD", 2)
    monkeypatch.setattr(pipeline, "enron_split", lambda ctx: {"enron-a": ["m"]})
    monkeypatch.setattr(pipeline, "_local_enron", lambda ctx: None)
    raw = b"From: a@example.com\r\nSubject: hi\r\n\r\nbody\r\n"
    monkeypatch.setattr(
        pipeline,
        "iter_maildir_tar",
        lambda path, mailboxes: (("m", "inbox", f"maildir/m/inbox/{i}", raw) for i in range(5)),
    )
    ctx = _ctx("real")
    with chain.working_to(AfterChecks(0)), pytest.raises(chain.Deadline):
        pipeline.parse_enron(ctx, "enron-a")  # stops once shard 0 is saved
    assert ctx.store.list("parsed/enron-a/") == ["parsed/enron-a/shard-00000.jsonl.gz"]
    pipeline.parse_enron(ctx, "enron-a")
    assert len(ctx.store.list("parsed/enron-a/")) == 3


class BuildingIndex:
    def get_index(self, **kw):
        return {
            "index": {
                "metadataConfiguration": {"textSearchConfigurations": [{"status": "BUILDING"}]}
            }
        }


def test_waiting_for_an_index_stops_at_the_deadline():
    t = FakeTime()
    idx = aws.S3VIndex(BuildingIndex(), "v", "i")
    with chain.working_to(at(t, T0 + 65)), pytest.raises(chain.Deadline):
        idx.wait_active()
    assert T0 + 65 <= t.t < T0 + 100  # slept in 20 s steps, not six hours


# --- model calls and searches ---


class FakeBedrock:
    def __init__(self):
        self.calls = 0

    def invoke_model(self, **kw):
        self.calls += 1
        out = {"content": [{"type": "text", "text": "ok"}], "usage": {}}
        return {"body": io.BytesIO(json.dumps(out).encode())}


def test_a_model_call_is_not_started_after_the_deadline_but_a_saved_reply_is_reused():
    store, bedrock = MemoryStore(), FakeBedrock()
    llm = Llm(bedrock, "au.x", store, "state/ledger.json", 1, 1, 3.0)
    llm.complete("p", cache_key="a")
    with chain.working_to(AfterChecks(0)):
        assert llm.complete("p", cache_key="a") == "ok"
        with pytest.raises(chain.Deadline):
            llm.complete("p", cache_key="b")
    assert bedrock.calls == 1


def test_a_search_is_not_started_after_the_deadline():
    s = evaluate.Searcher.__new__(evaluate.Searcher)
    s.idx = s.embedder = None
    s.cache = {}
    with chain.working_to(AfterChecks(0)), pytest.raises(chain.Deadline):
        s.run("text", "invoice")


# --- evaluation steps, in the offline world ---


def test_gen_queries_stops_between_model_calls_and_keeps_its_replies(monkeypatch):
    ctx = world.make(monkeypatch)
    with chain.working_to(AfterChecks(4)), pytest.raises(chain.Deadline):
        evaluate.gen_queries(ctx, "stage1")
    replies = len(ctx.store.list("llm-cache/"))
    assert replies >= 3
    assert progress(ctx)["gen-queries-stage1"]["done"] >= 1
    evaluate.gen_queries(ctx, "stage1")  # the successor: earlier replies are reused
    assert evaluate.read(ctx, "stage1", "personal-queries", world.H55)


def test_bench_stops_between_phases_and_queries_keeping_m4_runs(monkeypatch):
    ctx = world.make(monkeypatch)
    evaluate.gen_queries(ctx, "stage1")
    with chain.working_to(AfterChecks(6)), pytest.raises(chain.Deadline):
        evaluate.bench(ctx, "stage1")  # m1, m2, m3 and m4, then two M4 queries
    for name in ("m1", "m2", "m3"):
        assert evaluate.read(ctx, "stage1", name, world.H55) is not None
    assert evaluate.read(ctx, "stage1", "m4", world.H55) is None
    runs = ctx.store.get_json(paths.queries_key("real", "stage1", "m4-runs.json"))
    assert len(runs) == 2
    assert progress(ctx)["bench-stage1"]["done"] == "m3"
    evaluate.bench(ctx, "stage1")
    assert evaluate.read(ctx, "stage1", "m7", world.H55) is not None


def test_bench_checks_before_m6_and_m7(monkeypatch):
    ctx = world.make(monkeypatch)
    evaluate.gen_queries(ctx, "stage1")
    evaluate.bench(ctx, "stage1")
    ran = []
    monkeypatch.setattr(evaluate, "run_label_test", lambda i, s: ran.append("m6") or {})
    for name in ("m6", "m7"):
        ctx.store.delete(paths.results_key("real", "stage1", f"{name}.json"))
    with chain.working_to(AfterChecks(0)), pytest.raises(chain.Deadline):
        evaluate.bench(ctx, "stage1")
    assert not ran


def test_judge_stops_between_topics_keeping_their_grades(monkeypatch):
    ctx = world.make(monkeypatch)
    evaluate.gen_queries(ctx, "stage1")
    evaluate.bench(ctx, "stage1")
    assert len(evaluate.topic_sets(ctx, "stage1", world.H55)[0]) == 3
    # One check a topic: model calls are checked on their own (above).
    monkeypatch.setattr(
        evaluate, "grade_pool", lambda llm, q, pool, docs, seed, known: ({k: 1.0 for k in pool}, 0)
    )
    with chain.working_to(AfterChecks(2)), pytest.raises(chain.Deadline):
        evaluate.judge(ctx, "stage1")
    assert ctx.store.list(
        paths.grades_prefix("real", world.H55)
    )  # (the fake's topics share a query)
    assert progress(ctx)["judge-stage1"]["done"] == 2
    evaluate.judge(ctx, "stage1")
    assert evaluate.read(ctx, "stage1", "topics", world.H55) is not None


# --- cold probes ---


def _cold_ctx(monkeypatch, probes=2):
    ctx = world.make(monkeypatch)
    evaluate.gen_queries(ctx, "stage1")
    ctx.cfg = dataclasses.replace(ctx.cfg, cold_probes=probes, cold_sleep_s=35 * 60)
    return ctx


def test_a_cold_probe_that_cant_fit_is_not_started(monkeypatch):
    ctx = _cold_ctx(monkeypatch)
    search = evaluate.Searcher(ctx)
    search.calls_left = 0  # any query would raise
    t = FakeTime(T0 + 10 * 60)
    with chain.working_to(at(t, T0 + 37 * 60)), pytest.raises(chain.Deadline):
        evaluate.cold(ctx, "stage1")
    key = paths.results_key("real", "stage1", "cold.json")
    data = ctx.store.get_json(key)
    assert data["probes"] == []
    assert data["idle_since"] == T0 + 10 * 60  # the idle carries on into the next build
    assert t.t == T0 + 37 * 60  # it idled out the rest of this build
    assert progress(ctx)["cold-stage1"]["idle_s"] == 27 * 60


def test_cold_idle_carries_across_builds(monkeypatch):
    ctx = _cold_ctx(monkeypatch)
    t = FakeTime(T0 + 10 * 60)
    with chain.working_to(at(t, T0 + 37 * 60)), pytest.raises(chain.Deadline):
        evaluate.cold(ctx, "stage1")
    # The successor starts 5 minutes later and reaches cold 3 minutes in:
    # 35 minutes idle already, so it probes at once, then can't fit the next.
    t.t = T0 + 45 * 60
    start = T0 + 42 * 60
    with chain.working_to(at(t, start + 37 * 60)), pytest.raises(chain.Deadline):
        evaluate.cold(ctx, "stage1")
    data = ctx.store.get_json(paths.results_key("real", "stage1", "cold.json"))
    assert [p["at"] for p in data["probes"]] == [int(T0 + 45 * 60)]
    assert progress(ctx)["cold-stage1"]["done"] == 1
    # The next build, 35 minutes after that probe, takes the second and finishes.
    t.t = T0 + 45 * 60 + 35 * 60
    with chain.working_to(at(t, t.t + 30 * 60)):
        evaluate.cold(ctx, "stage1")
    assert evaluate.read(ctx, "stage1", "cold", None)["cold_p95_e2e"] is not None


def test_a_cold_probe_that_could_never_fit_a_build_fails_loudly(monkeypatch):
    ctx = _cold_ctx(monkeypatch)
    t = FakeTime()
    with chain.working_to(at(t, T0 + 60, budget=60)), pytest.raises(chain.ChainError):
        evaluate.cold(ctx, "stage1")


def test_without_a_deadline_cold_sleeps_then_probes(monkeypatch):
    ctx = _cold_ctx(monkeypatch, probes=1)
    slept = []
    monkeypatch.setattr(chain.time, "sleep", slept.append)
    evaluate.cold(ctx, "stage1")
    assert slept and slept[0] == pytest.approx(35 * 60, abs=2)


def test_m9_cut_while_backfilling_adds_the_field_once(monkeypatch):
    ctx = world.make(monkeypatch, vectors="synthetic")
    idx = ctx.index()
    added, waits = [], []
    monkeypatch.setattr(idx, "update_metadata_configuration", lambda **kw: added.append(kw))

    def wait_active():
        waits.append(1)
        if len(waits) == 1:
            raise chain.Deadline("cut while the field backfills")
        return 5.0

    monkeypatch.setattr(idx, "wait_active", wait_active)
    with pytest.raises(chain.Deadline):
        evaluate.m9_backfill(ctx, "stage2a")
    assert "waiting_s" in progress(ctx)["m9-stage2a"]  # a long backfill isn't "no progress"
    out = evaluate.m9_backfill(ctx, "stage2a")
    assert len(added) == 1 and out["building_to_active_s"] == 5.0
