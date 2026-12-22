"""Store keys. Everything that depends on the vectors (vector shards, load
markers, benchmark checkpoints, generated Enron queries, model replies and
results) sits under a `vectors=real` or `vectors=synthetic` segment, so a run
in one mode can never find, and skip on, the other mode's output.

Personal sets (JMAP, needles) are always embedded for real; only Enron can be
synthetic. Stage 1 and the real-embedding confirmations (`confirm-a`,
`confirm-b`, in fresh `spike-confirm-a` / `spike-confirm-b` indexes) are
always real mode.
"""

from __future__ import annotations

import hashlib
from pathlib import Path

MODES = ("real", "synthetic")
SPIKE_DIR = Path(__file__).resolve().parent.parent
# The one local folder the spike writes to: teardown deletes it and inventory
# reports it (AwsCloud.local_paths). Never the system temp dir or a home cache.
DATA_DIR = SPIKE_DIR / "data"


def scratch_dir() -> Path:
    """Scratch files (ground truth, the Enron archive) under data/scratch/."""
    d = DATA_DIR / "scratch"
    d.mkdir(parents=True, exist_ok=True)
    return d


CONFIRM = {"confirm-a": "spike-confirm-a", "confirm-b": "spike-confirm-b"}


def set_mode(vectors: str, set_name: str) -> str:
    return "synthetic" if vectors == "synthetic" and set_name.startswith("enron") else "real"


def run_mode(vectors: str, stage: str) -> str:
    if stage in CONFIRM:
        if vectors != "real":
            raise ValueError(f"{stage} is a real-embedding confirmation: VECTORS must be real")
        return "real"
    return "real" if stage == "stage1" else vectors


def confirm_index(stage: str) -> str | None:
    return CONFIRM.get(stage)


def query_stage(stage: str) -> str:
    """Where a stage's generated queries live: stage 1, or step A for every Enron step."""
    return "stage1" if stage == "stage1" else "stage2a"


def _seg(mode: str) -> str:
    if mode not in MODES:
        raise ValueError(f"unknown vector mode {mode}")
    return f"vectors={mode}"


def vector_prefix(mode: str, set_name: str) -> str:
    return f"vectors/{_seg(mode)}/{set_name}/"


def vector_key(mode: str, set_name: str, shard: str, chunk: int) -> str:
    return f"{vector_prefix(mode, set_name)}{shard}/chunk-{chunk:03d}.npy"


def loaded_prefix(mode: str, index: str, set_name: str) -> str:
    return f"loaded/{_seg(mode)}/{index}/{set_name}/"


def loaded_key(mode: str, index: str, set_name: str, shard: str, chunk: int) -> str:
    return f"{loaded_prefix(mode, index, set_name)}{shard}/chunk-{chunk:03d}.json"


def results_key(mode: str, stage: str, name: str) -> str:
    return f"results/{_seg(mode)}/{stage}/{name}"


def queries_key(mode: str, stage: str, name: str) -> str:
    return f"queries/{_seg(mode)}/{stage}/{name}"


def grades_prefix(mode: str, llm: str) -> str:
    """Grades are kept per model, so they carry over only to the same model."""
    return f"grades/{_seg(mode)}/{llm}/"


def grades_key(mode: str, llm: str, query: str) -> str:
    digest = hashlib.sha256(query.encode()).hexdigest()[:16]
    return f"{grades_prefix(mode, llm)}topic-{digest}.json"


def model_key(mode: str, stage: str) -> str:
    """Which model did a stage's model work (queries, top-ups, grades)."""
    return f"state/{_seg(mode)}/model-{stage}.json"


def llm_prefix(mode: str, stage: str) -> str:
    """Model ledger and reply cache: replies quote mode-dependent neighbours and results."""
    return f"state/{_seg(mode)}/llm-{stage}"
