"""M6: label rewrite cost on dedicated synthetic threads (plan, M6).

Threads of 1, 10 and 100 messages, keyed `labeltest:<stage>:<thread>:NNN` and
tagged `set=labeltest`, are loaded fresh at each stage, relabelled with
GetVectors plus PutVectors (full replacement), checked through filters, and
deleted afterwards. The main corpus is never rewritten. Informational only.

Vectors are chunked, so a label lives on every chunk of a message: a relabel
gets and puts all of them. Each test message is given a body chunk count drawn
from the corpus's own (`chunk_counts`), so the GETs, PUTs and their time grow
as they would for real mail.
"""

from __future__ import annotations

import math
import random
import time
from typing import Any

from .config import S3V_GET_MAX_VECTORS

LABELTEST_SET = "labeltest"
PREFIX = "labeltest:"
THREAD_SIZES = (1, 10, 100)


class UnsafeRewrite(RuntimeError):
    pass


def generate_labeltest(stage: str, chunk_counts: list[int] | None = None) -> list[dict[str, Any]]:
    """`chunk_counts`: the corpus's body chunks per message, sampled (with a
    fixed seed) for each test message; one chunk each without them."""
    rng = random.Random(f"labeltest|{stage}")
    out = []
    for size in THREAD_SIZES:
        thread = f"t{size}"
        for i in range(size):
            out.append(
                {
                    "key": f"{PREFIX}{stage}:{thread}:{i:03d}",
                    "set": LABELTEST_SET,
                    "source": LABELTEST_SET,
                    "type": "email",
                    "from": "labeltest@example.com",
                    "from_name": "Label Test",
                    "to": ["owner@example.com"],
                    "date": 1767225600 + i,
                    "labels": [f"labeltest-old-{stage}-{thread}"],
                    "read": True,
                    "flagged": False,
                    "threadId": f"labeltest-{stage}-{thread}",
                    "subject": f"Label test thread {thread} message {i}",
                    "body": f"This record exists only to be relabelled. Thread {thread}.",
                    "embed_text": f"Label test thread {thread}",
                    "codes": "",
                    "chunks": rng.choice(chunk_counts) if chunk_counts else 1,
                }
            )
    return out


def run_label_test(
    index: Any, stage: str, records: list[dict[str, Any]] | None = None
) -> dict[str, Any]:
    """`index` offers put(records), get_full(keys), rewrite(vectors),
    keys_with_label(label, vector, top_k), labels_by_vector(keys) and
    delete(keys). Visibility is measured twice: through a filtered query (one
    vector a message) and by reading every vector back by key."""
    records = records if records is not None else generate_labeltest(stage)
    unsafe = [
        r["key"]
        for r in records
        if r.get("set") != LABELTEST_SET or not str(r["key"]).startswith(PREFIX)
    ]
    if unsafe:
        raise UnsafeRewrite(f"M6 may only rewrite label-test records, not {unsafe[:3]}")
    threads: dict[str, list[dict[str, Any]]] = {}
    for r in records:
        threads.setdefault(r["threadId"], []).append(r)
    index.put(records)
    out: dict[str, Any] = {}
    try:
        for recs in sorted(threads.values(), key=len):
            keys = [r["key"] for r in recs]
            old = recs[0]["labels"][0]
            new = old.replace("-old-", "-new-")
            t0 = time.perf_counter()
            current = index.get_full(keys)
            get_s = time.perf_counter() - t0
            relabelled = [{**v, "metadata": {**v["metadata"], "labels": [new]}} for v in current]
            t1 = time.perf_counter()
            put_calls = index.rewrite(relabelled)
            put_s = time.perf_counter() - t1
            vec = current[0]["data"] if current else None
            # Each label belongs to this thread alone, so the new label must
            # return exactly its keys and the old one nothing; top-K leaves room
            # for strays, which a count within the thread would miss.
            top_k = len(keys) + 10
            want = set(keys)
            new_keys = set(index.keys_with_label(new, vec, top_k))
            old_keys = set(index.keys_with_label(old, vec, top_k))
            labels = index.labels_by_vector(keys)
            with_new = sum(new in ls for ls in labels)
            with_old = sum(old in ls for ls in labels)
            out[f"thread_{len(keys)}"] = {
                "messages": len(keys),
                "vectors": len(current),  # every chunk of every message
                "get_calls": math.ceil(len(current) / S3V_GET_MAX_VECTORS),
                "put_calls": put_calls,
                "get_s": get_s,
                "put_s": put_s,
                "new_label_visible": len(new_keys & want),
                "old_label_visible": len(old_keys & want),
                "new_label_exact": new_keys == want,
                "new_label_missing": sorted(want - new_keys),
                "new_label_extra": sorted(new_keys - want),
                "old_label_keys": sorted(old_keys),
                # Read back by key (GetVectors), not capped by any query's topK:
                # whether every chunk took the change.
                "vectors_new_label": with_new,
                "vectors_old_label": with_old,
                "get_exact": with_new == len(current) and with_old == 0,
            }
    finally:
        keys = [r["key"] for r in records]
        index.delete(keys)
        out["deleted_after"] = not index.get_full(keys)
    return out
