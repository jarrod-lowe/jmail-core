"""Corpus steps: extract (read-only from the old system), fetch Enron, parse,
embed, create the index, load. Every unit writes its output last and is skipped
when its output exists, so any step can be rerun after a timeout.
"""

from __future__ import annotations

import base64
import gzip
import hashlib
import io
import json
import tempfile
import time
import urllib.request
from collections import Counter
from collections.abc import Iterator
from dataclasses import dataclass, field
from decimal import Decimal
from pathlib import Path
from typing import Any

import numpy as np
from boto3.dynamodb.types import TypeDeserializer

from . import aws, chain, chunks, lineage
from .checkpoint import PagedCursor, Progress, run_units
from .config import EMBED_MAX_CHARS, S3V_PUT_PER_GB, STAGE_CAPS, TITAN_PRICE_PER_M, Config
from .enron import (
    ENRON_NAME,
    ENRON_SHA256,
    ENRON_SIZE,
    ENRON_URL,
    download_verified,
    iter_maildir_tar,
    sample_mailboxes,
    verify_archive,
)
from .metadata import VECTOR_DIMS, put_size, to_vector_metadata
from .mime import parse_message
from .paths import (
    chunk_vector_key,
    chunk_vector_prefix,
    loaded_key,
    loaded_prefix,
    run_mode,
    scheme_key,
    scratch_dir,
    set_mode,
    vector_key,
    vector_prefix,
)
from .records import enron_record, jmap_record, needle_record
from .synthetic import perturbed_vectors
from .throttle import TokenRateLimiter

SPIKE_DIR = Path(__file__).resolve().parent.parent
SHARD = 5000
CHUNK = 500
STAGE_SETS = {  # everything in the index at that point
    "stage1": ["jmap", "needles"],
    "stage2a": ["jmap", "needles", "enron-a"],
    "stage2b": ["jmap", "needles", "enron-a", "enron-b"],
    "confirm-a": ["jmap", "needles", "enron-a"],
    "confirm-b": ["jmap", "needles", "enron-a", "enron-b"],
}
# What each stage embeds and loads. A confirmation loads its step's whole
# corpus into a fresh index; stage 1's real vectors are reused, not re-embedded.
NEW_SETS = {
    "stage1": ["jmap", "needles"],
    "stage2a": ["enron-a"],
    "stage2b": ["enron-b"],
    "confirm-a": STAGE_SETS["confirm-a"],
    "confirm-b": STAGE_SETS["confirm-b"],
}
ENRON_KEY = f"raw/enron/{ENRON_NAME}"
ENRON_STEP_A = 100_000


@dataclass
class Ctx:
    cfg: Config
    store: Any
    sess: Any = None
    _clients: dict[str, Any] = field(default_factory=dict)

    def client(self, name: str, region: str | None = None) -> Any:
        """The run's client for a service; one in another Region is kept apart."""
        key = f"{name}@{region}" if region else name
        if key not in self._clients:
            self._clients[key] = aws.client(self.sess, name, region)
        return self._clients[key]

    def mode(self, stage: str) -> str:
        """The run's vector mode: stage 1 and confirmations are always real."""
        return run_mode(self.cfg.vectors, stage)

    def set_mode(self, set_name: str) -> str:
        return set_mode(self.cfg.vectors, set_name)

    @property
    def progress(self) -> Progress:
        return Progress(lineage.untracked(self.store, "progress"))

    def index(self) -> aws.S3VIndex:
        return aws.S3VIndex(self.client("s3vectors"), self.cfg.vector_bucket, self.cfg.index)

    def embedder(self) -> aws.TitanEmbedder:
        if "embedder" not in self._clients:
            self._clients["embedder"] = aws.TitanEmbedder(
                self.client("bedrock-runtime"),
                self.cfg.embed_model_id,
                TokenRateLimiter(self.cfg.embed_tpm),
            )
        return self._clients["embedder"]


def gz_json_lines(records: list[dict[str, Any]]) -> bytes:
    text = "\n".join(json.dumps(r, ensure_ascii=False, default=_json_default) for r in records)
    return gzip.compress(text.encode())


def read_json_lines(data: bytes) -> list[dict[str, Any]]:
    # Split on "\n" only: splitlines() also breaks on U+2028, U+0085 and others,
    # which json.dumps(ensure_ascii=False) leaves raw inside strings.
    return [json.loads(line) for line in gzip.decompress(data).decode().split("\n") if line]


