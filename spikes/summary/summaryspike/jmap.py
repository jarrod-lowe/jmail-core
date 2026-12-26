"""The old JMAP test environment, read only. It never copies the mailbox, and
saves nothing itself.

The old system's thread IDs can't be trusted, so the start of every email is read, in
memory, for its headers alone, and threads are made from those (grouping.py). After that
only the threads asked for are read: the start of each email (the rest is attachments),
and of a long thread only the messages a model could be given.
"""

from __future__ import annotations

import re
import time
from collections import Counter
from concurrent.futures import ThreadPoolExecutor
from dataclasses import replace
from datetime import datetime
from typing import Any

from boto3.dynamodb.types import TypeDeserializer
from botocore.exceptions import ClientError

from .config import THREAD_MAX_TOKENS
from .grouping import group
from .safety import SafeError, say
from .sample import Info, domain_of
from .threads import Message, Thread, drop_repeats, est_tokens, message_from_raw

# Bytes read of every email for its headers, and of the few whose headers are longer.
HEADS = (16_000, 128_000)
MAX_BLOB = 1_000_000  # bytes read of a chosen email (p95 is 94 KB, the biggest 18 MB)
RECENT = 10  # the newest messages, which are always read
MAX_FETCH = 100  # messages read of one thread
_HEADERS_END = re.compile(rb"\r?\n\r?\n")
FIELDS = ("blobId", "receivedAt")
READERS = 64
SAY_AT = 1_000  # emails read, before saying how long the rest will take
NO_MAIL = {"NoSuchKey", "InvalidRange"}  # S3's codes for a missing and an empty blob


def _seconds(received: Any) -> int | None:
    try:
        return int(datetime.fromisoformat(str(received)).timestamp())
    except ValueError:
        return None


class JmapSource:
    def __init__(self, table_client: Any, s3: Any, table: str, bucket: str, owner: str) -> None:
        self.ddb, self.s3, self.table = table_client, s3, table
        self.bucket, self.owner = bucket, owner
        self.counts: Counter[str] = Counter()
        self.account = ""
        self.threads: dict[str, list[str]] = {}
        self.infos: dict[str, Info] = {}

    def _pages(self, call: Any, **kw: Any) -> Any:
        while True:
            page = call(TableName=self.table, **kw)
            yield page["Items"]
            if not page.get("LastEvaluatedKey"):
                return
            kw["ExclusiveStartKey"] = page["LastEvaluatedKey"]

    def _find_account(self) -> str:
        """The account with the most whole emails: others hold a few broken items."""
        counts: Counter[str] = Counter()
        for items in self._pages(
            self.ddb.scan,
            ProjectionExpression="pk, sk, blobId, receivedAt",
            FilterExpression="begins_with(sk, :e) AND attribute_exists(blobId)",
            ExpressionAttributeValues={":e": {"S": "EMAIL#"}},
        ):
            counts.update(i["pk"]["S"] for i in items if all(f in i for f in FIELDS))
        if not counts:
            raise SafeError("the old mail table has no emails")
        return counts.most_common(1)[0][0]

    def _blobs(self) -> list[tuple[str, int | None]]:
        pk = self._find_account()
        self.account = pk.removeprefix("ACCOUNT#")
        read = TypeDeserializer().deserialize
        found = []
        for items in self._pages(
            self.ddb.query,
            KeyConditionExpression="pk = :pk AND begins_with(sk, :e)",
            FilterExpression="attribute_not_exists(deletedAt)",
            ProjectionExpression="pk, blobId, receivedAt",
            ExpressionAttributeValues={":pk": {"S": pk}, ":e": {"S": "EMAIL#"}},
        ):
            whole = [i for i in items if all(f in i for f in FIELDS)]
            self.counts["incomplete"] += len(items) - len(whole)
            found += [(str(read(i["blobId"])), _seconds(read(i["receivedAt"]))) for i in whole]
        return found

    def index(self) -> dict[str, Info]:
        if self.infos:
            return self.infos
        blobs = self._blobs()
        heads = self._heads([blob for blob, _ in blobs])
        emails = [
            (blob, replace(m, date=m.date or received))
            for (blob, received), m in zip(blobs, heads, strict=True)
            if m
        ]
        groups = group([m for _, m in emails])
        self.counts["emails"] = len(emails)
        self.counts["copies"] = len(emails) - sum(len(g) for g in groups)
        for n, members in enumerate(groups):
            ref = f"{n:06}"
            self.threads[ref] = [emails[i][0] for i in members]
            kinds = Counter(emails[i][1].kind for i in members)
            senders = Counter(domain_of(emails[i][1].sender) for i in members)
            self.infos[ref] = Info(
                len(members),
                kinds.most_common(1)[0][0],
                senders.most_common(1)[0][0],
                len({emails[i][1].sender for i in members}),
            )
        return self.infos

    def _heads(self, blobs: list[str]) -> list[Message | None]:
        """Every email's headers, many at a time."""
        n, out, started = len(blobs), [], time.monotonic()
        say(
            f"Reading the headers of {n:,} emails: the first {HEADS[0] // 1000} KB of each, "
            f"so at most {n * HEADS[0] // 10**6:,} MB, and more of the few with longer headers."
        )
        pool = ThreadPoolExecutor(READERS)
        try:
            for m in pool.map(self._head, blobs):
                out.append(m)
                if len(out) == SAY_AT:
                    left = (time.monotonic() - started) * (n - SAY_AT) / SAY_AT
                    say(f"  {SAY_AT:,} done; the rest should take about {left:,.0f} seconds.")
        finally:
            pool.shutdown(cancel_futures=True)  # an error stops the rest
        return out

    def _head(self, blob: str) -> Message | None:
        raw = None
        for most in HEADS:
            raw = self._fetch(blob, most)
            if raw is None:
                return None
            if end := _HEADERS_END.search(raw):
                return self._parse(raw[: end.end()])
            if len(raw) < most:
                break
        return self._parse(raw)

    def _message(self, blob: str) -> Message | None:
        raw = self._fetch(blob, MAX_BLOB)
        return None if raw is None else self._parse(raw)

    def _fetch(self, blob: str, most: int) -> bytes | None:
        try:
            return self.s3.get_object(
                Bucket=self.bucket,
                Key=f"{self.account}/{blob}",
                Range=f"bytes=0-{most - 1}",
                ExpectedBucketOwner=self.owner,
            )["Body"].read()
        except ClientError as exc:
            if exc.response.get("Error", {}).get("Code") not in NO_MAIL:
                raise
            self.counts["unreadable"] += 1
            return None

    def _parse(self, raw: bytes) -> Message | None:
        try:
            return message_from_raw(raw)
        except Exception:  # untrusted input: count it, and go on without it
            self.counts["unreadable"] += 1
            return None

    def load(self, ref: str) -> Thread:
        """The first message, then back from the newest until there is more than a
        model would be given, with the newest ten extra."""
        blobs = self.threads[ref]
        first, rest = self._message(blobs[0]), blobs[1:]
        newest: list[Message] = []
        tokens = tried = 0
        for blob in reversed(rest[-MAX_FETCH:]):
            if tried >= RECENT and tokens > 2 * THREAD_MAX_TOKENS:
                break
            tried += 1
            if m := self._message(blob):
                newest.insert(0, m)
                tokens += est_tokens(m.body) if tried > RECENT else 0
        messages = [m for m in (first, *newest) if m]
        return Thread(drop_repeats(messages), skipped=len(rest) - tried if messages else 0)
