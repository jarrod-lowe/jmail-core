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
