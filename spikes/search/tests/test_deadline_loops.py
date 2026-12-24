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


def build(work, clock):
    """One build of a run: what it tells the state machine comes next."""
    return chain.run(work, clock, echo=lambda s: None)


class VectorsApi:
    """S3 Vectors for one index: its text fields are BUILDING until `active`."""

    def __init__(self, fields=("subject",), active=False, fail=0):
        self.fields = list(fields)
        self.active = active
        self.fail = fail  # update requests to refuse first
        self.created = self.updates = 0

    def list_indexes(self, **kw):
        return {"indexes": [{"indexName": "spike-main"}] if self.created else []}

    def create_index(self, **kw):
        self.created += 1

    def get_index(self, **kw):
        status = "ACTIVE" if self.active else "BUILDING"
        confs = [{"metadataKey": k, "status": status} for k in self.fields]
        return {"index": {"metadataConfiguration": {"textSearchConfigurations": confs}}}

    def update_metadata_configuration(self, **kw):
        if self.fail:
            self.fail -= 1
            raise RuntimeError("ServiceUnavailable")
        self.updates += 1
        self.fields += [c["metadataKey"] for c in kw["add"]["textSearchConfigurations"]]
        self.active = False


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

    def put_messages(self, recs, layouts, vecs):
        assert sum(map(sum, layouts)) == len(vecs)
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


def _shards(ctx, set_name, sizes):
    i = 0
    for n, size in enumerate(sizes):
        recs = [{"key": f"{set_name}:{i + j}", "embed_text": "t"} for j in range(size)]
        key = f"parsed/{set_name}/shard-{n:05d}.jsonl.gz"
        ctx.store.put_bytes(key, pipeline.gz_json_lines(recs))
        i += size


def test_embed_and_load_resume_without_rereading_completed_shards(monkeypatch):
    monkeypatch.setattr(pipeline, "CHUNK", 2)
    ctx = _ctx("real")
    ctx.store = world.LoggingStore()
    ctx._clients["embedder"] = FakeEmbedder()
    _shards(ctx, "jmap", [4, 4, 3])
    _shards(ctx, "needles", [1])
    idx = FakeIndex()
    monkeypatch.setattr(pipeline.Ctx, "index", lambda self: idx)
    for step, checks in ((pipeline.embed, 4), (pipeline.load, 4)):
        with chain.working_to(AfterChecks(checks)), pytest.raises(chain.Deadline):
            step(ctx, "stage1")  # shards 0 and 1 done
        ctx.store.log.clear()
        step(ctx, "stage1")
        for done in ("shard-00000", "shard-00001"):
            assert _touches(ctx.store, f"parsed/jmap/{done}.jsonl.gz") == 0, step
        chunks = [k for k, *_ in ctx.store.log if "/chunk-" in k]
        assert not [k for k in chunks if "jmap/shard-00000" in k or "jmap/shard-00001" in k]
        # The rest are checked against one listing: a chunk's output is read
        # only as it is written (a build's first write is compared), not before.
        assert len(chunks) == len(set(chunks)), chunks
    assert ctx._clients["embedder"].tokens == 12 and idx.puts == 7
    assert progress(ctx)["load-stage1"]["done"] == 12


def _loading(monkeypatch, n):
    monkeypatch.setattr(pipeline, "CHUNK", 2)
    ctx = _ctx("real")
    ctx._clients["embedder"] = FakeEmbedder()
    _parsed(ctx, "jmap", n)
    pipeline.embed(ctx, "stage1")
    idx = FakeIndex()
    monkeypatch.setattr(pipeline.Ctx, "index", lambda self: idx)
    return ctx, idx


def test_builds_that_each_load_as_many_records_all_progress(monkeypatch):
    ctx, idx = _loading(monkeypatch, 10)  # five chunks: two a build
    for n in (0, 1):
        assert build(lambda: pipeline.load(ctx, "stage1"), AfterChecks(2)) == chain.CONTINUE
        assert progress(ctx)["load-stage1"]["done"] == 4 * (n + 1)  # all so far
    assert idx.puts == 4


