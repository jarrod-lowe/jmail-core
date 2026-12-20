"""M6: label rewrite cost on dedicated synthetic threads (plan, M6).

Threads of 1, 10 and 100 messages, keyed `labeltest:<stage>:<thread>:NNN` and
tagged `set=labeltest`, are loaded fresh at each stage, relabelled with
GetVectors plus PutVectors (full replacement), checked through filters, and
deleted afterwards. The main corpus is never rewritten. Informational only.
"""

from __future__ import annotations

import time
from typing import Any

LABELTEST_SET = "labeltest"
PREFIX = "labeltest:"
THREAD_SIZES = (1, 10, 100)


class UnsafeRewrite(RuntimeError):
    pass


def generate_labeltest(stage: str) -> list[dict[str, Any]]:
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
                }
            )
    return out


def run_label_test(
    index: Any, stage: str, records: list[dict[str, Any]] | None = None
) -> dict[str, Any]:
    """`index` offers put(records), get_full(keys), rewrite(vectors),
    keys_with_label(label, vector, top_k) and delete(keys)."""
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
            index.rewrite(relabelled)
            put_s = time.perf_counter() - t1
            vec = current[0]["data"] if current else None
            top_k = max(len(keys), 10)
            out[f"thread_{len(keys)}"] = {
                "messages": len(keys),
                "get_s": get_s,
                "put_s": put_s,
                "new_label_visible": len(set(index.keys_with_label(new, vec, top_k)) & set(keys)),
                "old_label_visible": len(set(index.keys_with_label(old, vec, top_k)) & set(keys)),
            }
    finally:
        keys = [r["key"] for r in records]
        index.delete(keys)
        out["deleted_after"] = not index.get_full(keys)
    return out
