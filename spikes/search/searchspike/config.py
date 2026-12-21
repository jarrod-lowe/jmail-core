"""Run configuration, from environment variables (set by CodeBuild or the Makefile).

Missing configuration is an error, never a cue to carry on quietly.
"""

from __future__ import annotations

import os
from collections.abc import Mapping
from dataclasses import dataclass

STAGE_CAPS = {  # USD, parse estimate
    "stage1": 8.0,
    "stage2a": 10.0,
    "stage2b": 15.0,
    "confirm-a": 10.0,
    "confirm-b": 15.0,
}
LLM_CAP_PER_STAGE = 3.0
TITAN_PRICE_PER_M = 0.026  # USD per million tokens, Sydney (Price List, 2026-12-21)
S3V_PUT_PER_GB = 0.219
EMBED_QUOTA_TPM = 300_000  # Titan V2 on-demand tokens a minute (not adjustable)

# M8 pass marks (SEARCH-SPIKE.md M8): loading 500k messages into S3 Vectors
# (PutVectors time and cost, embedding excluded). Green at or under the green
# marks, amber up to the red marks, red beyond. Change them here only.
LOADING_MARKS = {"green_hours": 4.0, "green_usd": 5.0, "red_hours": 24.0, "red_usd": 15.0}

# --- Documented AWS request limits (checked 2026-12-21). Every call the spike
# makes is kept inside these; change them here only. ---

# S3 Vectors: https://docs.aws.amazon.com/AmazonS3/latest/userguide/s3-vectors-limitations.html
# (per-call counts also in the API reference, e.g.
# https://docs.aws.amazon.com/AmazonS3/latest/API/API_S3VectorBuckets_PutVectors.html)
S3V_PUT_MAX_VECTORS = 500  # vectors per PutVectors call
S3V_DELETE_MAX_VECTORS = 500  # vectors per DeleteVectors call
S3V_GET_MAX_VECTORS = 100  # vectors per GetVectors call
S3V_REQUEST_MAX_BYTES = 20 * 1024 * 1024  # request payload, 20 MiB
# What a PutVectors batch may measure, as the JSON the SDK sends: 2 MiB under
# the limit for headers, envelope and any difference in float formatting.
S3V_PUT_BATCH_BYTES = 18 * 1024 * 1024
S3V_QUERY_MAX_TOP_K = 10_000  # topK per QueryVectors request
S3V_QUERY_MAX_TEXTS = 10  # full-text fields searched per QueryVectors request
S3V_QUERY_TEXT_MAX_CHARS = 1024  # characters per queryTexts entry
S3V_FILTER_MAX_CONDITIONS = 100  # filter constraints per QueryVectors request
S3V_METADATA_TOTAL_BYTES = 100 * 1024  # total metadata per vector
S3V_METADATA_FILTERABLE_BYTES = 40 * 1024  # filterable metadata per vector
S3V_METADATA_STRING_BYTES = 2 * 1024  # per filterable string value
S3V_MAX_NON_FILTERABLE_KEYS = 10  # non-filterable metadata keys per index
S3V_MAX_TEXT_FIELDS = 10  # full-text searchable metadata keys per index
S3V_TEXT_FIELD_MAX_BYTES = 100 * 1024  # one full-text searchable field

# Titan Text Embeddings V2: 8,192 tokens or 50,000 characters of input.
# https://docs.aws.amazon.com/bedrock/latest/userguide/titan-embedding-models.html
TITAN_MAX_INPUT_TOKENS = 8_192
TITAN_MAX_INPUT_CHARS = 50_000
# What the spike sends: about 8,000 tokens of English. Text that tokenises
# denser than that (CJK, base64) is rejected by Titan and halved until it fits.
EMBED_MAX_CHARS = 30_000
EMBED_MIN_CHARS = 500  # never shortened below this: the rejection is then raised

# Claude Haiku 5.5: 1M-token context, 128K output tokens. The spike's prompts
# are a few thousand tokens and replies are capped at LLM_MAX_TOKENS; replies
# cut off at the cap are counted in the ledger as "truncated".
# https://platform.claude.com/docs/en/models/haiku-5-5/overview
LLM_CONTEXT_TOKENS = 1_000_000
LLM_MAX_OUTPUT_TOKENS = 128_000
LLM_MAX_TOKENS = 1024

