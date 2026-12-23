"""M7: delete test on 100 dedicated synthetic records (plan, M7).

The records are keyed `deltest:<stage>:NNN`, carry `set=deltest`, and are kept
out of ranking targets and filter ground truth. A fresh batch is loaded just
before M7 at each stage; only those keys are ever deleted.
"""

from __future__ import annotations

import hashlib
import time
from typing import Any

DELTEST_SET = "deltest"
PREFIX = "deltest:"


class UnsafeDelete(RuntimeError):
    pass


def generate_deltest(stage: str, n: int = 100) -> list[dict[str, Any]]:
    out = []
    for i in range(n):
        token = "dt" + hashlib.sha256(f"deltest|{stage}|{i}".encode()).hexdigest()[:14]
        out.append(
            {
                "key": f"{PREFIX}{stage}:{i:03d}",
                "set": DELTEST_SET,
                "source": DELTEST_SET,
                "type": "email",
                "from": "deltest@example.com",
                "from_name": "Delete Test",
                "to": ["owner@example.com"],
                "date": 1767225600,
                "labels": ["deltest"],
                "read": True,
                "flagged": False,
                "threadId": f"deltest-{stage}-{i}",
                "subject": f"Delete test {token}",
                "body": f"This record exists only to be deleted. Token {token}.",
                "embed_text": f"Delete test {token}",
                "codes": token,
                "unique": token,
            }
        )
    return out


def is_deltest(rec: dict[str, Any]) -> bool:
    return rec.get("set") == DELTEST_SET or str(rec.get("key", "")).startswith(PREFIX)


def run_delete_test(
    index: Any,
    stage: str,
    records: list[dict[str, Any]] | None = None,
    controls: list[str] | None = None,
) -> dict[str, Any]:
    """`index` offers put(records), delete(keys), get(keys), text_query(token).

    Pass: the deleted keys are gone from GetVectors, no token query returns
    any deleted key (its own or another's), and the `controls` (corpus keys
    present before) are all still there, so nothing else was deleted.
    """
    records = records if records is not None else generate_deltest(stage)
    unsafe = [r["key"] for r in records if not is_deltest(r) or not r["key"].startswith(PREFIX)]
    if unsafe:
        raise UnsafeDelete(f"M7 may only delete delete-test records, not {unsafe[:3]}")
    keys = [r["key"] for r in records]
    deleted = set(keys)
    controls_before = set(index.get(list(controls))) if controls else set()
    index.put(records)
    t0 = time.perf_counter()
    index.delete(keys)
    delete_s = time.perf_counter() - t0
    remaining = index.get(keys)
    returned: set[str] = set()
    for r in records:
        returned |= deleted & set(index.text_query(r["unique"]))
    controls_lost = controls_before - set(index.get(sorted(controls_before)))
    vectors = index.vectors_of(keys) if hasattr(index, "vectors_of") else len(keys)
    return {
        "records": len(keys),
        "vectors": vectors,  # every chunk of every record
        "delete_seconds": delete_s,
        "get_remaining": len(remaining),
        "query_hits": len(returned),
        "query_returned_deleted": sorted(returned),
        "controls": len(controls_before),
        "controls_lost": sorted(controls_lost),
        "pass": not remaining and not returned and not controls_lost,
    }
