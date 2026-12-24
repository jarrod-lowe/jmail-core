"""Thin boto3 adapters: Titan embeddings, the S3 Vectors index, and the cloud
side of teardown and inventory. The logic that matters is in the pure modules;
these only translate calls.
"""

from __future__ import annotations

import json
import shutil
import subprocess
import time
from dataclasses import dataclass
from pathlib import Path
from typing import Any

import boto3
from botocore.config import Config as BotoConfig
from botocore.exceptions import ClientError

from . import chain, chunks
from .config import (
    CODEBUILD_BATCH_MAX_IDS,
    EMBED_MAX_CHARS,
    EMBED_MIN_CHARS,
    S3V_DELETE_MAX_VECTORS,
    S3V_GET_MAX_VECTORS,
    S3V_PUT_BATCH_BYTES,
    S3V_PUT_MAX_VECTORS,
    S3V_QUERY_MAX_TEXTS,
    S3V_QUERY_MAX_TOP_K,
    S3V_QUERY_TEXT_MAX_CHARS,
)
from .metadata import NON_FILTERABLE_KEYS, TEXT_SEARCH_CONFIG, put_size, to_vector_metadata
from .throttle import TokenRateLimiter

SPIKE_TAGS = {"jmail:spike": "search", "Application": "jmail-spike"}


def tags(name: str) -> dict[str, str]:
    """Tags for a resource the script creates: teardown and inventory find it
    by jmail:spike; Name is the resource's own name."""
    return {**SPIKE_TAGS, "Name": name}


TEXT_FIELDS = [c["metadataKey"] for c in TEXT_SEARCH_CONFIG]
# The longest an index (or a field added to one) may take to become ACTIVE,
# from the wait's first start, across builds.
INDEX_WAIT_S = 6 * 3600
SPIKE_DIR = Path(__file__).resolve().parent.parent


@dataclass
class PutStats:
    """What a put_records call sent: M8's loading time and its billed bytes."""

    seconds: float
    bytes: int
    calls: int


class PermanentAwsError(RuntimeError):
    """AWS rejected the request itself: resending it, now or on a resumed
    run, fails the same way. The request has to change."""

    def __init__(self, what: str, code: str, status: int, message: str) -> None:
        super().__init__(
            f"{what} rejected permanently ({code}, HTTP {status}): {message}. "
            "Retrying or resuming won't help; fix the request."
        )
        self.code = code
        self.message = message


class PayloadTooLarge(PermanentAwsError):
    pass


# Throttling, timeouts and server faults: botocore's adaptive retry mode
# (client() below) backs off and retries these itself, up to 10 attempts.
TRANSIENT_CODES = {
    "ThrottlingException",
    "Throttling",
    "TooManyRequestsException",
    "ServiceUnavailableException",
    "InternalServerException",
    "RequestTimeoutException",
    "ModelNotReadyException",
}


def is_permanent(exc: ClientError) -> bool:
    code = exc.response.get("Error", {}).get("Code", "")
    status = exc.response.get("ResponseMetadata", {}).get("HTTPStatusCode", 0)
    if code in TRANSIENT_CODES or status == 429 or status >= 500:
        return False
    return 400 <= status < 500 or code.endswith("ValidationException")


def call(what: str, fn: Any, **kw: Any) -> Any:
    """Make one AWS call; a permanent rejection becomes PermanentAwsError.

    Transient errors are raised as they are, after botocore's own retries.
    """
    try:
        return fn(**kw)
    except ClientError as exc:
        if not is_permanent(exc):
            raise
        err = exc.response.get("Error", {})
        status = exc.response.get("ResponseMetadata", {}).get("HTTPStatusCode", 0)
        raise PermanentAwsError(
            what, err.get("Code", "?"), status, err.get("Message", str(exc))
        ) from exc


def request_size(vector: dict[str, Any]) -> int:
    """Bytes one vector adds to a PutVectors request body, measured on the
    JSON botocore sends (json.dumps, so non-ASCII text escaped to \\uXXXX)."""
    return len(json.dumps(vector)) + 2  # and its separator in the array