def _json_default(o: Any) -> Any:
    if isinstance(o, Decimal):
        return int(o) if o == int(o) else float(o)
    if isinstance(o, set):
        return sorted(o)
    raise TypeError(type(o))


def npy_bytes(arr: np.ndarray) -> bytes:
    buf = io.BytesIO()
    np.save(buf, arr.astype(np.float32))
    return buf.getvalue()


def npy_load(data: bytes) -> np.ndarray:
    return np.load(io.BytesIO(data), allow_pickle=False)


# --- extract (read-only) ---


def resolve_jmap_account(ctx: Ctx) -> str:
    key = "state/jmap-account.json"
    if ctx.store.exists(key):
        return ctx.store.get_json(key)["account"]
    if ctx.cfg.jmap_account_id != "auto":
        account = ctx.cfg.jmap_account_id
    else:
        ddb = ctx.client("dynamodb")
        counts: Counter[str] = Counter()
        for page in ddb.get_paginator("scan").paginate(
            TableName=ctx.cfg.jmap_table,
            ProjectionExpression="pk, sk",
            FilterExpression="begins_with(sk, :e)",
            ExpressionAttributeValues={":e": {"S": "EMAIL#"}},
        ):
            counts.update(i["pk"]["S"] for i in page["Items"])
        if not counts:
            raise RuntimeError(f"no EMAIL# items in {ctx.cfg.jmap_table}")
        account = counts.most_common(1)[0][0].removeprefix("ACCOUNT#")
        print(f"auto-selected the JMAP account with {counts.most_common(1)[0][1]:,} emails")
    ctx.store.put_json(key, {"account": account})
    return account


def extract_jmap(ctx: Ctx) -> None:
    account = resolve_jmap_account(ctx)
    ddb = ctx.client("dynamodb")
    des = TypeDeserializer()
    cursor = PagedCursor(ctx.store, "jmap-items")
    if not cursor.is_complete():
        page, start = cursor.load()
        while True:
            chain.check(f"JMAP item page {page}")  # the cursor is saved after each page
            kw: dict[str, Any] = {
                "TableName": ctx.cfg.jmap_table,
                "KeyConditionExpression": "pk = :pk AND begins_with(sk, :e)",
                "FilterExpression": "attribute_not_exists(deletedAt)",
                "ProjectionExpression": "emailId, blobId, threadId, mailboxIds, keywords, "
                "receivedAt",
                "ExpressionAttributeValues": {
                    ":pk": {"S": f"ACCOUNT#{account}"},
                    ":e": {"S": "EMAIL#"},
                },
            }
            if start:
                kw["ExclusiveStartKey"] = start
            resp = ddb.query(**kw)
            items = [{k: des.deserialize(v) for k, v in i.items()} for i in resp["Items"]]
            ctx.store.put_bytes(f"raw/jmap/items-{page:05d}.jsonl.gz", gz_json_lines(items))
            start = resp.get("LastEvaluatedKey")
            page += 1
            if not start:
                cursor.complete(page)
                break
            cursor.save(page, start)
    s3 = ctx.client("s3")

    def fetch(items_key: str):
        def fn() -> bytes:
            out = []
            for meta in read_json_lines(ctx.store.get_bytes(items_key)):
                obj = s3.get_object(
                    Bucket=ctx.cfg.jmap_blob_bucket, Key=f"{account}/{meta['blobId']}"
                )
                out.append(dict(meta, raw=base64.b64encode(obj["Body"].read()).decode()))
            return gz_json_lines(out)

        return fn

    items = ctx.store.list("raw/jmap/items-")
    run_units(
        ctx.store,
        ((k.replace("items-", "mime-"), fetch(k)) for k in items),
        on_done=lambda k: ctx.progress.update(
            "extract-jmap", done=len(ctx.store.list("raw/jmap/mime-")), total=len(items)
        ),
    )
    ctx.progress.finish("extract-jmap")


def _open_https(url: str) -> Any:
    if not url.startswith("https://"):
        raise ValueError("the Enron source must be https")
    req = urllib.request.Request(url, headers={"User-Agent": "search-spike"})  # noqa: S310
    return urllib.request.urlopen(req, timeout=120)  # noqa: S310 (fixed https URL)


