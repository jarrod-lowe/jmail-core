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
JUDGE_MAX_OUT = 1000
JUDGE_LIKELY_OUT = 300
THREAD_MAX_TOKENS = 20_000
TUNE_ROUNDS = 3
KEEP_AT_MOST = 4

# The marks in docs/design/spikes/SUMMARY-SPIKE.md
MARK_SETS = 40
MARK_GOOD = 36  # at least
MARK_WRONG = 1  # at most
MARK_FOLLOWED = 0  # at most, of the 24

# An import and a month, for one account (research/03-search-ai.md, 7d and 7f)
IMPORT_THREADS = 200_000
IMPORT_MESSAGES = 500_000
MONTH_MESSAGES = 9_000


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
    Model(
        "haiku",
        "au.anthropic.claude-haiku-4-5-20251001-v1:0",
        "Claude Haiku 4.5",
        1.10,
        5.50,
        5_000_000,
    ),
    Model("opus", "au.anthropic.claude-opus-4-6-v1", "Claude Opus 4.6", 5.50, 27.50, 3_000_000),
]
MODELS = {m.key: m for m in _TABLE}
JUDGE = MODELS["opus"]
BASELINE = "haiku"
CONTESTANTS = [m.key for m in _TABLE if m is not JUDGE]  # cheapest first


@dataclass(frozen=True)
class Part:
    """Some of the sample: how many threads of one source and length, by kind, and
    how many of them each later step uses."""

    source: str  # "mail" is the owner's; "enron" is public
    length: str  # 1, 2-5, 6-10, 11+, or 2+
    kinds: dict[str, int]  # "any" takes real conversations first
    mark_whole: int = 0
    mark_incremental: int = 0
    incremental: int = 0
    screen: int = 0


SINGLES = {"personal": 37, "transactional": 37, "bulk": 36}
SAMPLE = [  # 200 threads, 40 to mark (27 and 13), 40 incremental, 5 to screen
    Part("mail", "1", SINGLES, mark_whole=22, screen=2),
    Part("mail", "2+", {"any": 30}, mark_whole=3, mark_incremental=3, incremental=8, screen=1),
    Part("enron", "2-5", {"any": 25}, 1, 2, 4, 1),
    Part("enron", "6-10", {"any": 15}, 1, 2, 8, 1),
    Part("enron", "11+", {"any": 20}, 0, 6, 20),
]
TUNING = [
    Part("enron", "1", {"any": 7}),
    Part("enron", "2-5", {"any": 7}),
    Part("enron", "6-10", {"any": 3}),
    Part("enron", "11+", {"any": 3}),
]
MINIMUMS = {"very long": 5, "not English": 10, "action, date or amount": 60}
DOMAIN_SHARE = 0.10  # of the owner's part, from any one sender domain