def put_batches(
    vectors: list[dict[str, Any]],
    max_count: int = S3V_PUT_MAX_VECTORS,
    max_bytes: int = S3V_PUT_BATCH_BYTES,
) -> list[list[dict[str, Any]]]:
    """Split vectors into PutVectors batches within both the count and the
    payload limit. A vector that alone is over the payload limit is an error."""
    envelope = 1024  # bucket and index names, the field name, braces
    batches: list[list[dict[str, Any]]] = []
    batch: list[dict[str, Any]] = []
    used = envelope
    for v in vectors:
        size = request_size(v)
        if size + envelope > max_bytes:
            raise PayloadTooLarge(
                f"PutVectors of {v['key']}",
                "PayloadTooLarge",
                0,
                f"this one vector is {size:,} bytes, over the {max_bytes:,}-byte batch limit",
            )
        if batch and (len(batch) >= max_count or used + size > max_bytes):
            batches.append(batch)
            batch, used = [], envelope
        batch.append(v)
        used += size
    if batch:
        batches.append(batch)
    return batches


# Connections kept open to a service: a filtered search makes 16 queries at once
# (filtered.py), and past botocore's 10 each would pay for a new TLS handshake.
POOL_CONNECTIONS = 32


def session(region: str) -> boto3.Session:
    return boto3.Session(region_name=region)


def client(sess: boto3.Session, name: str, region: str | None = None) -> Any:
    """A client with the spike's retries, in the session's Region unless one is given."""
    where = {"region_name": region} if region else {}
    return sess.client(
        name,
        config=BotoConfig(
            retries={"max_attempts": 10, "mode": "adaptive"},
            max_pool_connections=POOL_CONNECTIONS,
        ),
        **where,
    )


