"""A small offline world in which every producer runs for real: records,
vectors and load markers in a store that logs every read, and fakes for the
AWS side only (the index, the embedder and the model's endpoint). Every store
read the producers make is theirs, not the fakes'."""

import collections
import dataclasses
import io
import json
import re

import numpy as np

from searchspike import (
    chunks,
    deepen,
    evaluate,
    gradetop,
    judgetop,
    lineage,
    paths,
    rerank,
    rescore,
)
from searchspike.checkpoint import MemoryStore
from searchspike.codes import extract_codes
from searchspike.pipeline import gz_json_lines, npy_bytes
from tests.test_evaluate import _ctx

H55, H45 = "haiku-5-5", "haiku-4-5"
SETS = {"jmap": 24, "needles": 3, "enron-a": 16}
WORDS = [
    "invoice",
    "garden",
    "plumber",
    "meeting",
    "travel",
    "report",
    "budget",
    "kitchen",
    "marae",
    "tandarts",
]


class LoggingStore(MemoryStore):
    """Logs each read with what was being made and whether it was recorded."""

    def __init__(self):
        super().__init__()
        self.log = []  # (key, active productions, reason it is not a dependency)

    def _note(self, key):
        self.log.append((key, lineage.active(), lineage.reason()))

    def _exists(self, key):
        self._note(key)
        return super()._exists(key)

    def _get_bytes(self, key):
        self._note(key)
        return super()._get_bytes(key)

    def _list(self, prefix):
        self._note(lineage.listing_key(prefix))
        return super()._list(prefix)


def _record(s, i):
    w = WORDS[i % len(WORDS)]
    return {
        "key": f"{s}:{i}",
        "set": s,
        "type": "email",
        "subject": f"{w} notes {i}",
        "body": f"about the {w} and the {WORDS[(i + 3) % len(WORDS)]} number AB{1000 + i}",
        "from": f"person{i % 5}@example.com",
        "from_name": f"Person {i % 5}",
        "to": [f"me{i % 2}@example.com"],
        "labels": ["inbox", f"label{i % 3}"],
        "date": 1_700_000_000 + i * 86_400,
        "threadId": f"t{i // 2}",
    }


def corpus(ctx):
    for s, n in SETS.items():
        recs = [_record(s, i) for i in range(n)]
        ctx.store.put_bytes(f"parsed/{s}/shard-00000.jsonl.gz", gz_json_lines(recs))
        vecs = np.random.default_rng(n).normal(size=(n, 8)).astype(np.float32)
        vecs /= np.linalg.norm(vecs, axis=1, keepdims=True)
        for mode in paths.MODES:  # whichever mode a stage runs in
            vk = paths.vector_key(mode, s, "shard-00000", 0)
            ctx.store.put_bytes(vk, npy_bytes(vecs))
            ctx.store.put_json(vk.replace(".npy", ".json"), {"count": n, "chars": n, "tokens": n})
            ck = paths.chunk_vector_key(mode, ctx.cfg.chunking.scheme, s, "shard-00000", 0)
            ctx.store.put_bytes(ck, npy_bytes(vecs))
            ctx.store.put_json(
                ck.replace(".npy", ".json"),
                {
                    "count": n,
                    "vectors": n,
                    "layouts": [[1, 0]] * n,
                    "chars": n,
                    "tokens": n,
                    "tokens_per_message": [1] * n,
                },
            )
            lk = paths.loaded_key(mode, ctx.cfg.index, s, "shard-00000", 0)
            ctx.store.put_json(lk, {"count": n, "seconds": 1.0, "bytes": 1000 * n, "calls": 1})


class Interrupted(Exception):
    """A build stopped part way (a timeout, say)."""