def fetch_enron(ctx: Ctx) -> None:
    """Download the Enron archive once, verify it, and keep it in the spike bucket."""
    if ctx.store.exists(ENRON_KEY):
        print("Enron archive already in the spike bucket")
        return
    chain.check("the Enron download")
    with tempfile.TemporaryDirectory(prefix="spike-enron-", dir=scratch_dir()) as tmp:
        path = download_verified(_open_https, ENRON_URL, tmp)
        ctx.client("s3").upload_file(str(path), ctx.cfg.bucket, ENRON_KEY)
    chain.saved_elsewhere(ENRON_KEY)  # uploaded straight to S3, not through the store
    ctx.progress.finish("fetch-enron")


# --- parse ---


def _shards(store: Any, set_name: str) -> list[str]:
    return store.list(f"parsed/{set_name}/shard-")


def iter_records(store: Any, set_name: str) -> Iterator[dict[str, Any]]:
    for key in _shards(store, set_name):
        yield from read_json_lines(store.get_bytes(key))


def parse_jmap(ctx: Ctx) -> None:
    def fn_for(mime_key: str):
        def fn() -> bytes:
            out = []
            for item in read_json_lines(ctx.store.get_bytes(mime_key)):
                parsed = parse_message(base64.b64decode(item.pop("raw")))
                out.append(jmap_record(item, parsed))
            return gz_json_lines(out)

        return fn

    mime = ctx.store.list("raw/jmap/mime-")
    if not mime:
        raise RuntimeError("no extracted JMAP messages; run extract-jmap first")
    run_units(
        ctx.store, ((f"parsed/jmap/shard-{i:05d}.jsonl.gz", fn_for(k)) for i, k in enumerate(mime))
    )


def parse_needles(ctx: Ctx) -> None:
    needles = json.loads((SPIKE_DIR / "needles.json").read_text())
    key = "parsed/needles/shard-00000.jsonl.gz"
    if not ctx.store.exists(key):
        ctx.store.put_bytes(key, gz_json_lines([needle_record(n) for n in needles]))


def _local_enron(ctx: Ctx) -> Path:
    """The archive in its own folder, re-verified before every use."""
    path = scratch_dir() / "enron" / ENRON_NAME
    if not path.exists():
        path.parent.mkdir(parents=True, exist_ok=True)
        ctx.client("s3").download_file(ctx.cfg.bucket, ENRON_KEY, str(path))
    verify_archive(path, ENRON_SIZE, ENRON_SHA256)
    return path


def enron_split(ctx: Ctx) -> dict[str, list[str]]:
    key = "state/enron-split.json"
    if ctx.store.exists(key):
        return ctx.store.get_json(key)
    counts: Counter[str] = Counter(m for m, *_ in iter_maildir_tar(_local_enron(ctx)))
    a = sample_mailboxes(dict(counts), ENRON_STEP_A, seed=ctx.cfg.seed)
    split = {"enron-a": a, "enron-b": sorted(set(counts) - set(a)), "counts": dict(counts)}  # type: ignore[dict-item]
    ctx.store.put_json(key, split)
    return split


def _parse_position(ctx: Ctx, set_name: str) -> dict[str, Any]:
    """Where a set's parse got to: shards saved, the archive member that ended
    the last one, and whether the set is complete. Saved after every shard so the
    next build passes straight over them, reading nothing it has parsed. A parse
    saved before positions were counts its leading shards (one listing)."""
    key = f"state/parse-{set_name}.json"
    if ctx.store.exists(key):
        return ctx.store.get_json(key)
    present = set(_shards(ctx.store, set_name))
    shards = 0
    while f"parsed/{set_name}/shard-{shards:05d}.jsonl.gz" in present:
        shards += 1
    return {"shards": shards, "last": None, "complete": False}


