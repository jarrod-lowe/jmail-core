"""SQLite ground truth for filter correctness (plan, M2).

Translates S3 Vectors metadata filters into SQL over the same metadata, so the
true match set of any filter is known exactly.
"""

from __future__ import annotations

import sqlite3
from collections.abc import Iterable
from typing import Any

from .testsets import is_test_record

SCALARS = {
    "type": "type",
    "from": "sender",
    "date": "date",
    "read": "read",
    "flagged": "flagged",
    "threadId": "thread",
    "subject": "subject",
}
ARRAYS = {"to": "recipients", "labels": "labels"}
OPS = {"$eq": "=", "$ne": "!=", "$gt": ">", "$gte": ">=", "$lt": "<", "$lte": "<="}


def _val(v: Any) -> Any:
    return int(v) if isinstance(v, bool) else v


def _cond(key: str, op: str, value: Any) -> tuple[str, list[Any]]:
    if key in SCALARS:
        col = SCALARS[key]
        if op in OPS:
            return f"d.{col} {OPS[op]} ?", [_val(value)]
        if op in ("$in", "$nin"):
            marks = ",".join("?" * len(value))
            neg = "NOT " if op == "$nin" else ""
            return f"d.{col} {neg}IN ({marks})", [_val(v) for v in value]
        if op == "$exists":
            return f"d.{col} IS {'NOT ' if value else ''}NULL", []
    elif key in ARRAYS:
        table = ARRAYS[key]
        sub = f"SELECT 1 FROM {table} a WHERE a.key = d.key"
        if op == "$eq":
            return f"EXISTS ({sub} AND a.value = ?)", [value]
        if op == "$ne":
            return f"NOT EXISTS ({sub} AND a.value = ?)", [value]
        if op in ("$in", "$nin"):
            marks = ",".join("?" * len(value))
            neg = "NOT " if op == "$nin" else ""
            return f"{neg}EXISTS ({sub} AND a.value IN ({marks}))", list(value)
        if op == "$exists":
            return f"{'' if value else 'NOT '}EXISTS ({sub})", []
    else:
        raise ValueError(f"unknown filter key {key!r}")
    raise ValueError(f"unsupported operator {op!r} on {key!r}")


def filter_to_sql(flt: dict[str, Any]) -> tuple[str, list[Any]]:
    clauses: list[str] = []
    params: list[Any] = []
    for key, value in flt.items():
        if key in ("$and", "$or"):
            subs = [filter_to_sql(f) for f in value]
            joiner = " AND " if key == "$and" else " OR "
            clauses.append("(" + joiner.join(s for s, _ in subs) + ")")
            for _, p in subs:
                params += p
        elif isinstance(value, dict):
            for op, v in value.items():
                sql, p = _cond(key, op, v)
                clauses.append(sql)
                params += p
        else:
            sql, p = _cond(key, "$eq", value)
            clauses.append(sql)
            params += p
    return " AND ".join(clauses) or "1", params


class GroundTruth:
    def __init__(self, path: str = ":memory:") -> None:
        self.path = path
        self.db = sqlite3.connect(path)
        self.db.executescript(
            "CREATE TABLE IF NOT EXISTS docs(key TEXT PRIMARY KEY, type TEXT, sender TEXT,"
            " date INTEGER, read INTEGER, flagged INTEGER, thread TEXT, subject TEXT);"
            "CREATE TABLE IF NOT EXISTS recipients(key TEXT, value TEXT);"
            "CREATE TABLE IF NOT EXISTS labels(key TEXT, value TEXT);"
            "CREATE INDEX IF NOT EXISTS r_k ON recipients(key, value);"
            "CREATE INDEX IF NOT EXISTS l_k ON labels(key, value);"
        )

    def load(self, recs: Iterable[dict[str, Any]]) -> None:
        for r in recs:
            if is_test_record(r):
                continue  # M6/M7 test records never count in any filter's truth
            self.db.execute(
                "INSERT OR REPLACE INTO docs VALUES (?,?,?,?,?,?,?,?)",
                (
                    r["key"],
                    r.get("type"),
                    r.get("from"),
                    r.get("date"),
                    int(bool(r.get("read"))),
                    int(bool(r.get("flagged"))),
                    r.get("threadId"),
                    r.get("subject"),
                ),
            )
            self.db.execute("DELETE FROM recipients WHERE key = ?", (r["key"],))
            self.db.execute("DELETE FROM labels WHERE key = ?", (r["key"],))
            self.db.executemany(
                "INSERT INTO recipients VALUES (?, ?)", [(r["key"], a) for a in r.get("to") or []]
            )
            self.db.executemany(
                "INSERT INTO labels VALUES (?, ?)", [(r["key"], x) for x in r.get("labels") or []]
            )
        self.db.commit()

    def matching(self, flt: dict[str, Any]) -> set[str]:
        where, params = filter_to_sql(flt)
        return {row[0] for row in self.db.execute(f"SELECT key FROM docs d WHERE {where}", params)}

    def satisfies(self, key: str, flt: dict[str, Any]) -> bool:
        where, params = filter_to_sql(flt)
        sql = f"SELECT 1 FROM docs d WHERE d.key = ? AND {where}"
        return self.db.execute(sql, [key, *params]).fetchone() is not None

    def close(self) -> None:
        self.db.close()
