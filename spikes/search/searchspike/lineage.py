"""Recorded lineage: what each artifact was made from, recorded as it is made,
and the one check that decides whether it may be used.

An artifact is made inside `producing()`. While it is open, every read through
the store (checkpoint.ObservedStore: the one read path) is recorded with the
identity of what was read, and the artifact's provenance stamp (its "lineage"
field) holds exactly those reads, plus the model that made it. Nothing lists an
artifact's inputs by hand: the stamp is what the code read.

An artifact is valid only if its stamp exists, its model is the one the reader
expects, and every input it recorded is as it was. Anything else (no stamp,
another model, an input regenerated, added or removed since) is stale. A stale
artifact is never consumed: the step that makes it rebuilds it under FRESH=1,
and any other step stops naming the command that does.

Inside `producing()`, reading another step's work that is stale, or not yet
complete (an incremental input whose completion marker is missing or stale),
raises before anything is saved, so nothing is ever cached from it.

Reads that are deliberately not dependencies go through `not_a_dependency()`
or `untracked()`, naming one of the reasons in NOT_DEPENDENCIES; there is no
other way to leave a read out of a stamp.
"""

from __future__ import annotations

import hashlib
from collections.abc import Callable, Iterator, Mapping
from contextlib import contextmanager
from contextvars import ContextVar
from dataclasses import dataclass, field
from typing import Any

FIELD = "lineage"
ABSENT = "absent"
ADDRESSED_ID = "addressed"


@dataclass(frozen=True)
class Artifact:
    name: str
    step: str  # the step that makes it
    model: bool = True  # made with the stage's model (False: model-free)
    stamped: bool = True  # False: a cache valid by its address, written as it goes
    # Written a piece at a time: complete only once this marker is valid. A
    # step other than the one that makes the marker may not read it before then.
    completed_by: str | None = None
    # Made from the index's contents: records the index's vector scheme
    # (paths.scheme_key) as an input, so it is stale once the index holds
    # other vectors. Generated query sets are not: they are reused.
    indexed: bool = True
    # How it is made, where that has changed: one made any other way is stale.
    version: str | None = None


# The order a stage runs its steps: a step may rely on the work of those before it.
STEPS = (
    "gen-queries",
    "bench",
    "judge",
    "cold",
    "review",
    "merge",
    "deep",
    "judge-top",
    "judge-top-check",
    "rerank",
    "grade-top",
    "grade-top-check",
    "filtered",
    "filtered-rerank",
    "report",
)
# Steps no stage's chain runs: each is run by hand, if at all.
OPTIONAL_STEPS = (
    "review",
    "merge",
    "deep",
    "judge-top",
    "judge-top-check",
    "rerank",
    "grade-top",
    "grade-top-check",
    "filtered",
    "filtered-rerank",
)
STAGES = ("stage1", "stage2a", "stage2b", "confirm-a", "confirm-b")

QUERIES = ("personal-queries", "enron-queries", "topup-queries")
TOPICS = ("personal-topics", "enron-topics")

ARTIFACTS: tuple[Artifact, ...] = (
    # Personal sets are stage 1's (its bench appends near-miss top-ups to the
    # known-item set, so it is complete once stage 1's top-ups are done);
    # Enron sets are step A's, reused by every later Enron step.
    Artifact("personal-queries", "gen-queries", completed_by="topup-done", indexed=False),
    Artifact("personal-topics", "gen-queries", indexed=False),
    Artifact("enron-queries", "gen-queries", indexed=False),
    Artifact("enron-topics", "gen-queries", indexed=False),
    # A stage 2 step's own near-miss top-ups, chosen from its M4.
    Artifact("topup-queries", "bench", completed_by="topup-done", indexed=False),
    Artifact("topup-done", "bench"),
    # M4's runs, by query: complete once M4 itself is saved from them.
    Artifact("m4-runs", "bench", stamped=False, completed_by="m4"),
    Artifact("m1", "bench", model=False),
    Artifact("m2", "bench", model=False),
    # Its version is how the rare words are chosen (rarewords.py). The m3 step
    # remakes it alone.
    Artifact("m3", "bench", model=False, version="rare-words-in-visible-text"),
    Artifact("m4", "bench"),
    Artifact("m5", "bench"),
    Artifact("m6", "bench", model=False),
    Artifact("m7", "bench", model=False),
    Artifact("m8", "bench", model=False),
    Artifact("m9", "bench", model=False),
    # Topic grades and nDCG, plus the ambiguity checks and adjusted success.
    Artifact("topics", "judge"),
    Artifact("cold", "cold", model=False),
    # The optional human review: the realism check and the judge check.
    Artifact("review", "review"),
    # Optional: M4's saved lists re-scored under other merges (rescore.py).
    Artifact("merge", "merge"),
    # Optional: longer lists for M4's queries, by query (deepen.py).
    Artifact("deep-runs", "deep", stamped=False, completed_by="deep"),
    Artifact("deep", "deep"),
    # Optional: every result in the top 10s that missed, judged (judgetop.py),
    # and the owner's own check of a sample of those verdicts.
    Artifact("judge-top", "judge-top"),
    Artifact("judge-top-check", "judge-top-check"),
    # Optional, and only on the owner's say: the deep lists reranked (rerank.py).
    Artifact("rerank", "rerank"),
    # Optional: the top 10s that missed, graded against the whole query
    # (gradetop.py). M4's marks use it if it is there. And the owner's check of it.
    Artifact("grade-top", "grade-top"),
    Artifact("grade-top-check", "grade-top-check"),
    # Optional, stage 2 on: broad filters split into date windows (filtered.py), and
    # its lists reranked, only on the owner's say. No verdict or mark reads either.
    Artifact("filtered-plan", "filtered", completed_by="filtered"),
    Artifact("filtered-runs", "filtered", stamped=False, completed_by="filtered"),
    Artifact("filtered", "filtered"),
    Artifact("filtered-rerank", "filtered-rerank"),
    # summary.json.
    Artifact("report", "report"),
)