# S3 PutObject: one PUT takes up to 5 GB; upload_file switches to multipart
# itself. https://docs.aws.amazon.com/AmazonS3/latest/userguide/upload-objects.html
S3_PUT_MAX_BYTES = 5 * 1024**3
# S3 DeleteObjects: up to 1,000 keys a request.
# https://docs.aws.amazon.com/AmazonS3/latest/API/API_DeleteObjects.html
S3_DELETE_MAX_KEYS = 1000
# CodeBuild BatchGetBuilds and BatchDeleteBuilds: up to 100 ids a call.
# https://docs.aws.amazon.com/codebuild/latest/APIReference/API_BatchDeleteBuilds.html
CODEBUILD_BATCH_MAX_IDS = 100
# CloudWatch Logs: 1,024 KB a log event. The spike writes only stdout, which
# CodeBuild ships; it reads with GetLogEvents, which pages.
# https://docs.aws.amazon.com/AmazonCloudWatch/latest/logs/cloudwatch_limits_cwl.html
# SQS: not used.


class ConfigError(RuntimeError):
    pass


@dataclass(frozen=True)
class Config:
    bucket: str
    vector_bucket: str
    jmap_blob_bucket: str
    jmap_account_id: str
    llm_model_id: str
    region: str = "ap-southeast-2"
    index: str = "spike-main"
    jmap_table: str = "jmap-service-email-data-test"
    embed_model_id: str = "amazon.titan-embed-text-v2:0"
    embed_tpm: int = 280_000
    llm_price_in: float = 0.11
    llm_price_out: float = 0.55
    llm_effort: str = "low"
    seed: int = 20261221
    vectors: str = "real"
    cold_probes: int = 5
    cold_sleep_s: int = 35 * 60

    @classmethod
    def from_env(cls, env: Mapping[str, str] | None = None) -> Config:
        env = os.environ if env is None else env
        required = {
            "bucket": "SPIKE_BUCKET",
            "vector_bucket": "SPIKE_VECTOR_BUCKET",
            "jmap_blob_bucket": "JMAP_BLOB_BUCKET",
            "jmap_account_id": "JMAP_ACCOUNT_ID",
            "llm_model_id": "LLM_MODEL_ID",
        }
        missing = [v for v in required.values() if not env.get(v)]
        if missing:
            raise ConfigError(f"missing configuration: {', '.join(missing)}")
        kw: dict[str, object] = {k: env[v] for k, v in required.items()}
        optional = {
            "region": ("AWS_REGION", str),
            "index": ("SPIKE_INDEX", str),
            "jmap_table": ("JMAP_TABLE", str),
            "embed_model_id": ("EMBED_MODEL_ID", str),
            "embed_tpm": ("EMBED_TPM", int),
            "llm_price_in": ("LLM_PRICE_IN", float),
            "llm_price_out": ("LLM_PRICE_OUT", float),
            "llm_effort": ("LLM_EFFORT", str),
            "seed": ("SPIKE_SEED", int),
            "vectors": ("VECTORS", str),
            "cold_probes": ("COLD_PROBES", int),
            "cold_sleep_s": ("COLD_SLEEP_S", int),
        }
        # Unset means the default. Set but empty is an error, except LLM_EFFORT,
        # where empty means "don't send output_config.effort" (the runbook's
        # recovery if Bedrock rejects it).
        empty_ok = {"LLM_EFFORT"}
        for name, (var, conv) in optional.items():
            if var not in env:
                continue
            value = env[var]
            if value == "" and var not in empty_ok:
                raise ConfigError(f"{var} is set but empty: unset it for the default")
            try:
                kw[name] = conv(value)
            except ValueError as exc:
                raise ConfigError(f"{var}: {value!r} is not a valid {conv.__name__}") from exc
        cfg = cls(**kw)  # type: ignore[arg-type]
        model = cfg.llm_model_id.split("inference-profile/")[-1]
        if not model.startswith("au."):
            raise ConfigError(
                "LLM_MODEL_ID must be an au. inference profile so personal mail stays in "
                f"Australia; got {cfg.llm_model_id}"
            )
        if cfg.vectors not in ("real", "synthetic"):
            raise ConfigError(f"VECTORS must be real or synthetic, not {cfg.vectors}")
        return cfg