def test_rerunning_a_finished_load_or_create_is_not_progress(monkeypatch):
    ctx, idx = _loading(monkeypatch, 4)
    pipeline.load(ctx, "stage1")
    api = VectorsApi(active=True)
    monkeypatch.setattr(pipeline.Ctx, "index", lambda self: aws.S3VIndex(api, "v", "spike-main"))
    pipeline.create(ctx)
    work = chain.Work()
    with chain.counting(work):
        monkeypatch.setattr(pipeline.Ctx, "index", lambda self: idx)
        pipeline.embed(ctx, "stage1")
        pipeline.load(ctx, "stage1")
        monkeypatch.setattr(
            pipeline.Ctx, "index", lambda self: aws.S3VIndex(api, "v", "spike-main")
        )
        pipeline.create(ctx)
    assert not work.advanced, work.first
    assert api.created == 1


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


class FakeArchive:
    """The Enron archive's mailbox messages, counting the ones read."""

    def __init__(self, n, names=None):
        self.names = names or [f"maildir/m/inbox/{i}" for i in range(n)]
        self.read = self.walks = 0

    def __call__(self, path, mailboxes, skip=0):
        self.walks += 1
        raw = b"From: a@example.com\r\nSubject: hi\r\n\r\nbody\r\n"
        for i, name in enumerate(self.names):
            if i < skip:
                yield "m", "inbox", name, None
            else:
                self.read += 1
                yield "m", "inbox", name, raw


def _enron(monkeypatch, n=5):
    monkeypatch.setattr(pipeline, "SHARD", 2)
    monkeypatch.setattr(pipeline, "enron_split", lambda ctx: {"enron-a": ["m"]})
    monkeypatch.setattr(pipeline, "_local_enron", lambda ctx: None)
    archive = FakeArchive(n)
    monkeypatch.setattr(pipeline, "iter_maildir_tar", archive)
    ctx = _ctx("real")
    ctx.store = world.LoggingStore()
    return ctx, archive


def _touches(store, key):
    return sum(1 for k, *_ in store.log if k == key)


def test_parse_enron_stops_at_a_shard_boundary(monkeypatch):
    ctx, _ = _enron(monkeypatch)
    with chain.working_to(AfterChecks(0)), pytest.raises(chain.Deadline):
        pipeline.parse_enron(ctx, "enron-a")  # stops once shard 0 is saved
    assert ctx.store.list("parsed/enron-a/") == ["parsed/enron-a/shard-00000.jsonl.gz"]
    pipeline.parse_enron(ctx, "enron-a")
    assert len(ctx.store.list("parsed/enron-a/")) == 3


def test_parse_enron_resumes_past_completed_shards_without_touching_them(monkeypatch):
    ctx, archive = _enron(monkeypatch, n=7)
    with chain.working_to(AfterChecks(1)), pytest.raises(chain.Deadline):
        pipeline.parse_enron(ctx, "enron-a")  # shards 0 and 1 saved
    assert archive.read == 4
    ctx.store.log.clear()
    archive.read = 0
    pipeline.parse_enron(ctx, "enron-a")
    assert archive.read == 3  # only the messages not yet parsed are read
    for done in ("shard-00000", "shard-00001"):
        assert _touches(ctx.store, f"parsed/enron-a/{done}.jsonl.gz") == 0
    assert len(ctx.store.log) < 10  # a few calls, not one a message
    assert len(ctx.store.list("parsed/enron-a/")) == 4
    ctx.store.log.clear()
    pipeline.parse_enron(ctx, "enron-a")  # finished: the archive isn't walked again
    assert archive.walks == 2 and len(ctx.store.log) < 5


def test_parse_enron_resumes_shards_saved_before_positions_were(monkeypatch):
    ctx, archive = _enron(monkeypatch)
    ctx.store.put_bytes("parsed/enron-a/shard-00000.jsonl.gz", pipeline.gz_json_lines([{}, {}]))
    pipeline.parse_enron(ctx, "enron-a")
    assert archive.read == 3
    assert len(ctx.store.list("parsed/enron-a/")) == 3


def test_parse_enron_refuses_to_resume_an_archive_read_in_another_order(monkeypatch):
    ctx, archive = _enron(monkeypatch)
    with chain.working_to(AfterChecks(0)), pytest.raises(chain.Deadline):
        pipeline.parse_enron(ctx, "enron-a")
    archive.names = list(reversed(archive.names))
    with pytest.raises(RuntimeError, match="order"):
        pipeline.parse_enron(ctx, "enron-a")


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


