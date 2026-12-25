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
TITAN_PRICE_PER_M = 0.026  # USD per million tokens, Sydney (Price List, 2026-12-21)
S3V_PUT_PER_GB = 0.219
S3V_QUERY_PER_M = 2.70  # USD per million queries (SEARCH-SPIKE.md, section 4)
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

# Claude Haiku 5.5: 1M-token context, 128K output tokens
# (https://platform.claude.com/docs/en/models/haiku-5-5/overview).
# Claude Haiku 4.5: 200K-token context, 64K output tokens. The spike's prompts
# are a few thousand tokens and replies are capped at LLM_MAX_TOKENS, well
# inside both; replies cut off at the cap are counted in the ledger as "truncated".
LLM_MAX_TOKENS = 1024


# --- The model: one preset per au. inference profile, chosen when a run starts
# (`make ... LLM=<name>`, SPIKE_LLM in the build). Only au. profiles by
# default, as we prefer to keep personal mail in Australia; Terraform's
# llm_profiles allows exactly these (tests/test_infra_llm.py checks the
# two agree). Prices are USD per million tokens, au. regional rate (Price
# List, 2026-12-21). ---


@dataclass(frozen=True)
class LlmPreset:
    profile_id: str
    foundation_model_id: str  # what the au. profile routes to (IAM)
    price_in: float
    price_out: float
    effort: str  # sent as output_config.effort; "" = never sent
    cap_usd: float  # model spend a stage may reach
    quota_name: str  # Service Quotas name, checked by preflight
    supports_effort: bool


LLM_PRESETS = {
    "haiku-5-5": LlmPreset(
        profile_id="au.anthropic.claude-haiku-5-5",
        foundation_model_id="anthropic.claude-haiku-5-5",
        price_in=0.11,
        price_out=0.55,
        effort="low",
        cap_usd=3.0,
        quota_name="Anthropic Claude Haiku 5.5",
        supports_effort=True,
    ),
    # Rejects output_config.effort, so neither effort nor thinking is sent.
    # Ten times Haiku 5.5's price, hence the higher cap: its paraphrase-style
    # queries often fail the leakage guard, so stage 1's known-item generation
    # alone is about $6 (SEARCH-SPIKE.md, section 4). Raised from $12 to $16:
    # stage 1's chunked rerun topped up three styles and regraded new results,
    # and the cap covers every run of a stage.
    "haiku-4-5": LlmPreset(
        profile_id="au.anthropic.claude-haiku-4-5-20251001-v1:0",
        foundation_model_id="anthropic.claude-haiku-4-5-20251001-v1:0",
        price_in=1.10,
        price_out=5.50,
        effort="",
        cap_usd=16.0,
        quota_name="Anthropic Claude Haiku 4.5",
        supports_effort=False,
    ),
}
# SPIKE_LLM_CAP_USD (LLM_CAP_USD= in make, local runs only) replaces the preset's
# cap for one run, up to this, so more can be spent only on purpose. The owner
# approved $50 for the whole spike (2026-12-24).
LLM_CAP_CEILING_USD = 30.0
# The rerank step's own cap over all its runs of a stage, apart from Claude's.
# SPIKE_RERANK_CAP_USD (RERANK_CAP_USD= in make, local runs only) replaces it for
# one run, up to the ceiling.
RERANK_CAP_USD = 1.00
RERANK_CAP_CEILING_USD = 3.00
DEFAULT_LLM = "haiku-5-5"  # the Makefile's LLM default must match (tests/test_make.py)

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


def llm_preset(name: str) -> LlmPreset:
    if name not in LLM_PRESETS:
        raise ConfigError(
            f"unknown model {name!r}: choose LLM= one of {', '.join(sorted(LLM_PRESETS))}"
        )
    return LLM_PRESETS[name]