class TitanEmbedder:
    def __init__(self, bedrock_runtime: Any, model_id: str, limiter: TokenRateLimiter) -> None:
        self.client = bedrock_runtime
        self.model_id = model_id
        self.limiter = limiter
        self.tokens = 0
        self.shortened = 0  # texts halved after Titan rejected them for tokens

    def embed(self, text: str) -> list[float]:
        text = (text or " ")[:EMBED_MAX_CHARS]
        shortened = False
        while True:
            self.limiter.acquire(max(1, len(text) // 4))
            try:
                resp = call(
                    "Titan InvokeModel",
                    self.client.invoke_model,
                    modelId=self.model_id,
                    body=json.dumps({"inputText": text, "dimensions": 1024, "normalize": True}),
                    contentType="application/json",
                    accept="application/json",
                )
                break
            except PermanentAwsError as exc:
                # Over 8,192 tokens in fewer than EMBED_MAX_CHARS characters
                # (dense scripts): halve and resend, down to a floor.
                too_long = exc.code == "ValidationException" and "token" in exc.message.lower()
                if not too_long or len(text) // 2 < EMBED_MIN_CHARS:
                    raise
                text = text[: len(text) // 2]
                if not shortened:
                    self.shortened += 1
                    shortened = True
        out = json.loads(resp["body"].read())
        self.tokens += int(out.get("inputTextTokenCount", 0))
        return out["embedding"]


class S3VIndex:
    def __init__(self, s3v: Any, bucket: str, index: str) -> None:
        self.c = s3v
        self.bucket = bucket
        self.index = index

    def exists(self) -> bool:
        names = [
            i["indexName"]
            for i in self.c.list_indexes(vectorBucketName=self.bucket, prefix=self.index).get(
                "indexes", []
            )
        ]
        return self.index in names

    def create(self) -> None:
        if self.exists():
            return
        self.c.create_index(
            vectorBucketName=self.bucket,
            indexName=self.index,
            dataType="float32",
            dimension=1024,
            distanceMetric="cosine",
            metadataConfiguration={
                "nonFilterableMetadataKeys": NON_FILTERABLE_KEYS,
                "textSearchConfigurations": TEXT_SEARCH_CONFIG,
            },
            tags=tags(self.index),
        )

    def describe(self) -> dict[str, Any]:
        return self.c.get_index(vectorBucketName=self.bucket, indexName=self.index)["index"]

    def text_fields(self) -> dict[str, str]:
        """The index's text search fields as it reports them, each with its status."""
        confs = self.describe().get("metadataConfiguration", {}).get("textSearchConfigurations", [])
        return {c.get("metadataKey", ""): c.get("status", "ACTIVE") for c in confs}

    def wait_active(self, since: float | None = None, timeout_s: float = INDEX_WAIT_S) -> float:
        """Wait until every text field is ACTIVE; returns the seconds since `since`
        (when the wait first began, perhaps in an earlier build; default now)."""
        t0 = chain.now() if since is None else since
        while chain.now() - t0 < timeout_s:
            if all(s == "ACTIVE" for s in self.text_fields().values()):
                return chain.now() - t0
            chain.check(f"index {self.index} to become ACTIVE")
            chain.sleep(20)
        raise TimeoutError(f"index {self.index} text fields still BUILDING")

    def put_records(self, recs: list[dict[str, Any]], vectors: Any) -> PutStats:
        vecs = [
            {
                "key": r["key"],
                "data": {"float32": [float(x) for x in v]},
                "metadata": to_vector_metadata(r),
            }
            for r, v in zip(recs, vectors, strict=True)
        ]
        t0 = time.perf_counter()
        calls = self.put_raw(vecs)
        size = sum(put_size(v["key"], len(v["data"]["float32"]), v["metadata"]) for v in vecs)
        return PutStats(time.perf_counter() - t0, size, calls)

    def put_messages(
        self, recs: list[dict[str, Any]], layouts: list[list[int]], vectors: Any
    ) -> PutStats:
        """Every vector of each message (chunks.entries), in layout order."""
        vecs: list[dict[str, Any]] = []
        at = 0
        for r, lay in zip(recs, layouts, strict=True):
            n = sum(lay)
            vecs += chunks.entries(r, lay, vectors[at : at + n], to_vector_metadata)
            at += n
        if at != len(vectors):
            raise ValueError(f"{len(vectors)} vectors for layouts that need {at}")
        t0 = time.perf_counter()
        calls = self.put_raw(vecs)
        size = sum(put_size(v["key"], len(v["data"]["float32"]), v["metadata"]) for v in vecs)
        return PutStats(time.perf_counter() - t0, size, calls)

    def put_raw(self, vectors: list[dict[str, Any]]) -> int:
        """PutVectors in batches within the count and payload limits; returns the calls made."""
        batches = put_batches(vectors)
        for batch in batches:
            call(
                "PutVectors",
                self.c.put_vectors,
                vectorBucketName=self.bucket,
                indexName=self.index,
                vectors=batch,
            )
        return len(batches)

    def delete(self, keys: list[str]) -> None:
        n = S3V_DELETE_MAX_VECTORS
        for i in range(0, len(keys), n):
            call(
                "DeleteVectors",
                self.c.delete_vectors,
                vectorBucketName=self.bucket,
                indexName=self.index,
                keys=keys[i : i + n],
            )

    def get(self, keys: list[str], data: bool = False, metadata: bool = False) -> list[dict]:
        out: list[dict] = []
        n = S3V_GET_MAX_VECTORS
        for i in range(0, len(keys), n):
            out += call(
                "GetVectors",
                self.c.get_vectors,
                vectorBucketName=self.bucket,
                indexName=self.index,
                keys=keys[i : i + n],
                returnData=data,
                returnMetadata=metadata,
            ).get("vectors", [])
        return out

    def query(
        self,
        text: str | None = None,
        vector: list[float] | None = None,
        flt: dict[str, Any] | None = None,
        top_k: int = 100,
        metadata: bool = False,
        scores: bool = False,
        fields: list[str] | None = None,
        distance: bool = False,
    ) -> tuple[list[dict[str, Any]], float]:
        """Returns results and the S3 Vectors time in seconds (pages through nextToken).

        Filters aren't checked here: the M2 limits test sends oversized ones on
        purpose to see what S3 Vectors does with them.
        """
        if not 1 <= top_k <= S3V_QUERY_MAX_TOP_K:
            raise ValueError(f"topK {top_k:,} is outside 1 to {S3V_QUERY_MAX_TOP_K:,}")
        fields = fields or TEXT_FIELDS
        if text and len(fields) > S3V_QUERY_MAX_TEXTS:
            raise ValueError(
                f"{len(fields)} fields: QueryVectors searches up to "
                f"{S3V_QUERY_MAX_TEXTS} full-text fields a request"
            )
        kw: dict[str, Any] = {
            "vectorBucketName": self.bucket,
            "indexName": self.index,
            "returnMetadata": metadata,
            "returnScores": scores,
        }
        if vector is not None:
            kw["queryVector"] = {"float32": vector}
        if text:
            kw["queryTexts"] = [
                {"text": text[:S3V_QUERY_TEXT_MAX_CHARS], "metadataKey": f} for f in fields
            ]
        if flt:
            kw["filter"] = flt
        if distance:  # returnScores adds nothing to a vector-only query
            kw["returnDistance"] = True
        results: list[dict[str, Any]] = []
        token = None
        t0 = time.perf_counter()
        while len(results) < top_k:
            page = dict(kw, topK=top_k)
            if token:
                page["nextToken"] = token
            resp = call("QueryVectors", self.c.query_vectors, **page)
            results += resp.get("vectors", [])
            token = resp.get("nextToken")
            if not token:
                break
        return results[:top_k], time.perf_counter() - t0


class _ChunkedTestIndex:
    """Puts test records as chunked messages (one Titan call a message, the
    vector reused for each of its chunks: M6 and M7 time writes and deletes,
    not ranking) and maps message keys to their vector keys."""

    def __init__(
        self, index: S3VIndex, embedder: TitanEmbedder, cfg: chunks.ChunkConfig = chunks.DEFAULT
    ) -> None:
        self.index = index
        self.embedder = embedder
        self.cfg = cfg
        self.layouts: dict[str, list[int]] = {}

    def _layout(self, rec: dict[str, Any]) -> list[int]:
        return chunks.layout(chunks.message_parts(rec, self.cfg))

    def put(self, recs: list[dict[str, Any]]) -> None:
        vecs: list[dict[str, Any]] = []
        for r in recs:
            lay = self._layout(r)
            self.layouts[r["key"]] = lay
            v = self.embedder.embed(r["embed_text"])
            vecs += chunks.entries(r, lay, [v] * sum(lay), to_vector_metadata)
        self.index.put_raw(vecs)

    def vector_keys(self, keys: list[str]) -> list[str]:
        """Every vector of the messages put here; chunk 0 of any other message."""
        out: list[str] = []
        for k in keys:
            lay = self.layouts.get(k)
            out += chunks.vector_keys(k, lay) if lay else [chunks.doc_key(k)]
        return out

    def delete(self, keys: list[str]) -> None:
        """Every chunk of each message, as the real indexer deletes searchChunks keys."""
        self.index.delete(self.vector_keys(keys))


class DeltestIndex(_ChunkedTestIndex):
    """Adapts S3VIndex to run_delete_test."""

    def get(self, keys: list[str]) -> list[str]:
        """The messages with any vector still there."""
        found = {chunks.message_key(v["key"]) for v in self.index.get(self.vector_keys(keys))}
        return [k for k in keys if k in found]

    def vectors_of(self, keys: list[str]) -> int:
        return len(self.vector_keys(keys))

    def text_query(self, token: str) -> list[str]:
        res, _ = self.index.query(text=token, top_k=10)
        return [r["key"] for r in chunks.collapse(res)]


class LabeltestIndex(_ChunkedTestIndex):
    """Adapts S3VIndex to run_label_test (M6). A label-test record's `chunks`
    sets its body chunk count (drawn from the corpus), so a relabel rewrites as
    many vectors as a real message of that size would."""

    def _layout(self, rec: dict[str, Any]) -> list[int]:
        subject = int(self.cfg.subject_vector and bool(rec.get("subject")))
        return [int(rec.get("chunks") or 1), subject]

    def get_full(self, keys: list[str]) -> list[dict[str, Any]]:
        return self.index.get(self.vector_keys(keys), data=True, metadata=True)

    def rewrite(self, vectors: list[dict[str, Any]]) -> int:
        return self.index.put_raw(vectors)

    def keys_with_label(self, label: str, vector: Any, top_k: int) -> list[str]:
        """Query-side visibility: the messages a label filter returns. It asks
        for each message's body chunk 0 only, one vector a message, so a
        thread's chunk count can't push messages past the query's topK."""
        vec = vector.get("float32") if isinstance(vector, dict) else vector
        flt = {"$and": [{"labels": label}, {"kind": "body"}, {"chunk": 0}]}
        res, _ = self.index.query(vector=vec, flt=flt, top_k=min(top_k, chunks.OVERFETCH_MAX))
        return [r["key"] for r in chunks.collapse(res, top_k)]

    def labels_by_vector(self, keys: list[str]) -> list[list[str]]:
        """Store-side: every vector of these messages, read back by key."""
        got = self.index.get(self.vector_keys(keys), metadata=True)
        return [list((v.get("metadata") or {}).get("labels") or []) for v in got]


class AwsCloud:
    """The real side of teardown and inventory (see tests/fakecloud.py)."""

    PROJECT = "jmail-spike-search"
    LOG_GROUP = "/aws/codebuild/jmail-spike-search"
    ROLE_PATH = "/jmail-spike/"

    def __init__(
        self,
        sess: boto3.Session,
        account_id: str,
        vector_bucket: str | None,
        results_dir: Path,
        tf_vars: list[str],
    ) -> None:
        self.s = sess
        self.account = account_id
        self.bucket = f"jmail-spike-search-{account_id}"
        # Terraform's state and the stored config; made by `make
        # spike-state-bucket`, outside Terraform, and deleted last.
        self.state_bucket = f"jmail-spike-tfstate-{account_id}"
        self.vector_bucket = vector_bucket
        self.results_dir = results_dir
        self.tf_vars = tf_vars
        self.cb = client(sess, "codebuild")
        self.s3 = client(sess, "s3")
        self.s3v = client(sess, "s3vectors")
        self.sfn = client(sess, "stepfunctions")

    # --- teardown ---
    def running_builds(self) -> list[str]:
        ids = self.list_builds()
        if not ids:
            return []
        builds = self.cb.batch_get_builds(ids=ids[:CODEBUILD_BATCH_MAX_IDS]).get("builds", [])
        return [b["id"] for b in builds if b.get("buildStatus") == "IN_PROGRESS"]

    def stop_build(self, build_id: str) -> None:
        self.cb.stop_build(id=build_id)

    def state_machine_arn(self) -> str:
        from .orchestrator import state_machine_arn

        return state_machine_arn(self.s.region_name, self.account)

    def state_machines(self) -> list[str]:
        try:
            self.sfn.describe_state_machine(stateMachineArn=self.state_machine_arn())
        except self.sfn.exceptions.StateMachineDoesNotExist:
            return []
        return [self.PROJECT]

    def running_executions(self) -> list[str]:
        from .orchestrator import running_executions

        if not self.state_machines():
            return []
        return running_executions(self.sfn, self.state_machine_arn())

    def stop_execution(self, execution_arn: str) -> None:
        self.sfn.stop_execution(
            executionArn=execution_arn, error="Stopped", cause="make spike-teardown"
        )

    def fetch_results(self) -> bool:
        from .results import fetch_results

        try:
            fetch_results(self.s, self.bucket, self.results_dir, self.PROJECT, self.LOG_GROUP)
            return True
        except Exception as exc:  # reported, and teardown refuses unless FORCE=1
            print(f"fetching results failed: {exc}")
            return False

    def results_present(self) -> bool:
        return any(self.results_dir.glob("vectors=*/*/report.md"))

    def list_indexes(self) -> list[str]:
        if not self.vector_bucket or not self._vector_bucket_exists():
            return []
        out, token = [], None
        while True:
            kw = {"vectorBucketName": self.vector_bucket}
            if token:
                kw["nextToken"] = token
            resp = self.s3v.list_indexes(**kw)
            out += [i["indexName"] for i in resp.get("indexes", [])]
            token = resp.get("nextToken")
            if not token:
                return out

    def delete_index(self, name: str) -> float:
        t0 = time.perf_counter()
        self.s3v.delete_index(vectorBucketName=self.vector_bucket, indexName=name)
        return time.perf_counter() - t0

    def _bucket_exists(self, bucket: str | None = None) -> bool:
        try:
            self.s3.head_bucket(Bucket=bucket or self.bucket, ExpectedBucketOwner=self.account)
            return True
        except self.s3.exceptions.ClientError:
            return False

    def _versions(self, bucket: str) -> list[tuple[str, str]]:
        if not self._bucket_exists(bucket):
            return []
        out: list[tuple[str, str]] = []
        for page in self.s3.get_paginator("list_object_versions").paginate(Bucket=bucket):
            for v in page.get("Versions", []) + page.get("DeleteMarkers", []):
                out.append((v["Key"], v["VersionId"]))
        return out

    def _delete_versions(self, bucket: str, batch: list[tuple[str, str]]) -> None:
        self.s3.delete_objects(
            Bucket=bucket,
            Delete={"Objects": [{"Key": k, "VersionId": v} for k, v in batch], "Quiet": True},
        )

    def _uploads(self, bucket: str) -> list[tuple[str, str]]:
        if not self._bucket_exists(bucket):
            return []
        resp = self.s3.list_multipart_uploads(Bucket=bucket)
        return [(u["Key"], u["UploadId"]) for u in resp.get("Uploads", [])]

    def list_object_versions(self) -> list[tuple[str, str]]:
        return self._versions(self.bucket)

    def delete_object_versions(self, batch: list[tuple[str, str]]) -> None:
        self._delete_versions(self.bucket, batch)

    def list_multipart_uploads(self) -> list[tuple[str, str]]:
        return self._uploads(self.bucket)

    def abort_multipart_upload(self, key: str, upload_id: str) -> None:
        self.s3.abort_multipart_upload(Bucket=self.bucket, Key=key, UploadId=upload_id)

    def state_bucket_exists(self) -> bool:
        return self._bucket_exists(self.state_bucket)

    def list_state_versions(self) -> list[tuple[str, str]]:
        return self._versions(self.state_bucket)

    def delete_state_versions(self, batch: list[tuple[str, str]]) -> None:
        self._delete_versions(self.state_bucket, batch)

    def list_state_uploads(self) -> list[tuple[str, str]]:
        return self._uploads(self.state_bucket)

    def abort_state_upload(self, key: str, upload_id: str) -> None:
        self.s3.abort_multipart_upload(Bucket=self.state_bucket, Key=key, UploadId=upload_id)

    def delete_state_bucket(self) -> None:
        self.s3.delete_bucket(Bucket=self.state_bucket, ExpectedBucketOwner=self.account)

    def list_builds(self) -> list[str]:
        if not self.codebuild_projects():
            return []
        out: list[str] = []
        for page in self.cb.get_paginator("list_builds_for_project").paginate(
            projectName=self.PROJECT
        ):
            out += page.get("ids", [])
        return out

    def batch_delete_builds(self, ids: list[str]) -> None:
        self.cb.batch_delete_builds(ids=ids)

    def terraform_destroy(self) -> None:
        subprocess.run(
            [
                "terraform",
                f"-chdir={SPIKE_DIR / 'infra'}",
                "destroy",
                "-auto-approve",
                *self.tf_vars,
            ],
            check=True,
        )

    def local_paths(self) -> list[str]:
        # infra/terraform.tfstate* (the plan's pattern): the state, its backup and
        # any timestamped backups Terraform leaves.
        states = sorted(f"infra/{p.name}" for p in (SPIKE_DIR / "infra").glob("terraform.tfstate*"))
        candidates = ["infra/.terraform", "infra/tfplan", "dist", "data"]
        return states + [p for p in candidates if (SPIKE_DIR / p).exists()]

    def delete_local_path(self, path: str) -> None:
        full = (SPIKE_DIR / path).resolve()
        if SPIKE_DIR not in full.parents:
            raise ValueError(f"refusing to delete outside the spike folder: {full}")
        if full.is_dir():
            shutil.rmtree(full)
        else:
            full.unlink(missing_ok=True)

    # --- inventory ---
    def tagged_resources(self) -> list[str]:
        tag = client(self.s, "resourcegroupstaggingapi")
        out: list[str] = []
        for page in tag.get_paginator("get_resources").paginate(
            TagFilters=[{"Key": "jmail:spike", "Values": ["search"]}]
        ):
            out += [r["ResourceARN"] for r in page.get("ResourceTagMappingList", [])]
        return out

    def resource_exists(self, arn: str) -> bool:
        service = arn.split(":")[2]
        name = arn.split(":")[-1].split("/")[-1]
        checks = {
            "codebuild": lambda: bool(self.codebuild_projects()),
            "states": lambda: bool(self.state_machines()),
            "s3": lambda: self._bucket_exists(name),
            "s3vectors": lambda: bool(self.vector_buckets()),
            "logs": lambda: bool(self.log_groups()),
            "iam": lambda: bool(self.iam_roles()),
            "budgets": lambda: bool(self.budgets()),
        }
        check = checks.get(service)
        return check() if check else bool(name)  # unknown kinds count as found

    def codebuild_projects(self) -> list[str]:
        names = self.cb.batch_get_projects(names=[self.PROJECT]).get("projects", [])
        return [p["name"] for p in names]

    def builds_for_project(self) -> list[str]:
        return self.list_builds()

    def iam_roles(self) -> list[str]:
        iam = client(self.s, "iam")
        return [r["RoleName"] for r in iam.list_roles(PathPrefix=self.ROLE_PATH).get("Roles", [])]

    def bucket_exists(self) -> bool:
        return self._bucket_exists()

    def _vector_bucket_exists(self) -> bool:
        return self.vector_bucket in self.vector_buckets()

    def vector_buckets(self) -> list[str]:
        resp = self.s3v.list_vector_buckets(prefix="jmail-spike")
        return [b["vectorBucketName"] for b in resp.get("vectorBuckets", [])]

    def vector_indexes(self, bucket: str) -> list[str]:
        resp = self.s3v.list_indexes(vectorBucketName=bucket)
        return [i["indexName"] for i in resp.get("indexes", [])]

    def log_groups(self) -> list[str]:
        logs = client(self.s, "logs")
        resp = logs.describe_log_groups(logGroupNamePrefix="/aws/codebuild/jmail-spike")
        return [g["logGroupName"] for g in resp.get("logGroups", [])]

    def budgets(self) -> list[str]:
        b = client(self.s, "budgets")
        resp = b.describe_budgets(AccountId=self.account)
        return [
            x["BudgetName"]
            for x in resp.get("Budgets", [])
            if x["BudgetName"].startswith("jmail-spike")
        ]

    def bedrock_jobs(self) -> list[str]:
        bedrock = client(self.s, "bedrock")
        resp = bedrock.list_model_invocation_jobs(nameContains="jmail-spike")
        return [j["jobName"] for j in resp.get("invocationJobSummaries", [])]

    def ssm_parameters(self) -> list[str]:
        ssm = client(self.s, "ssm")
        resp = ssm.describe_parameters(
            ParameterFilters=[{"Key": "Path", "Option": "Recursive", "Values": ["/jmail-spike/"]}]
        )
        return [p["Name"] for p in resp.get("Parameters", [])]
