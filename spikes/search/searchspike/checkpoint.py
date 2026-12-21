"""State kept in S3 (or a local folder) so every step can resume.

Each unit of work writes its output last; a step skips any unit whose output
already exists. Nothing here needs AWS: S3Store takes a client.
"""

from __future__ import annotations

import json
import time
from collections.abc import Callable, Iterable
from pathlib import Path
from typing import Any, Protocol

from .config import S3_PUT_MAX_BYTES


class Store(Protocol):
    def exists(self, key: str) -> bool: ...
    def get_bytes(self, key: str) -> bytes: ...
    def put_bytes(self, key: str, data: bytes) -> None: ...
    def list(self, prefix: str) -> list[str]: ...
    def delete(self, key: str) -> None: ...


class JsonMixin:
    def get_json(self: Any, key: str) -> Any:
        return json.loads(self.get_bytes(key))

    def put_json(self: Any, key: str, value: Any) -> None:
        self.put_bytes(key, json.dumps(value, ensure_ascii=False, indent=1).encode())


class MemoryStore(JsonMixin):
    def __init__(self) -> None:
        self.data: dict[str, bytes] = {}

    def exists(self, key: str) -> bool:
        return key in self.data

    def get_bytes(self, key: str) -> bytes:
        return self.data[key]

    def put_bytes(self, key: str, data: bytes) -> None:
        self.data[key] = bytes(data)

    def list(self, prefix: str) -> list[str]:
        return sorted(k for k in self.data if k.startswith(prefix))

    def delete(self, key: str) -> None:
        self.data.pop(key, None)


class LocalStore(JsonMixin):
    def __init__(self, root: str | Path) -> None:
        self.root = Path(root).resolve()

    def _path(self, key: str) -> Path:
        path = (self.root / key).resolve()
        if self.root not in path.parents and path != self.root:
            raise ValueError(f"key escapes the store: {key}")
        return path

    def exists(self, key: str) -> bool:
        return self._path(key).is_file()

    def get_bytes(self, key: str) -> bytes:
        return self._path(key).read_bytes()

    def put_bytes(self, key: str, data: bytes) -> None:
        path = self._path(key)
        path.parent.mkdir(parents=True, exist_ok=True)
        tmp = path.with_suffix(path.suffix + ".part")
        tmp.write_bytes(data)
        tmp.replace(path)

    def list(self, prefix: str) -> list[str]:
        if not self.root.exists():
            return []
        keys = (p.relative_to(self.root).as_posix() for p in self.root.rglob("*") if p.is_file())
        return sorted(k for k in keys if k.startswith(prefix) and not k.endswith(".part"))

    def delete(self, key: str) -> None:
        self._path(key).unlink(missing_ok=True)


class S3Store(JsonMixin):
    def __init__(self, client: Any, bucket: str) -> None:
        self.client = client
        self.bucket = bucket

    def exists(self, key: str) -> bool:
        resp = self.client.list_objects_v2(Bucket=self.bucket, Prefix=key, MaxKeys=1)
        return any(o["Key"] == key for o in resp.get("Contents", []))

    def get_bytes(self, key: str) -> bytes:
        return self.client.get_object(Bucket=self.bucket, Key=key)["Body"].read()

    def put_bytes(self, key: str, data: bytes) -> None:
        if len(data) > S3_PUT_MAX_BYTES:
            raise ValueError(
                f"{key} is {len(data):,} bytes, over the {S3_PUT_MAX_BYTES:,}-byte single PUT limit"
            )
        self.client.put_object(Bucket=self.bucket, Key=key, Body=data)

    def list(self, prefix: str) -> list[str]:
        keys: list[str] = []
        for page in self.client.get_paginator("list_objects_v2").paginate(
            Bucket=self.bucket, Prefix=prefix
        ):
            keys += [o["Key"] for o in page.get("Contents", [])]
        return sorted(keys)

    def delete(self, key: str) -> None:
        self.client.delete_object(Bucket=self.bucket, Key=key)


class MirroredStore(JsonMixin):
    """Writes go to both; reads come from the local cache, filled on a miss."""

    def __init__(self, primary: Store, cache: LocalStore) -> None:
        self.primary = primary
        self.cache = cache

    def exists(self, key: str) -> bool:
        return self.cache.exists(key) or self.primary.exists(key)

    def get_bytes(self, key: str) -> bytes:
        if self.cache.exists(key):
            return self.cache.get_bytes(key)
        data = self.primary.get_bytes(key)
        self.cache.put_bytes(key, data)
        return data

    def put_bytes(self, key: str, data: bytes) -> None:
        self.primary.put_bytes(key, data)
        self.cache.put_bytes(key, data)

    def list(self, prefix: str) -> list[str]:
        return self.primary.list(prefix)

    def delete(self, key: str) -> None:
        self.primary.delete(key)
        self.cache.delete(key)


Unit = tuple[str, Callable[[], bytes]]


def run_units(store: Store, units: Iterable[Unit], on_done: Callable[[str], None] | None = None):
    stats = {"done": 0, "skipped": 0}
    for key, fn in units:
        if store.exists(key):
            stats["skipped"] += 1
            continue
        data = fn()
        store.put_bytes(key, data)
        stats["done"] += 1
        if on_done:
            on_done(key)
    return stats


class Progress:
    KEY = "state/progress.json"

    def __init__(self, store: Any) -> None:
        self.store = store

    def _load(self) -> dict[str, Any]:
        return self.store.get_json(self.KEY) if self.store.exists(self.KEY) else {}

    def update(self, step: str, **fields: Any) -> None:
        data = self._load()
        entry = data.setdefault(step, {})
        entry.update(fields)
        entry["updated"] = int(time.time())
        self.store.put_json(self.KEY, data)

    def finish(self, step: str) -> None:
        self.update(step, finished=True)

    def is_finished(self, step: str) -> bool:
        return bool(self._load().get(step, {}).get("finished"))

    def summary(self) -> str:
        lines = []
        for step, e in self._load().items():
            done, total = e.get("done"), e.get("total")
            count = f" {done:,}/{total:,}" if done is not None and total else ""
            state = " (finished)" if e.get("finished") else ""
            lines.append(f"{step}{count}{state}")
        return "\n".join(lines)


class PagedCursor:
    """Saves a paginator's position (DynamoDB LastEvaluatedKey) between pages."""

    def __init__(self, store: Any, name: str) -> None:
        self.store = store
        self.key = f"state/cursor-{name}.json"

    def load(self) -> tuple[int, Any]:
        if not self.store.exists(self.key):
            return 0, None
        data = self.store.get_json(self.key)
        return data["page"], data.get("next")

    def save(self, page: int, next_key: Any) -> None:
        self.store.put_json(self.key, {"page": page, "next": next_key, "complete": False})

    def complete(self, pages: int) -> None:
        self.store.put_json(self.key, {"page": pages, "next": None, "complete": True})

    def is_complete(self) -> bool:
        return self.store.exists(self.key) and bool(self.store.get_json(self.key)["complete"])