@dataclass(frozen=True)
class Config:
    bucket: str
    vector_bucket: str
    jmap_blob_bucket: str
    jmap_account_id: str
    llm: str = DEFAULT_LLM
    llm_model_id: str = LLM_PRESETS[DEFAULT_LLM].profile_id
    region: str = "ap-southeast-2"
    # The index for chunked vectors. The first stage 1 run's one-vector index
    # was spike-main; a new name keeps the two apart.
    index: str = "spike-chunks"
    jmap_table: str = "jmap-service-email-data-test"
    embed_model_id: str = "amazon.titan-embed-text-v2:0"
    embed_tpm: int = 280_000
    llm_price_in: float = LLM_PRESETS[DEFAULT_LLM].price_in
    llm_price_out: float = LLM_PRESETS[DEFAULT_LLM].price_out
    llm_effort: str = LLM_PRESETS[DEFAULT_LLM].effort
    llm_cap_usd: float = LLM_PRESETS[DEFAULT_LLM].cap_usd
    rerank_cap_usd: float = RERANK_CAP_USD
    fresh: bool = False  # rebuild stale work (another model's, or from changed inputs)
    seed: int = 20261221
    vectors: str = "real"
    cold_probes: int = 5
    cold_sleep_s: int = 35 * 60
    # Known-item targets a style may try before it stops short of its quota
    # (the shortfall is then reported as not measured).
    gen_max_tried: int = 1000
    # How messages become vectors (chunks.ChunkConfig; SEARCH-SPIKE.md, "Mapping
    # to our metadata"). The defaults are the real indexer's, with the plan's
    # deviations. Any change names a different scheme, which needs its own index.
    chunk_unit: str = "slice"
    chunk_chars: int = 4000
    chunk_overlap: int = 2
    chunk_elide: str = "fixed"
    subject_vector: bool = True

    @property
    def chunking(self):  # -> chunks.ChunkConfig (imported here: chunks imports config)
        from .chunks import ChunkConfig

        return ChunkConfig(
            unit=self.chunk_unit,
            chars=self.chunk_chars,
            overlap=self.chunk_overlap,
            elide=self.chunk_elide,
            subject_vector=self.subject_vector,
        )

    @classmethod
    def from_env(cls, env: Mapping[str, str] | None = None) -> Config:
        env = os.environ if env is None else env
        required = {
            "bucket": "SPIKE_BUCKET",
            "vector_bucket": "SPIKE_VECTOR_BUCKET",
            "jmap_blob_bucket": "JMAP_BLOB_BUCKET",
            "jmap_account_id": "JMAP_ACCOUNT_ID",
        }
        missing = [v for v in required.values() if not env.get(v)]
        if missing:
            raise ConfigError(f"missing configuration: {', '.join(missing)}")
        if "LLM_MODEL_ID" in env:
            raise ConfigError("LLM_MODEL_ID is no longer used: choose the model with SPIKE_LLM")
        kw: dict[str, object] = {k: env[v] for k, v in required.items()}
        name = env.get("SPIKE_LLM", DEFAULT_LLM)
        preset = llm_preset(name)
        kw.update(
            llm=name,
            llm_model_id=preset.profile_id,
            llm_price_in=preset.price_in,
            llm_price_out=preset.price_out,
            llm_effort=preset.effort,
            llm_cap_usd=preset.cap_usd,
        )
        fresh = env.get("SPIKE_FRESH", "0")
        if fresh not in ("0", "1"):
            raise ConfigError(f"SPIKE_FRESH must be 0 or 1, not {fresh!r}")
        kw["fresh"] = fresh == "1"
        subject = env.get("SUBJECT_VECTOR", "1")
        if subject not in ("0", "1"):
            raise ConfigError(f"SUBJECT_VECTOR must be 0 or 1, not {subject!r}")
        kw["subject_vector"] = subject == "1"
        optional = {
            "region": ("AWS_REGION", str),
            "index": ("SPIKE_INDEX", str),
            "jmap_table": ("JMAP_TABLE", str),
            "embed_model_id": ("EMBED_MODEL_ID", str),
            "embed_tpm": ("EMBED_TPM", int),
            "llm_price_in": ("LLM_PRICE_IN", float),
            "llm_price_out": ("LLM_PRICE_OUT", float),
            "llm_effort": ("LLM_EFFORT", str),
            "llm_cap_usd": ("SPIKE_LLM_CAP_USD", float),
            "rerank_cap_usd": ("SPIKE_RERANK_CAP_USD", float),
            "seed": ("SPIKE_SEED", int),
            "vectors": ("VECTORS", str),
            "cold_probes": ("COLD_PROBES", int),
            "cold_sleep_s": ("COLD_SLEEP_S", int),
            "gen_max_tried": ("SPIKE_GEN_MAX_TRIED", int),
            "chunk_unit": ("CHUNK_UNIT", str),
            "chunk_chars": ("CHUNK_CHARS", int),
            "chunk_overlap": ("CHUNK_OVERLAP", int),
            "chunk_elide": ("CHUNK_ELIDE", str),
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
        if not 0 < cfg.llm_cap_usd <= LLM_CAP_CEILING_USD:  # refuses nan too
            raise ConfigError(
                f"SPIKE_LLM_CAP_USD must be over 0 and at most {LLM_CAP_CEILING_USD:.0f} (USD), "
                f"not {cfg.llm_cap_usd}"
            )
        if not 0 < cfg.rerank_cap_usd <= RERANK_CAP_CEILING_USD:
            raise ConfigError(
                f"SPIKE_RERANK_CAP_USD must be over 0 and at most {RERANK_CAP_CEILING_USD:.0f} "
                f"(USD), not {cfg.rerank_cap_usd}"
            )
        if not cfg.llm_model_id.startswith("au."):
            raise ConfigError(
                "the model must be an au. inference profile so personal mail stays in "
                f"Australia; {name} is {cfg.llm_model_id}"
            )
        if cfg.llm_effort and not preset.supports_effort:
            raise ConfigError(f"{name} rejects an effort setting: unset LLM_EFFORT")
        if cfg.vectors not in ("real", "synthetic"):
            raise ConfigError(f"VECTORS must be real or synthetic, not {cfg.vectors}")
        try:
            cfg.chunking  # noqa: B018 (validates the chunk settings)
        except ValueError as exc:
            raise ConfigError(str(exc)) from exc
        return cfg