def parse_enron(ctx: Ctx, set_name: str) -> None:
    pos = _parse_position(ctx, set_name)
    if pos["complete"]:
        return
    split = enron_split(ctx)
    boxes = set(split[set_name])
    shard = pos["shards"]
    skip = shard * SHARD
    buf: list[dict[str, Any]] = []
    seen = 0
    last = None

    def save(final: bool) -> None:
        key = f"parsed/{set_name}/shard-{shard:05d}.jsonl.gz"
        if buf:
            ctx.store.put_bytes(key, gz_json_lines(buf))
        done = shard + (1 if buf else 0)
        state = {"shards": done, "last": last, "complete": final}
        ctx.store.put_json(f"state/parse-{set_name}.json", state)

    archive = iter_maildir_tar(_local_enron(ctx), mailboxes=boxes, skip=skip)
    for mailbox, folder, path, raw in archive:
        seen += 1
        last = path
        if seen <= skip:
            if seen == skip and pos["last"] not in (None, path):
                raise RuntimeError(
                    f"parse {set_name}: the archive no longer reads in the order its "
                    f"{shard} saved shards were parsed in (expected {pos['last']} at "
                    f"message {skip}, found {path}). Remove parsed/{set_name}/ and "
                    f"state/parse-{set_name}.json, then parse again."
                )
            continue
        assert raw is not None
        buf.append(enron_record(mailbox, folder, path, parse_message(raw), set_name))
        if len(buf) == SHARD:
            save(final=False)
            buf, shard = [], shard + 1
            ctx.progress.update(f"parse-{set_name}", done=shard * SHARD)
            chain.check(f"parsing {set_name} shard {shard}")
    save(final=True)


def chunk_put_bytes(recs: list[dict[str, Any]], cfg: chunks.ChunkConfig = chunks.DEFAULT) -> int:
    """PutVectors bytes for every vector of these records, as load counts them."""
    total = 0
    for r in recs:
        lay = chunks.layout(chunks.message_parts(r, cfg))
        for suffix in chunks.suffixes(lay):
            md = _vector_metadata(r, suffix)
            total += put_size(chunks.vector_key(r["key"], suffix), VECTOR_DIMS, md)
    return total


def _vector_metadata(rec: dict[str, Any], suffix: str) -> dict[str, Any]:
    kind = chunks.SUBJECT if suffix == chunks.SUBJECT else "body"
    chunk = 0 if kind == chunks.SUBJECT else int(suffix)
    return to_vector_metadata(rec, chunk=chunk, kind=kind, text=suffix == "0")


def estimate(
    ctx: Ctx, stage: str, new_sets: list[str], embed_sets: list[str] | None = None
) -> dict[str, Any]:
    """Estimate PUT cost for every vector of every set a stage loads, and
    embedding cost (characters / 4, every chunk with its header prefix) for the
    sets it embeds (all of them unless given); stop over the cap."""
    embed_sets = new_sets if embed_sets is None else embed_sets
    cfg = ctx.cfg.chunking
    tokens, size, count, vectors = 0, 0, 0, 0
    for s in new_sets:
        for r in iter_records(ctx.store, s):
            parts = chunks.message_parts(r, cfg)
            count += 1
            vectors += len(parts)
            for p in parts:
                size += put_size(
                    chunks.vector_key(r["key"], p.suffix),
                    VECTOR_DIMS,
                    _vector_metadata(r, p.suffix),
                )
                if s in embed_sets and ctx.set_mode(s) == "real":
                    tokens += len(p.text[:EMBED_MAX_CHARS]) // 4
    est = {
        "messages": count,
        "vectors": vectors,
        "scheme": cfg.scheme,
        "embed_tokens": tokens,
        "embed_usd": tokens / 1e6 * TITAN_PRICE_PER_M,
        "put_gb": size / 1e9,
        "put_usd": size / 1e9 * S3V_PUT_PER_GB,
        "embed_hours": tokens / ctx.cfg.embed_tpm / 60,
    }
    est["usd"] = est["embed_usd"] + est["put_usd"]
    ctx.store.put_json(f"state/estimate-{stage}.json", est)
    print(f"estimate for {stage}: {json.dumps(est)}")
    if est["usd"] > STAGE_CAPS[stage]:
        raise RuntimeError(f"{stage} estimate ${est['usd']:.2f} exceeds cap ${STAGE_CAPS[stage]}")
    return est


def parse(ctx: Ctx, stage: str) -> None:
    if stage.startswith("confirm"):
        # Already parsed by its step. Every set is PUT into the fresh index, but
        # stage 1's personal vectors are reused: only the Enron sets are embedded.
        new = NEW_SETS[stage]
        estimate(ctx, stage, new, embed_sets=[s for s in new if s.startswith("enron")])
        ctx.progress.finish(f"parse-{stage}")
        return
    new = NEW_SETS[stage]
    for s in new:
        if s == "jmap":
            parse_jmap(ctx)
        elif s == "needles":
            parse_needles(ctx)
        else:
            parse_enron(ctx, s)
    estimate(ctx, stage, new)
    ctx.progress.finish(f"parse-{stage}")


