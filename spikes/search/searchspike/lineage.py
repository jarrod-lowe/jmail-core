"""Content-addressed lineage: what each model-dependent or derived artifact is
made from, and the one check that decides whether it may be used.

Every artifact in ARTIFACTS is stored with a provenance stamp (its "lineage"
field): the model that made it and a hash of each input it consumed, keyed by
the input's store key. An artifact is valid only if its stamp exists, its
model is the one the reader expects, and every input hash matches the input
as it is now. Anything else (no stamp, another model, an input regenerated,
added or removed since, in this stage or an earlier one) is stale. A stale
artifact is never consumed: the step that makes it rebuilds it under FRESH=1,
and any other run stops naming the command that does.

Inputs that are content-addressed caches (grades/, keyed by model and query)
are recorded by their address: the address is their identity. M4's runs and
the model's reply cache are content-addressed the same way (by query, and by
profile and request), so they need no stamp.
"""

from __future__ import annotations

import hashlib
from collections.abc import Mapping
from dataclasses import dataclass
from typing import Any

FIELD = "lineage"


@dataclass(frozen=True)
class Artifact:
    name: str
    step: str  # the step that makes it
    inputs: tuple[str, ...] = ()  # what it is made from (artifacts, or the caches below)


QUERIES = ("personal-queries", "enron-queries", "topup-queries")
TOPICS = ("personal-topics", "enron-topics")

# In order: an artifact's inputs come before it.
ARTIFACTS: tuple[Artifact, ...] = (
    # Personal sets are stage 1's (its bench appends near-miss top-ups to the
    # known-item set); Enron sets are step A's, reused by every later Enron step.
    Artifact("personal-queries", "gen-queries"),
    Artifact("personal-topics", "gen-queries"),
    Artifact("enron-queries", "gen-queries"),
    Artifact("enron-topics", "gen-queries"),
    # A stage 2 step's own near-miss top-ups, chosen from its M4 on the sets above.
    Artifact("topup-queries", "bench", ("personal-queries", "enron-queries")),
    Artifact("topup-done", "bench", QUERIES),
    Artifact("m4", "bench", QUERIES),
    Artifact("m5", "bench", QUERIES),
    # Topic grades and nDCG, plus the ambiguity checks and adjusted success.
    Artifact("topics", "judge", (*TOPICS, *QUERIES, "grades")),
    # The optional human review: the realism check and the judge check.
    Artifact("review", "review", (*TOPICS, *QUERIES, "grades")),
    # summary.json; a stage 2 report also combines stage 1's results.
    Artifact("report", "report", ("m4", "m5", "topics", "review", "stage1-results")),
)

BY_NAME = {a.name: a for a in ARTIFACTS}

# Not stamped, with why that's safe.
CONTENT_ADDRESSED = {
    "m4-runs": "each run is keyed by a hash of the query it ran",
    "grades": "kept per vector mode, model and query (grades/<mode>/<model>/)",
    "llm-cache": "each reply is cached under a hash of the model's profile and the request",
}
MODEL_FREE = {
    "m1": "measures the index; stage 1's keyword queries are only search load",
    "m2": "measures the index; stage 1's keyword queries are only search load",
    "cold": "cold latency; stage 1's keyword queries are only search load",
    "m3": "built from the records only",
    "m6": "built from the records only",
    "m7": "built from the records only",
    "m8": "built from the records only",
    "m9": "built from the records only",
    "ledger": "spend, by model: every model's spend counts against the stage's cap",
}


def digest(data: bytes | None) -> str:
    """An input's identity: a hash of its stored bytes ("absent" if it isn't there)."""
    return "absent" if data is None else hashlib.sha256(data).hexdigest()[:16]


def stamp(model: str | None, inputs: Mapping[str, str]) -> dict[str, Any]:
    """The provenance of an artifact: its model and each input's identity."""
    return {"model": model, "inputs": dict(sorted(inputs.items()))}


def check(artifact: Any, expected: Mapping[str, Any]) -> str | None:
    """Why the artifact is stale, or None if it is valid against `expected` (a
    stamp; a model of None accepts any model)."""
    found = artifact.get(FIELD) if isinstance(artifact, Mapping) else None
    if not found:
        return "it has no provenance stamp, so what made it is unknown"
    model = expected["model"]
    if model is not None and found.get("model") != model:
        return f"it was made by {found.get('model') or 'an unknown model'}, not {model}"
    got, want = found.get("inputs") or {}, expected["inputs"]
    changed = sorted(k for k in set(got) | set(want) if got.get(k) != want.get(k))
    if changed:
        return "its inputs have changed since it was made: " + ", ".join(changed)
    return None


def stage_command(stage: str, llm: str, mode: str) -> str:
    """The command that rebuilds a whole stage's stale work with FRESH=1."""
    if stage.startswith("confirm-"):
        return f"make spike-confirm STEP={stage[-1]} LLM={llm} FRESH=1"
    if stage == "stage1":
        return f"make spike-stage1 LLM={llm} FRESH=1"
    return f"make spike-{stage} LLM={llm} FRESH=1 VECTORS={mode}"
