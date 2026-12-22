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

from . import chain, lineage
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


class ObservedStore(JsonMixin):
    """The one read path: every read and write is reported to lineage, so an
    artifact being made records exactly what it read. Stores implement the
    underscored methods."""

    def exists(self, key: str) -> bool:
        found = self._exists(key)
        lineage.seen(key, present=found)
        return found

    def get_bytes(self, key: str) -> bytes:
        data = self._get_bytes(key)
        lineage.seen(key, data)
        return data

    def put_bytes(self, key: str, data: bytes) -> None:
        changed = True
        if chain.watching(key):  # a build counting its progress: a rewrite isn't work
            changed = not (self._exists(key) and self._get_bytes(key) == data)
        self._put_bytes(key, data)
        lineage.wrote(key, data)
        chain.saved(key, changed)

    def list(self, prefix: str) -> list[str]:
        keys = self._list(prefix)
        lineage.listed(prefix, keys)
        return keys

    def delete(self, key: str) -> None:
        changed = self._exists(key) if chain.watching(key) else True
        self._delete(key)
        lineage.wrote(key, None)
        chain.saved(key, changed)

    def _exists(self, key: str) -> bool:
        raise NotImplementedError

    def _get_bytes(self, key: str) -> bytes:
        raise NotImplementedError

    def _put_bytes(self, key: str, data: bytes) -> None:
        raise NotImplementedError

    def _list(self, prefix: str) -> list[str]:
        raise NotImplementedError

    def _delete(self, key: str) -> None:
        raise NotImplementedError


class MemoryStore(ObservedStore):
    def __init__(self) -> None:
        self.data: dict[str, bytes] = {}

    def _exists(self, key: str) -> bool:
        return key in self.data

    def _get_bytes(self, key: str) -> bytes:
        return self.data[key]

    def _put_bytes(self, key: str, data: bytes) -> None:
        self.data[key] = bytes(data)

    def _list(self, prefix: str) -> list[str]:
        return sorted(k for k in self.data if k.startswith(prefix))

    def _delete(self, key: str) -> None:
        self.data.pop(key, None)


class LocalStore(ObservedStore):
    def __init__(self, root: str | Path) -> None:
        self.root = Path(root).resolve()

    def _path(self, key: str) -> Path:
        path = (self.root / key).resolve()
        if self.root not in path.parents and path != self.root:
            raise ValueError(f"key escapes the store: {key}")
        return path

    def _exists(self, key: str) -> bool:
        return self._path(key).is_file()

    def _get_bytes(self, key: str) -> bytes:
        return self._path(key).read_bytes()

    def _put_bytes(self, key: str, data: bytes) -> None:
        path = self._path(key)
        path.parent.mkdir(parents=True, exist_ok=True)
        tmp = path.with_suffix(path.suffix + ".part")
        tmp.write_bytes(data)
        tmp.replace(path)

    def _list(self, prefix: str) -> list[str]:
        if not self.root.exists():
            return []
        keys = (p.relative_to(self.root).as_posix() for p in self.root.rglob("*") if p.is_file())
        return sorted(k for k in keys if k.startswith(prefix) and not k.endswith(".part"))

    def _delete(self, key: str) -> None:
        self._path(key).unlink(missing_ok=True)


class S3Store(ObservedStore):
    def __init__(self, client: Any, bucket: str) -> None:
        self.client = client
        self.bucket = bucket

    def _exists(self, key: str) -> bool:
        resp = self.client.list_objects_v2(Bucket=self.bucket, Prefix=key, MaxKeys=1)
        return any(o["Key"] == key for o in resp.get("Contents", []))

    def _get_bytes(self, key: str) -> bytes:
        return self.client.get_object(Bucket=self.bucket, Key=key)["Body"].read()

    def _put_bytes(self, key: str, data: bytes) -> None:
        if len(data) > S3_PUT_MAX_BYTES:
            raise ValueError(
                f"{key} is {len(data):,} bytes, over the {S3_PUT_MAX_BYTES:,}-byte single PUT limit"
            )
        self.client.put_object(Bucket=self.bucket, Key=key, Body=data)

    def _list(self, prefix: str) -> list[str]:
        keys: list[str] = []
        for page in self.client.get_paginator("list_objects_v2").paginate(
            Bucket=self.bucket, Prefix=prefix
        ):
            keys += [o["Key"] for o in page.get("Contents", [])]
        return sorted(keys)

    def _delete(self, key: str) -> None:
        self.client.delete_object(Bucket=self.bucket, Key=key)


class MirroredStore(ObservedStore):
    """Writes go to both; reads come from the local cache, filled on a miss."""

    def __init__(self, primary: ObservedStore, cache: LocalStore) -> None:
        self.primary = primary
        self.cache = cache

    def _exists(self, key: str) -> bool:
        return self.cache._exists(key) or self.primary._exists(key)

    def _get_bytes(self, key: str) -> bytes:
        if self.cache._exists(key):
            return self.cache._get_bytes(key)
        data = self.primary._get_bytes(key)
        self.cache._put_bytes(key, data)
        return data

    def _put_bytes(self, key: str, data: bytes) -> None:
        self.primary._put_bytes(key, data)
        self.cache._put_bytes(key, data)

    def _list(self, prefix: str) -> list[str]:
        return self.primary._list(prefix)

    def _delete(self, key: str) -> None:
        self.primary._delete(key)
        self.cache._delete(key)


Unit = tuple[str, Callable[[], bytes]]


def run_units(store: Store, units: Iterable[Unit], on_done: Callable[[str], None] | None = None):
    stats = {"done": 0, "skipped": 0}
    for key, fn in units:
        if store.exists(key):
            stats["skipped"] += 1
            continue
        chain.check(key)
        data = fn()
        store.put_bytes(key, data)
        stats["done"] += 1
        if on_done:
            on_done(key)
    return stats


class Progress:
    """Reporting only: a build's progress is the work it saves (chain.Work)."""

    KEY = chain.PROGRESS_KEY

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