# --- embed, create, load ---


class ShardsDone:
    """The shards of a set a step has finished every chunk of, with their record
    counts, saved after each shard (under state/shards-done/, by output prefix). A resumed step
    passes over them without reading them, and checks the chunks of the rest
    against one listing of its outputs rather than a store call a chunk."""

    def __init__(self, store: Any, outputs: str) -> None:
        self.store = store
        self.key = f"state/shards-done/{outputs.rstrip('/')}.json"
        found = store.exists(self.key)
        self.shards: dict[str, int] = store.get_json(self.key) if found else {}
        self.outputs = set(store.list(outputs))

    def chunks(self, set_name: str) -> Iterator[tuple[str, int, list[dict[str, Any]]]]:
        """Each chunk of the shards not yet done: (shard, chunk, records)."""
        for shard_key in _shards(self.store, set_name):
            name = shard_key.rsplit("/", 1)[-1].removesuffix(".jsonl.gz")
            if name in self.shards:
                continue
            recs = read_json_lines(self.store.get_bytes(shard_key))
            for c in range(0, len(recs), CHUNK):
                yield name, c // CHUNK, recs[c : c + CHUNK]
            self.shards[name] = len(recs)
            self.store.put_json(self.key, self.shards)

    def records(self) -> int:
        return sum(self.shards.values())


def jmap_vectors(store: Any) -> np.ndarray:
    keys = store.list(vector_prefix("real", "jmap"))
    arrays = [npy_load(store.get_bytes(k)) for k in keys if k.endswith(".npy")]
    if not arrays:
        raise RuntimeError("no JMAP vectors yet: synthetic vectors are perturbed copies of them")
    return np.concatenate(arrays)


def _seed_for(*parts: object) -> int:
    digest = hashlib.sha256("|".join(map(str, parts)).encode()).digest()
    return int.from_bytes(digest[:4], "big")


def _message_vectors(lays: list[list[int]], arr: np.ndarray) -> np.ndarray:
    """One vector per message, the normalised mean of its body chunks: for query
    generation (neighbours, topics) where no one-vector file exists yet."""
    out, at = [], 0
    for body, subject in lays:
        v = arr[at : at + body].mean(axis=0)
        out.append(v / (np.linalg.norm(v) or 1.0))
        at += body + subject
    return np.array(out, dtype=np.float32)


def _put_message_vectors(store: Any, mkey: str, lays: list[list[int]], arr: np.ndarray) -> None:
    store.put_json(
        mkey.replace(".npy", ".json"),
        {"count": len(lays), "derived": "mean of body chunk vectors"},
    )
    store.put_bytes(mkey, npy_bytes(_message_vectors(lays, arr)))


def _repair_message_vectors(store: Any, mode: str, scheme: str, set_name: str) -> None:
    """Make any one-vector file missing beside a done chunk array (a build
    cut between the two, before the order was fixed, or a file removed)."""
    chunk_prefix = chunk_vector_prefix(mode, scheme, set_name)
    message_prefix = vector_prefix(mode, set_name)
    have = set(store.list(message_prefix))
    for key in store.list(chunk_prefix):
        mkey = message_prefix + key[len(chunk_prefix) :]
        if key.endswith(".npy") and mkey not in have:
            lays = store.get_json(key.replace(".npy", ".json"))["layouts"]
            _put_message_vectors(store, mkey, lays, npy_load(store.get_bytes(key)))


# A record chunk of 500 messages can be thousands of Titan calls; its vectors
# are saved in parts of about this many (whole messages), with the deadline
# checked between parts, so a build always keeps what it embedded.
PART_VECTORS = 200


def parts_prefix(key: str) -> str:
    """Where a record chunk's partial embeddings wait until the chunk is done."""
    return f"state/embed-parts/{key.removesuffix('.npy')}/"


