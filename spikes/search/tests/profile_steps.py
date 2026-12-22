"""Times every step that does corpus-wide CPU work, on the generated corpus
(tests/synthcorpus.py). Offline; no AWS. Run from spikes/search:

    uv run python -m tests.profile_steps [scale] [--all-only | --no-m3]
"""

from __future__ import annotations

import random
import sys
import time
from types import SimpleNamespace

import numpy as np

from searchspike import evaluate
from searchspike.groundtruth import GroundTruth
from searchspike.leakage import rare_tokens
from searchspike.metadata import indexed_view
from searchspike.sampling import near_duplicate_clusters, stratified_sample
from tests import synthcorpus


class NoSearch:
    def run(self, *a, **kw):
        return {"keys": [], "results": []}


def timed(name: str, fn):
    t0 = time.perf_counter()
    out = fn()
    print(f"{name:<34} {time.perf_counter() - t0:8.2f} s", flush=True)
    return out


def main(scale: float = 1.0, per_class: bool = True, skip_m3: bool = False) -> None:
    raw = timed("generate corpus", lambda: synthcorpus.corpus(scale))
    print(f"{len(raw)} records")
    recs = timed("indexed_view (load_records)", lambda: [indexed_view(r) for r in raw])
    jmap = [r for r in recs if r["set"] == "jmap"]
    gt = GroundTruth(":memory:")
    timed("ground truth (sqlite load)", lambda: gt.load(recs))
    timed("doc_freq (M3, M1 shape 8)", lambda: evaluate.doc_freq(recs))
    timed(
        "rare_tokens (leakage df)", lambda: rare_tokens(f"{r['subject']} {r['body']}" for r in recs)
    )
    timed("near_duplicate_clusters", lambda: near_duplicate_clusters(jmap))
    timed("stratified_sample (1st)", lambda: stratified_sample(jmap, 200, seed=1))
    timed("stratified_sample (2nd)", lambda: stratified_sample(jmap, 200, seed=2))
    vecs = np.random.default_rng(1).normal(size=(len(jmap), 1024)).astype(np.float32)
    vecs /= np.linalg.norm(vecs, axis=1, keepdims=True)
    keys = [r["key"] for r in jmap]
    subjects = {r["key"]: r["subject"] for r in jmap}
    timed(
        "_neighbours (x100)",
        lambda: [evaluate._neighbours(vecs, keys, subjects, k) for k in keys[:100]],
    )
    timed("kmeans (topics)", lambda: evaluate.kmeans(vecs, 60, 1))
    rng = random.Random(1)
    timed(
        "M2 _random_filter (x50)", lambda: [evaluate._random_filter(rng, recs) for _ in range(50)]
    )
    timed(
        "M2 text-filter ground truth",
        lambda: evaluate._text_filter_recall(rng, recs, NoSearch(), gt),
    )
    timed("M1 restrictive_text_cases", lambda: evaluate.restrictive_text_cases(recs, gt, rng))
    ctx = SimpleNamespace(cfg=SimpleNamespace(seed=1))
    for cls, n in evaluate.M3_WANT.items() if per_class and not skip_m3 else ():
        timed(
            f"m3_cases {cls}", lambda cls=cls, n=n: evaluate.m3_cases(ctx, recs, {cls: n}, set(), 3)
        )
    if skip_m3:
        return
    timed(
        "m3_cases (all classes)", lambda: evaluate.m3_cases(ctx, recs, evaluate.M3_WANT, set(), 3)
    )


if __name__ == "__main__":
    main(
        float(sys.argv[1]) if len(sys.argv) > 1 else 1.0,
        "--all-only" not in sys.argv,
        "--no-m3" in sys.argv,
    )
