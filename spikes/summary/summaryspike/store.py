"""Where work is kept: the private bucket for personal mail, a local folder otherwise."""

from __future__ import annotations

import json
from pathlib import Path
from typing import Any


class Store:
    def get(self, key: str) -> bytes | None: ...
    def put(self, key: str, data: bytes) -> None: ...
    def list(self, prefix: str) -> list[str]: ...
    def delete(self, key: str) -> None: ...

    def get_json(self, key: str, default: Any = None) -> Any:
        data = self.get(key)
        return default if data is None else json.loads(data)

    def put_json(self, key: str, value: Any) -> None:
        self.put(key, json.dumps(value, ensure_ascii=False, sort_keys=True).encode())


class MemoryStore(Store):
    def __init__(self) -> None:
        self.data: dict[str, bytes] = {}

    def get(self, key: str) -> bytes | None:
        return self.data.get(key)

    def put(self, key: str, data: bytes) -> None:
        self.data[key] = data

    def list(self, prefix: str) -> list[str]:
        return sorted(k for k in self.data if k.startswith(prefix))

    def delete(self, key: str) -> None:
        self.data.pop(key, None)


class LocalStore(Store):
    def __init__(self, root: Path) -> None:
        self.root = root

    def get(self, key: str) -> bytes | None:
        path = self.root / key
        return path.read_bytes() if path.is_file() else None

    def put(self, key: str, data: bytes) -> None:
        path = self.root / key
        path.parent.mkdir(parents=True, exist_ok=True)
        part = path.with_name(path.name + ".part")
        part.write_bytes(data)
        part.replace(path)  # a stop never leaves half a file

    def list(self, prefix: str) -> list[str]:
        found = (p.relative_to(self.root).as_posix() for p in self.root.rglob("*") if p.is_file())
        return sorted(k for k in found if k.startswith(prefix) and not k.endswith(".part"))

    def delete(self, key: str) -> None:
        (self.root / key).unlink(missing_ok=True)


class S3Store(Store):
    """Every request names the account, so it can't reach a bucket someone else owns."""

    def __init__(self, client: Any, bucket: str, account: str) -> None:
        self.client = client
        self.where = {"Bucket": bucket, "ExpectedBucketOwner": account}

    def get(self, key: str) -> bytes | None:
        try:
            return self.client.get_object(**self.where, Key=key)["Body"].read()
        except self.client.exceptions.NoSuchKey:
            return None

    def put(self, key: str, data: bytes) -> None:
        self.client.put_object(**self.where, Key=key, Body=data)

    def list(self, prefix: str) -> list[str]:
        pages = self.client.get_paginator("list_objects_v2").paginate(**self.where, Prefix=prefix)
        return sorted(o["Key"] for page in pages for o in page.get("Contents", []))

    def delete(self, key: str) -> None:
        self.client.delete_object(**self.where, Key=key)