class FakeSearch:
    """Ranks the records by shared words: enough for every measure to run."""

    def __init__(self, ctx):
        self.recs = {}
        corpus_store = lineage.untracked(ctx.store, "corpus")
        for s in SETS:
            self.recs.update({r["key"]: r for r in evaluate.iter_records(corpus_store, s)})
        self.idx = FakeIndex(self.recs)
        self.embedder = None
        self.stats = collections.Counter()
        self.calls_left = None  # set to stop the run after that many searches

    def run(self, mode, text, flt=None, top_k=10, **kw):
        if self.calls_left is not None:
            self.calls_left -= 1
            if self.calls_left < 0:
                raise Interrupted("the build stopped here")
        words = set(str(text).lower().split())
        scored = sorted(
            self.recs,
            key=lambda k: (-len(words & set(self._text(k).split())), k),
        )[:top_k]
        res = [
            {
                "key": k,
                "metadata": {"subject": self.recs[k]["subject"], "body_en": self.recs[k]["body"]},
                "scores": {"bm25Scores": [1.0]} if mode != "vector" else {},
            }
            for k in scored
        ]
        return {"keys": scored, "results": res, "s3v": 0.01, "embed": 0.0, "e2e": 0.01}

    def collapse_stats(self, since=None):
        return evaluate.collapse_stats(self.stats, since)

    def _text(self, k):
        r = self.recs[k]
        return f"{r['subject']} {r['body']}".lower()


class FakeIndex:
    def __init__(self, recs):
        self.recs = recs
        self.c, self.bucket, self.index = self, "v", "i"

    def update_metadata_configuration(self, **kw):
        self.fields = ["from"]

    def text_fields(self):
        return dict.fromkeys(getattr(self, "fields", []), "ACTIVE")

    def wait_active(self, since=None, timeout_s=None):
        return 0.0

    def get(self, keys, metadata=False):
        out = []
        for k in keys:
            r = self.recs.get(chunks.message_key(k), {})
            md = {
                "subject": r.get("subject"),
                "body_en": r.get("body"),
                "from": r.get("from"),
                "from_display": r.get("from_name"),
                "date": r.get("date"),
                "to": r.get("to"),
                "labels": r.get("labels"),
                "codes": extract_codes(f"{r.get('subject')}\n{r.get('body')}"),
            }
            out.append({"key": k, "metadata": md})
        return out


class FakeBedrock:
    """The model's endpoint: a plausible reply to each of the spike's prompts."""

    def invoke_model(self, modelId, body, **kw):
        prompt = json.loads(body)["messages"][0]["content"]
        ids = re.findall(r"<result id=\"([^\"]+)\">", prompt)
        emails = re.findall(r'<email id="r(\d+)">', prompt)
        if emails and '"grades"' in prompt:  # grade-top: 0, 1 and 2 in turn
            grades = {f"r{i}": int(i) % 3 for i in emails}
            text = json.dumps({"parts": ["SECRET PART"], "grades": grades})
        elif emails:  # judge-top: the even ones are right
            text = json.dumps({"accept": {f"r{i}": int(i) % 2 == 0 for i in emails}})
        elif ids:
            text = json.dumps({"grades": {i: 1 for i in ids}})
        elif "just as" in prompt.lower() or "just_as_good" in prompt:
            text = json.dumps({"just_as_good": False})
        else:
            text = json.dumps({"query": "garden notes"})
        out = {"content": [{"type": "text", "text": text}], "usage": {"input_tokens": 10}}
        return {"body": io.BytesIO(json.dumps(out).encode())}


class FakeRerank:
    """Oregon's endpoint: scores each document by the query's words it holds."""

    def __init__(self):
        self.seen = []  # each request's body

    def invoke_model(self, modelId, body, **kw):
        assert modelId == rerank.MODEL
        asked = json.loads(body)
        self.seen.append(asked)
        words = set(asked["query"].lower().split())
        scores = [len(words & set(d.lower().split())) / 100 for d in asked["documents"]]
        order = sorted(range(len(scores)), key=lambda i: -scores[i])
        out = {"results": [{"index": i, "relevance_score": scores[i]} for i in order]}
        return {"body": io.BytesIO(json.dumps(out).encode())}