def test_an_index_still_building_is_progress_build_after_build(monkeypatch):
    t = FakeTime()
    api = VectorsApi()
    ctx = _ctx("real")
    monkeypatch.setattr(pipeline.Ctx, "index", lambda self: aws.S3VIndex(api, "v", "spike-main"))
    for _ in (0, 1):  # nothing saved, but the index is building
        assert build(lambda: pipeline.create(ctx), at(t, t.t + 30 * 60)) == chain.CONTINUE
        t.t += 8 * 60  # until the next build starts
    api.active = True
    assert build(lambda: pipeline.create(ctx), at(t, t.t + 30 * 60)) == chain.DONE
    assert api.created == 1
    waited = ctx.store.get_json("state/index-spike-main.json")["waited_s"]
    assert waited == pytest.approx(76 * 60, abs=60)  # from the wait's first start
    assert not ctx.store.list(chain.PREFIX + "waits/")


def test_an_index_wait_past_its_limit_stops_the_run(monkeypatch):
    monkeypatch.setattr(pipeline, "INDEX_WAIT_S", 60 * 60)
    t = FakeTime()
    api = VectorsApi()
    ctx = _ctx("real")
    monkeypatch.setattr(pipeline.Ctx, "index", lambda self: aws.S3VIndex(api, "v", "spike-main"))
    assert build(lambda: pipeline.create(ctx), at(t, t.t + 30 * 60)) == chain.CONTINUE
    t.t += 40 * 60
    with pytest.raises(chain.ChainError, match="limit"), chain.working_to(at(t, t.t + 30 * 60)):
        pipeline.create(ctx)
    assert build(lambda: pipeline.create(ctx), at(t, t.t + 30 * 60)) == chain.STALLED


def test_the_enron_upload_is_progress(monkeypatch, tmp_path):
    ctx = _ctx("real")
    uploads = []

    class S3:
        def upload_file(self, *a):
            uploads.append(a)

    ctx._clients["s3"] = S3()
    monkeypatch.setattr(pipeline, "scratch_dir", lambda: tmp_path)
    monkeypatch.setattr(pipeline, "download_verified", lambda o, url, tmp: tmp_path / "enron")
    work = chain.Work()
    with chain.counting(work):
        pipeline.fetch_enron(ctx)
    assert uploads and work.advanced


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
    # m1, m2, m3 (and eight checks while building its cases) and m4, then two M4 queries
    with chain.working_to(AfterChecks(14)), pytest.raises(chain.Deadline):
        evaluate.bench(ctx, "stage1")
    for name in ("m1", "m2", "m3"):
        assert evaluate.read(ctx, "stage1", name, world.H55) is not None
    assert evaluate.read(ctx, "stage1", "m4", world.H55) is None
    runs = ctx.store.get_json(paths.bench_key("real", "stage1", "m4-runs.json"))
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


IDLE = 35 * 60


def _cold(ctx):
    return ctx.store.get_json(paths.results_key("real", "stage1", "cold.json"))


def test_in_a_build_a_long_idle_ends_the_build_at_once(monkeypatch):
    ctx = _cold_ctx(monkeypatch)
    search = evaluate.Searcher(ctx)
    search.calls_left = 0  # any query would raise
    t = FakeTime(T0 + 10 * 60)
    with chain.working_to(at(t, T0 + 37 * 60)), pytest.raises(chain.IdleWait) as exc:
        evaluate.cold(ctx, "stage1")
    assert exc.value.seconds == IDLE  # the whole idle, timed from now
    assert t.t == T0 + 10 * 60  # no sleeping in the build
    data = _cold(ctx)
    assert data["probes"] == []
    assert data["idle_since"] == T0 + 10 * 60  # the idle carries on into the next build
    assert progress(ctx)["cold-stage1"]["idle_s"] == 0


def test_the_build_tells_the_state_machine_how_long_to_wait(monkeypatch):
    ctx = _cold_ctx(monkeypatch)
    t = FakeTime(T0 + 10 * 60)
    assert build(lambda: evaluate.cold(ctx, "stage1"), at(t, T0 + 37 * 60)) == f"wait:{IDLE}"