def _embed_in_parts(
    ctx: Ctx, key: str, parts: list[list[Any]]
) -> tuple[np.ndarray, list[int], int, int, list[str], float]:
    """Embed every message's parts, resuming after the parts already saved.
    Returns the vectors, each message's tokens, and the tokens and shortened
    counts, as one uninterrupted run would; the parts' keys; and the
    embedding seconds of parts earlier builds saved."""
    prefix = parts_prefix(key)
    vecs: list[np.ndarray] = []
    per_message: list[int] = []
    tokens = shortened = 0
    earlier_s = 0.0  # embedding time of parts saved by earlier builds
    names = sorted(k for k in ctx.store.list(prefix) if k.endswith(".npy"))
    for name in names:
        meta = ctx.store.get_json(name.replace(".npy", ".json"))
        vecs.append(npy_load(ctx.store.get_bytes(name)))
        per_message += meta["tokens_per_message"]
        tokens += meta["tokens"]
        shortened += meta["shortened"]
        earlier_s += meta.get("seconds", 0.0)
    at, n_part = len(per_message), len(names)
    first = n_part
    e = ctx.embedder()
    while at < len(parts):
        if n_part > first:  # the record chunk's own check covers this run's first
            chain.check(f"embedding {key} part {n_part}")
        before, cut_before, t0 = e.tokens, e.shortened, time.time()
        batch: list[list[float]] = []
        batch_tokens: list[int] = []
        while at < len(parts) and len(batch) < PART_VECTORS:
            start = e.tokens
            batch += [e.embed(p.text) for p in parts[at]]
            batch_tokens.append(e.tokens - start)
            at += 1
        arr = np.array(batch, dtype=np.float32).reshape(len(batch), -1)
        meta = {
            "tokens_per_message": batch_tokens,
            "tokens": e.tokens - before,
            "shortened": e.shortened - cut_before,
            "seconds": time.time() - t0,
        }
        name = f"{prefix}part-{n_part:05d}.npy"
        ctx.store.put_json(name.replace(".npy", ".json"), meta)
        ctx.store.put_bytes(name, npy_bytes(arr))
        names.append(name)
        vecs.append(arr)
        per_message += batch_tokens
        tokens += meta["tokens"]
        shortened += meta["shortened"]
        n_part += 1
    arr = np.concatenate(vecs) if vecs else np.zeros((0, 0), np.float32)
    return arr.astype(np.float32), per_message, tokens, shortened, names, earlier_s


def embed(ctx: Ctx, stage: str) -> None:
    """Embed every chunk of every message (chunks.message_parts) into one array
    per record chunk; a stats file beside it records each message's layout
    (load rebuilds the keys from it) and feeds M8."""
    cfg = ctx.cfg.chunking
    for s in NEW_SETS[stage]:
        mode = ctx.set_mode(s)
        synthetic = mode == "synthetic"
        base = jmap_vectors(ctx.store) if synthetic else None
        state = ShardsDone(ctx.store, chunk_vector_prefix(mode, cfg.scheme, s))
        message_files = set(ctx.store.list(vector_prefix(mode, s)))
        done = state.records()
        for shard, chunk, recs in state.chunks(s):
            key = chunk_vector_key(mode, cfg.scheme, s, shard, chunk)
            mkey = vector_key(mode, s, shard, chunk)
            done += len(recs)
            if key in state.outputs:
                continue
            chain.check(f"embedding {s} {shard} chunk {chunk}")
            parts = [chunks.message_parts(r, cfg) for r in recs]
            lays = [chunks.layout(p) for p in parts]
            texts = [p.text for ps in parts for p in ps]
            t0 = time.time()
            per_message: list[int] = []
            if synthetic:
                arr = perturbed_vectors(
                    base, len(texts), seed=_seed_for(ctx.cfg.seed, s, shard, chunk, cfg.scheme)
                )
                tokens = shortened = 0
                saved_parts: list[str] = []
                earlier_s = 0.0
            else:
                arr, per_message, tokens, shortened, saved_parts, earlier_s = _embed_in_parts(
                    ctx, key, parts
                )
            stats = {
                "count": len(recs),
                "vectors": len(texts),
                "layouts": lays,
                "chars": sum(map(len, texts)),
                "tokens": tokens,
                "tokens_per_message": per_message,  # real mode only
                "shortened": shortened,  # halved for Titan's token limit
                "seconds": time.time() - t0 + earlier_s,
                "synthetic": synthetic,
                "scheme": cfg.scheme,
            }
            # The chunk array goes last: it marks this record chunk done.
            if mkey not in message_files:  # a set never embedded one vector a message
                _put_message_vectors(ctx.store, mkey, lays, arr)
            ctx.store.put_json(key.replace(".npy", ".json"), stats)
            ctx.store.put_bytes(key, npy_bytes(arr))
            for part in saved_parts:  # parts go once the record chunk is done
                ctx.store.delete(part)
                ctx.store.delete(part.replace(".npy", ".json"))
            ctx.progress.update(f"embed-{s}", done=done)
        _repair_message_vectors(ctx.store, mode, cfg.scheme, s)
        ctx.progress.finish(f"embed-{s}")


