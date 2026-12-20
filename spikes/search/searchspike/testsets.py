"""Dedicated test records (M6 label-test, M7 delete-test) and how to spot them.

They are loaded fresh at each stage, keyed under their own prefix and tagged
with their own `set`, and kept out of every ranking target, filter ground
truth and generated query.
"""

from __future__ import annotations

from typing import Any

TEST_SETS = {"deltest": "deltest:", "labeltest": "labeltest:"}


def is_test_key(key: str) -> bool:
    return any(str(key).startswith(p) for p in TEST_SETS.values())


def is_test_record(rec: dict[str, Any]) -> bool:
    return rec.get("set") in TEST_SETS or is_test_key(rec.get("key", ""))