def test_cold_idle_is_timed_from_the_last_activity_across_builds(monkeypatch):
    ctx = _cold_ctx(monkeypatch)
    search = evaluate.Searcher(ctx)
    real_run = search.run

    def slow_probe(*a, **kw):  # a cold query that takes 90 s
        t.t += 90
        return real_run(*a, **kw)

    monkeypatch.setattr(search, "run", slow_probe)
    t = FakeTime(T0 + 10 * 60)
    assert build(lambda: evaluate.cold(ctx, "stage1"), at(t, T0 + 37 * 60)) == f"wait:{IDLE}"
    # The state machine waits 35 minutes; the next build reaches cold 2 minutes in,
    # probes at once, and ends again for the second probe's idle.
    start = t.t + IDLE
    t.t = start + 120
    signal = build(lambda: evaluate.cold(ctx, "stage1"), at(t, start + 37 * 60))
    (probe,) = _cold(ctx)["probes"]
    assert probe["idle_s"] == IDLE + 120 >= IDLE  # never less than the idle asked for
    # The second idle starts when the slow query returned, not when it began.
    assert _cold(ctx)["idle_since"] == t.t == start + 120 + 90
    assert signal == f"wait:{IDLE}"
    start = t.t + IDLE
    t.t = start + 100
    assert build(lambda: evaluate.cold(ctx, "stage1"), at(t, start + 37 * 60)) == chain.DONE
    out = evaluate.read(ctx, "stage1", "cold", None)
    assert [p["idle_s"] for p in out["probes"]] == [IDLE + 120, IDLE + 100]
    assert out["cold_p95_e2e"] is not None


def test_a_short_rest_of_the_idle_is_slept_out_in_the_build(monkeypatch):
    ctx = _cold_ctx(monkeypatch, probes=1)
    t = FakeTime(T0)
    with chain.working_to(at(t, T0 + 37 * 60)):
        with pytest.raises(chain.IdleWait):
            evaluate.cold(ctx, "stage1")
        t.t += IDLE - 30  # the next build gets here 30 s early
        evaluate.cold(ctx, "stage1")
    assert t.t == T0 + IDLE
    assert _cold(ctx)["probes"][0]["idle_s"] == IDLE


def test_a_probe_that_cant_fit_before_the_deadline_waits_for_the_next_build(monkeypatch):
    ctx = _cold_ctx(monkeypatch)
    search = evaluate.Searcher(ctx)
    search.calls_left = 0
    t = FakeTime(T0)
    with chain.working_to(at(t, T0 + 37 * 60)), pytest.raises(chain.IdleWait):
        evaluate.cold(ctx, "stage1")
    t.t = T0 + IDLE  # idle enough, but the deadline is a minute away
    signal = build(lambda: evaluate.cold(ctx, "stage1"), at(t, T0 + IDLE + 60))
    assert signal == "wait:0" and _cold(ctx)["probes"] == []


def test_between_builds_nothing_queries_the_index(monkeypatch):
    # The next build reruns every earlier step of the stage before it gets back
    # to cold: they must all be finished work that queries nothing, or the idle
    # isn't idle.
    ctx = world.make(monkeypatch)
    ctx.cfg = dataclasses.replace(ctx.cfg, cold_probes=2, cold_sleep_s=IDLE)
    steps = ("gen-queries", "bench", "judge", "cold")
    t = FakeTime(T0)
    assert build(lambda: world.run(ctx, "stage1", steps), at(t, T0 + 37 * 60)).startswith("wait:")
    ctx.search(ctx).calls_left = 0  # a query anywhere now raises Interrupted
    t.t += IDLE - 600  # the state machine stopped early (it never does): still idle
    assert build(lambda: world.run(ctx, "stage1", steps), at(t, t.t + 37 * 60)) == "wait:600"
    t.t += 600
    ctx.search(ctx).calls_left = 1  # the probe, and nothing else
    assert build(lambda: world.run(ctx, "stage1", steps), at(t, t.t + 37 * 60)) == f"wait:{IDLE}"
    assert len(_cold(ctx)["probes"]) == 1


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


def _m9_world(monkeypatch, api):
    ctx = world.make(monkeypatch, vectors="synthetic")
    idx = aws.S3VIndex(api, "v", "i")
    monkeypatch.setattr(type(ctx), "index", lambda self: idx)
    monkeypatch.setattr(evaluate, "m9_searchable", lambda search, needles: {"searchable": True})
    return ctx