BY_NAME = {a.name: a for a in ARTIFACTS}

# Caches read by address: an entry, once written, never changes (more may be
# added), so a read records that it was there rather than a hash of it.
ADDRESSED = {
    "grades/": "each grade is kept per vector mode, model, query and message, never regraded",
}

# The only reads that are not dependencies, and why. Each is named where it is read.
NOT_DEPENDENCIES = {
    "corpus": (
        "the parsed, embedded and loaded corpus: written by the load steps before "
        "any of these, and too large to rehash on every check"
    ),
    "search-load": (
        "stage 1's keyword queries, used only as search load: M1, M2 and the cold "
        "probes measure the index, whichever queries they send"
    ),
    "llm": (
        "the model's reply cache (each reply is kept under a hash of the profile and "
        "the request) and its spend ledger"
    ),
    "rerank": (
        "the reranker's saved scores (each kept under a hash of the model, the query and "
        "the documents) and its spend ledger"
    ),
    "progress": "progress reporting only",
    "chain": "the build chain's own records: when a wait that spans builds began",
    "work-in-progress": (
        "a step's own saved partial work, which only that step resumes: it holds "
        "what the step has done so far, checked against the run it belongs to, and "
        "the finished artifact is stamped with the reads that made it"
    ),
    "stamp-check": "checking another artifact's stamp: the artifact itself is the input",
}


def digest(data: bytes | None) -> str:
    """A file's identity: a hash of its stored bytes ("absent" if it isn't there)."""
    return ABSENT if data is None else hashlib.sha256(data).hexdigest()[:16]


def addressed(key: str) -> bool:
    return any(key.startswith(p) for p in ADDRESSED)


def identity(key: str, data: bytes | None) -> str:
    """What a read of `key` returning `data` records."""
    if data is not None and addressed(key):
        return ADDRESSED_ID
    return digest(data)


def listing_key(prefix: str) -> str:
    return f"{prefix}*"


def listing_identity(keys: list[str]) -> str:
    return hashlib.sha256("\n".join(sorted(keys)).encode()).hexdigest()[:16]


def stamp(
    model: str | None, inputs: Mapping[str, str], version: str | None = None
) -> dict[str, Any]:
    """The provenance of an artifact: its model, each input's identity and, if
    it has one, the version of how it is made."""
    out: dict[str, Any] = {"model": model, "inputs": dict(sorted(inputs.items()))}
    return {**out, "version": version} if version else out


def check(
    artifact: Any,
    model: str | None,
    current: Callable[[str], str] | Mapping[str, str],
    version: str | None = None,
) -> str | None:
    """Why the artifact is stale, or None if it is valid: made by `model` (None
    accepts any), by `version` of how it is made (None: it has none), and every
    input it recorded is as `current` says it is now."""
    found = artifact.get(FIELD) if isinstance(artifact, Mapping) else None
    if not found:
        return "it has no provenance stamp, so what made it is unknown"
    if model is not None and found.get("model") != model:
        return f"it was made by {found.get('model') or 'an unknown model'}, not {model}"
    if version is not None and found.get("version") != version:
        return f"it was made by {found.get('version') or 'an earlier version'}, not {version}"
    now = current if callable(current) else (lambda k: current.get(k, ABSENT))
    recorded = found.get("inputs") or {}
    changed = sorted(k for k, v in recorded.items() if now(k) != v)
    if changed:
        return "its inputs have changed since it was made: " + ", ".join(changed)
    return None


# --- recording ---


@dataclass
class Production:
    """An artifact being made: what it has read so far."""

    key: str
    stage: str
    step: str
    model: str | None
    guard: Callable[[str], None] | None = None
    # Each input's identity (None: seen to exist, hashed when saved).
    reads: dict[str, str | None] = field(default_factory=dict)
    untracked: dict[str, str] = field(default_factory=dict)  # key -> reason
    guarded: set[str] = field(default_factory=set)