def make(monkeypatch, vectors="real", llm=H55, fresh=False, store=None):
    """A context over the world's store (a new one unless given)."""
    ctx = _ctx(vectors, llm=llm, fresh=fresh)
    ctx.cfg = dataclasses.replace(ctx.cfg, cold_probes=1, cold_sleep_s=0)
    if store is None:
        store = LoggingStore()
        ctx.store = store
        corpus(ctx)
    ctx.store = store
    ctx._clients["bedrock-runtime"] = FakeBedrock()
    ctx._clients[f"bedrock-runtime@{rerank.REGION}"] = FakeRerank()
    monkeypatch.setenv(rerank.CONSENT, "1")  # the owner's agreement, as make passes it
    monkeypatch.delenv("CODEBUILD_BUILD_ID", raising=False)
    search = {}

    def searcher(ctx):
        if "s" not in search:
            search["s"] = FakeSearch(ctx)
        return search["s"]

    ctx.search = searcher
    monkeypatch.setattr(evaluate, "Searcher", searcher)
    monkeypatch.setattr(type(ctx), "index", lambda self: searcher(self).idx)
    # Only the AWS side is faked: kmeans is faked to keep the world small.
    monkeypatch.setattr(evaluate, "kmeans", lambda vecs, k, seed: np.arange(len(vecs)) % 3)
    monkeypatch.setattr(
        evaluate,
        "generate_known_item",
        lambda llm, t, style, nb, rare, v, **kw: {
            "target": t["key"],
            "query": f"{t['subject']} {llm.complete('known item ' + t['key'], 'ki:' + t['key'])}",
            "style": style,
            "filters": {},
            "rejections": 0,
        },
    )
    # Every stage has a near miss, so every stage tops up.
    monkeypatch.setattr(evaluate, "topup_styles", lambda styles: sorted(styles)[:1])
    monkeypatch.setattr(evaluate, "LabeltestIndex", lambda idx, emb, cfg: None)
    monkeypatch.setattr(evaluate, "DeltestIndex", lambda idx, emb, cfg: None)
    monkeypatch.setattr(evaluate, "run_label_test", lambda index, stage, recs: {"pass": True})
    monkeypatch.setattr(
        evaluate, "run_delete_test", lambda index, stage, controls: {"pass": True, "records": 3}
    )
    monkeypatch.setattr(
        "builtins.input",
        lambda prompt="": "f" if "[f/" in prompt else "y" if "[" in prompt else "2",
    )
    return ctx


STEPS = {
    "gen-queries": evaluate.gen_queries,
    "bench": evaluate.bench,
    "judge": evaluate.judge,
    "cold": evaluate.cold,
    "review": evaluate.review,
    "merge": rescore.merge,
    "deep": deepen.deep,
    "judge-top": judgetop.judge_top,
    "judge-top-check": judgetop.judge_top_check,
    "rerank": rerank.rerank,
    "grade-top": gradetop.grade_top,
    "grade-top-check": gradetop.grade_top_check,
    "report": evaluate.report,
}


def run(ctx, stage, steps=("gen-queries", "bench", "judge", "cold", "report")):
    for step in steps:
        STEPS[step](ctx, stage)


_DONE = {}


def done(model=H55, stages=("stage1", "stage2a")):
    """A copy of the store after the stages ran start to finish by `model`
    (stage 1 with its review, stage 2a with M9). Built once per model."""
    import copy

    if (model, stages) not in _DONE:
        import pytest

        with pytest.MonkeyPatch.context() as mp:
            s1 = make(mp, llm=model)
            run(s1, "stage1", STEPS)
            if "stage2a" in stages:
                s2 = make(mp, vectors="synthetic", llm=model, store=s1.store)
                run(s2, "stage2a")
                evaluate.m9(s2, "stage2a")
            _DONE[(model, stages)] = dict(s1.store.data)
    return copy.deepcopy(_DONE[(model, stages)])
