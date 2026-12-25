"""The models, prices and limits: one table, changed here only."""

from __future__ import annotations

from dataclasses import dataclass, field
from pathlib import Path
from typing import Any

SPIKE_DIR = Path(__file__).resolve().parent.parent
DATA = SPIKE_DIR / "data"  # git-ignored: Enron and its summaries, never committed
RESULTS = SPIKE_DIR / "results"  # git-ignored: totals only
PROMPTS = SPIKE_DIR / "prompts"

REGION = "ap-southeast-2"
CAP_USD = 17.0  # every run together (the owner's cap)
SEED = 20261225
WORKERS = 8

SUMMARY_MAX_OUT = 80
SUMMARY_LIKELY_OUT = 40
THREAD_MAX_TOKENS = 20_000
TUNE_ROUNDS = 3
BODY_TOKENS = 1_500  # of a thread, shown to the owner unless they ask for more


@dataclass(frozen=True)
class Model:
    key: str
    id: str
    name: str
    price_in: float  # USD per million tokens, on demand (price list, 2026-12-25)
    price_out: float
    tpm: int  # the account's quota (checked 2026-12-25)
    rpm: int = 200  # checked for the Nova models only; a safe guess for the rest
    extra: dict[str, Any] = field(default_factory=dict)  # additionalModelRequestFields


# NVIDIA's own switch for turning reasoning off. We found no AWS page saying how
# Bedrock takes it, so `make smoke` checks it before anything else is spent.
NO_REASONING = {"chat_template_kwargs": {"enable_thinking": False}}

_TABLE = [
    Model("nova-micro", "amazon.nova-micro-v1:0", "Nova Micro", 0.037, 0.148, 200_000),
    Model(
        "nemotron-nano",
        "nvidia.nemotron-nano-3-30b",
        "Nemotron Nano 3 30B",
        0.062,
        0.247,
        100_000_000,
        extra=NO_REASONING,
    ),
    Model("nova-lite", "amazon.nova-lite-v1:0", "Nova Lite", 0.063, 0.252, 200_000),
    Model(
        "nemotron-super",
        "nvidia.nemotron-super-3-120b",
        "Nemotron Super 3 120B",
        0.15,
        0.67,
        100_000_000,
        extra=NO_REASONING,
    ),
    Model("qwen", "qwen.qwen3-next-80b-a3b", "Qwen3 Next 80B", 0.144, 1.236, 100_000_000),
]
MODELS = {m.key: m for m in _TABLE}
CONTESTANTS = [m.key for m in _TABLE]  # cheapest first

# Enron threads to tune the prompt on, by length
TUNING = {"1": 7, "2-5": 7, "6-10": 3, "11+": 3}