def test_m9_cut_while_backfilling_adds_the_field_once(monkeypatch):
    api = VectorsApi(fields=aws.TEXT_FIELDS, active=True)
    ctx = _m9_world(monkeypatch, api)
    t = FakeTime()
    work = chain.Work()
    with chain.working_to(at(t, T0 + 60)), chain.counting(work), pytest.raises(chain.Deadline):
        evaluate.m9_backfill(ctx, "stage2a")
    assert work.advanced  # a long backfill isn't "no progress"
    assert "waiting_s" in progress(ctx)["m9-stage2a"]
    t.t += 5 * 60
    api.active = True
    with chain.working_to(at(t, t.t + 600)):
        out = evaluate.m9_backfill(ctx, "stage2a")
    assert api.updates == 1
    assert out["building_to_active_s"] == pytest.approx(6 * 60, abs=20)  # from the request


def test_m9_retries_a_failed_update_until_the_index_has_the_field(monkeypatch):
    api = VectorsApi(fields=aws.TEXT_FIELDS, active=True, fail=1)
    ctx = _m9_world(monkeypatch, api)
    with pytest.raises(RuntimeError):
        evaluate.m9_backfill(ctx, "stage2a")
    assert "from" not in api.fields
    # The retry asks again rather than trust a marker, and waits on the new field.
    t = FakeTime()
    with chain.working_to(at(t, T0 + 60)), pytest.raises(chain.Deadline):
        evaluate.m9_backfill(ctx, "stage2a")
    assert api.updates == 1 and "from" in api.fields
    api.active = True
    with chain.working_to(at(t, t.t + 600)):
        evaluate.m9_backfill(ctx, "stage2a")
    assert api.updates == 1


def test_rerunning_a_finished_stage_is_not_progress(monkeypatch):
    ctx = world.make(monkeypatch)
    world.run(ctx, "stage1")
    work = chain.Work()
    with chain.counting(work):
        world.run(ctx, "stage1")
    assert not work.advanced, work.first


def test_m3_cases_are_saved_once_built_and_reused_by_the_successor(monkeypatch):
    ctx = world.make(monkeypatch)
    recs = evaluate.load_records(ctx, "stage1")
    built = []
    real = evaluate.m3_cases
    monkeypatch.setattr(evaluate, "m3_cases", lambda *a, **kw: built.append(1) or real(*a, **kw))
    want = {"rare_word": 3}
    first = evaluate.saved_m3_cases(ctx, "stage1", recs, want, set(), 3)
    assert evaluate.saved_m3_cases(ctx, "stage1", recs, want, set(), 3) == first
    assert len(built) == 1  # the successor's call reused them
    evaluate.saved_m3_cases(ctx, "stage1", recs, want, {"jmap:0"}, 3)  # other inputs
    changed = [dict(r, body=r.get("body", "") + " edited") for r in recs]
    evaluate.saved_m3_cases(ctx, "stage1", changed, want, {"jmap:0"}, 3)
    assert len(built) == 3
    evaluate.clear_m3_cases(ctx, "stage1")
    assert not ctx.store.list(paths.queries_key("real", "stage1", "m3-cases-wip"))


def test_m3_saves_its_cases_before_scoring_and_clears_them_once_saved(monkeypatch):
    ctx = world.make(monkeypatch)
    evaluate.gen_queries(ctx, "stage1")
    wip = paths.queries_key("real", "stage1", "m3-cases-wip-3.json")
    seen = []
    real_score, real_cases = evaluate._score_m3, evaluate.m3_cases

    def cut(search, cases):
        seen.append(ctx.store.exists(wip))
        raise chain.Deadline("cut while scoring M3")

    monkeypatch.setattr(evaluate, "_score_m3", cut)
    with pytest.raises(chain.Deadline):
        evaluate.bench(ctx, "stage1")
    assert seen == [True]
    built = []
    monkeypatch.setattr(evaluate, "_score_m3", real_score)
    monkeypatch.setattr(evaluate, "m3_cases", lambda *a, **kw: built.append(a) or real_cases(*a))
    evaluate.bench(ctx, "stage1")  # the successor
    assert evaluate.read(ctx, "stage1", "m3", world.H55) is not None
    assert all(a[4] != 3 for a in built)  # the first cases were not built again
    assert not ctx.store.exists(wip)