def embed_stats(store: Any, mode: str, set_name: str, scheme: str) -> dict[str, Any]:
    """Totals over a set's chunk-vector stats, and each message's chunk count
    (body chunks) and tokens, for M8."""
    total: dict[str, Any] = {
        "count": 0,
        "vectors": 0,
        "chars": 0,
        "tokens": 0,
        "shortened": 0,
        "seconds": 0.0,
        "chunks_per_message": [],
        "tokens_per_message": [],
    }
    for key in store.list(chunk_vector_prefix(mode, scheme, set_name)):
        if key.endswith(".json"):
            st = store.get_json(key)
            for k in ("count", "vectors", "chars", "tokens", "shortened", "seconds"):
                total[k] += st.get(k, 0)
            total["chunks_per_message"] += [lay[0] for lay in st.get("layouts", [])]
            total["tokens_per_message"] += st.get("tokens_per_message", [])
    return total


INDEX_WAIT_S = aws.INDEX_WAIT_S


def create(ctx: Ctx) -> None:
    """Idempotent (the index's existence is checked, not a marker): a build cut
    while the index builds waits on in the next, timed from the wait's start."""
    idx = ctx.index()
    check_scheme(ctx)
    idx.create()
    with chain.waiting(ctx.store, f"index {ctx.cfg.index} ACTIVE", INDEX_WAIT_S) as since:
        waited = idx.wait_active(since, timeout_s=INDEX_WAIT_S)
    key = f"state/index-{ctx.cfg.index}.json"
    if not ctx.store.exists(key):  # the first wait's time, not a rerun's
        ctx.store.put_json(key, {"waited_s": waited})


def check_scheme(ctx: Ctx) -> None:
    """An index holds one scheme's vectors. Record it at the first create; stop
    if the run's chunk settings name another (it needs its own SPIKE_INDEX)."""
    key = scheme_key(ctx.cfg.index)
    want = ctx.cfg.chunking.scheme
    if ctx.store.exists(key):
        have = ctx.store.get_json(key)["scheme"]
        if have != want:
            raise RuntimeError(
                f"index {ctx.cfg.index} holds {have} vectors, not {want}: set SPIKE_INDEX "
                "to a new index name for these chunk settings"
            )
        return
    ctx.store.put_json(key, {"scheme": want, "index": ctx.cfg.index})


def load(ctx: Ctx, stage: str) -> None:
    idx = ctx.index()
    check_scheme(ctx)
    scheme = ctx.cfg.chunking.scheme
    t_start = time.time()
    loaded = 0  # messages loaded (with every vector of each), in this build and earlier ones
    new = False
    for s in NEW_SETS[stage]:
        mode = ctx.set_mode(s)
        state = ShardsDone(ctx.store, loaded_prefix(mode, ctx.cfg.index, s))
        loaded += state.records()
        for shard, chunk, recs in state.chunks(s):
            marker = loaded_key(mode, ctx.cfg.index, s, shard, chunk)
            if marker in state.outputs:
                loaded += len(recs)
                continue
            chain.check(f"loading {s} {shard} chunk {chunk}")
            vkey = chunk_vector_key(mode, scheme, s, shard, chunk)
            vecs = npy_load(ctx.store.get_bytes(vkey))
            lays = ctx.store.get_json(vkey.replace(".npy", ".json"))["layouts"]
            put = idx.put_messages(recs, lays, vecs)
            ctx.store.put_json(
                marker,
                {
                    "count": len(recs),
                    "vectors": len(vecs),
                    "seconds": put.seconds,
                    "bytes": put.bytes,
                    "calls": put.calls,
                },
            )
            loaded += len(recs)
            new = True
            ctx.progress.update(f"load-{stage}", done=loaded)
    wall = f"state/{ctx.cfg.index}-load-{stage}.json"
    if new or not ctx.store.exists(wall):  # a rerun with nothing to load keeps it
        ctx.store.put_json(wall, {"wall_s": time.time() - t_start})
    ctx.progress.finish(f"load-{stage}")