_active: ContextVar[tuple[Production, ...]] = ContextVar("lineage_active", default=())
_reason: ContextVar[str | None] = ContextVar("lineage_reason", default=None)


@contextmanager
def producing(
    key: str,
    *,
    stage: str,
    step: str,
    model: str | None,
    guard: Callable[[str], None] | None = None,
) -> Iterator[Production]:
    """Record every store read made while the artifact at `key` is made.
    `guard(key)` is called once for each input, and may raise to stop it."""
    p = Production(key, stage, step, model, guard)
    token = _active.set((*_active.get(), p))
    try:
        yield p
    finally:
        _active.reset(token)


@contextmanager
def not_a_dependency(reason: str) -> Iterator[None]:
    """The escape hatch: reads in here are not recorded, for a named reason."""
    if reason not in NOT_DEPENDENCIES:
        raise ValueError(f"not a known reason for an untracked read: {reason!r}")
    token = _reason.set(reason)
    try:
        yield
    finally:
        _reason.reset(token)


def untracked(store: Any, reason: str) -> Untracked:
    """The escape hatch for a whole store: its reads are never dependencies."""
    if reason not in NOT_DEPENDENCIES:
        raise ValueError(f"not a known reason for an untracked read: {reason!r}")
    return Untracked(store, reason)


class Untracked:
    """A view of a store whose reads are not recorded, for a named reason."""

    def __init__(self, store: Any, reason: str) -> None:
        self.store = store
        self.reason = reason

    def __getattr__(self, name: str) -> Any:
        attr = getattr(self.store, name)
        if not callable(attr):
            return attr

        def call(*args: Any, **kwargs: Any) -> Any:
            with not_a_dependency(self.reason):
                return attr(*args, **kwargs)

        return call


def active() -> tuple[str, ...]:
    """The keys of the artifacts being made, outermost first."""
    return tuple(p.key for p in _active.get())


def reason() -> str | None:
    """Why reads are not being recorded just now (None: they are)."""
    return _reason.get()


def seen(key: str, data: bytes | None = None, *, present: bool | None = None) -> None:
    """A store read: `data` from a get, or `present` from an existence check."""
    productions = _active.get()
    if not productions:
        return
    why = _reason.get()
    for p in productions:
        if key == p.key:
            continue  # its own work in progress
        if why is not None:
            p.untracked.setdefault(key, why)
            continue
        if present is None:
            p.reads[key] = identity(key, data)
        elif not present:
            p.reads[key] = ABSENT
        elif p.reads.get(key, ABSENT) == ABSENT:
            p.reads[key] = None
    if why is None:
        _guard(productions, key)


def listed(prefix: str, keys: list[str]) -> None:
    productions = _active.get()
    if not productions:
        return
    why = _reason.get()
    for p in productions:
        if why is not None:
            p.untracked.setdefault(listing_key(prefix), why)
        else:
            p.reads[listing_key(prefix)] = listing_identity(keys)


def wrote(key: str, data: bytes | None) -> None:
    """A store write: an input written since it was read is recorded as written."""
    for p in _active.get():
        if key in p.reads:
            p.reads[key] = identity(key, data)


def _guard(productions: tuple[Production, ...], key: str) -> None:
    for p in productions:
        if p.guard is None or key == p.key or key in p.guarded:
            continue
        p.guarded.add(key)
        with not_a_dependency("stamp-check"):
            p.guard(key)


def stage_command(stage: str, llm: str, mode: str) -> str:
    """The command that rebuilds a whole stage's stale work with FRESH=1."""
    if stage.startswith("confirm-"):
        return f"make spike-confirm STEP={stage[-1]} LLM={llm} FRESH=1"
    if stage == "stage1":
        return f"make spike-stage1 LLM={llm} FRESH=1"
    return f"make spike-{stage} LLM={llm} FRESH=1 VECTORS={mode}"


def step_command(stage: str, step: str, llm: str, mode: str) -> str:
    """The command that runs one step of a stage."""
    if step == "judge-top-check":  # interactive: never in a build
        return f"make spike-judge-check STAGE={stage} LLM={llm}"
    if step == "grade-top-check":
        return f"make spike-grade-check STAGE={stage} LLM={llm}"
    vectors = "" if stage == "stage1" or stage.startswith("confirm-") else f" VECTORS={mode}"
    if step == "m3":  # M3 alone, with no model call
        return f"make spike-local STEP=m3 STAGE={stage} LLM={llm}{vectors}"
    # Refused in a build, and without the owner's ALLOW_OFFSHORE=1.
    if step in ("rerank", "filtered-rerank"):
        return f"make spike-local STEP={step} STAGE={stage} LLM={llm}{vectors}"
    return f"make spike-run STEP={step} STAGE={stage} LLM={llm}{vectors}"
