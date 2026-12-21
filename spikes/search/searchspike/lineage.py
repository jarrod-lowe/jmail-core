"""Which step makes each stage output, what each is derived from, and which
depend on the model. FRESH=1 uses this graph twice: to choose what it
discards, and to refuse, before touching anything, a run that would discard
something it doesn't rebuild.

The rule: FRESH may delete a model-dependent output only if a step in this
invocation makes it again, and a step's required inputs must be made earlier
in the same invocation or already exist on the run's model. So a whole stage
run (`make spike-stage1 FRESH=1`) is always accepted; a single step is
accepted only when the stale work is that step's own.

Outputs nobody rebuilds automatically (the human review, the last report) are
archived, never deleted. Model-dependent outputs that FRESH keeps are kept per
model (their key names the model), so another model's copy is never read.
"""

from __future__ import annotations

from collections.abc import Iterable, Sequence
from dataclasses import dataclass


@dataclass(frozen=True)
class Artifact:
    name: str
    step: str  # the step that makes it (FRESH needs this step to rebuild it)
    inputs: tuple[str, ...] = ()  # what it is derived from
    model: bool = True  # depends on the model's output
    on_fresh: str = "delete"  # delete | archive | keep
    stamp: str = "stage"  # how its model is known: items, field, summary, stage, key
    required_by: tuple[str, ...] = ()  # steps that can't run without it
    why: str = ""  # for model-free or kept outputs: why that's safe


QUERIES = ("known-item", "known-item-topup")

ARTIFACTS: tuple[Artifact, ...] = (
    # gen-queries (the stage's own sets: stage 1 and step A only; stage 1's
    # near-miss top-ups are appended to known-item.json by bench)
    Artifact("known-item", "gen-queries", stamp="items"),
    Artifact("topic-queries", "gen-queries", stamp="items"),
    Artifact("query-rejections", "gen-queries"),
    # bench
    Artifact("known-item-topup", "bench", ("m4-runs",), stamp="items"),
    Artifact("m4-runs", "bench", QUERIES, required_by=("judge",)),
    Artifact("topup-done", "bench", ("m4-runs",), stamp="field"),
    Artifact("m4", "bench", ("m4-runs",), stamp="field"),
    Artifact("m5", "bench", ("m4-runs", *QUERIES), stamp="field"),
    # judge: topic grades and nDCG, plus the ambiguity checks and adjusted success
    Artifact("topics", "judge", ("topic-queries", "grades", "m4-runs", *QUERIES), stamp="field"),
    Artifact(
        "grades",
        "judge",
        ("topic-queries",),
        on_fresh="keep",
        stamp="key",
        why="kept per model (grades/<vectors>/<model>/): only the same model's grades are read",
    ),
    Artifact(
        "llm-cache",
        "judge",
        on_fresh="keep",
        stamp="key",
        why="each reply is cached under a hash of the model's profile and the request",
    ),
    # the optional human review (spike-review): the realism check and the judge check
    Artifact("review", "review", ("topics", *QUERIES), on_fresh="archive", stamp="field"),
    # report: report.md, summary.json, m4-styles.csv
    Artifact(
        "report",
        "report",
        ("m4", "m5", "topics", "review"),
        on_fresh="archive",
        stamp="summary",
    ),
    # Model-free: these measure the index, not the queries' quality.
    *(
        Artifact(
            n,
            "bench",
            model=False,
            on_fresh="keep",
            why="measures the index; stage 1's keyword queries are only search load",
        )
        for n in ("m1", "m2")
    ),
    *(
        Artifact(n, "bench", model=False, on_fresh="keep", why="built from the records only")
        for n in ("m3", "m3-cases", "m6", "m7", "m8", "m9")
    ),
    Artifact(
        "cold",
        "cold",
        model=False,
        on_fresh="keep",
        why="cold latency; stage 1's keyword queries are only search load",
    ),
    Artifact(
        "ledger",
        "judge",
        model=False,
        on_fresh="keep",
        why="spend, by model: every model's spend counts against the stage's cap",
    ),
)

BY_NAME = {a.name: a for a in ARTIFACTS}


def downstream(names: Iterable[str]) -> set[str]:
    """The named artifacts and every model-dependent artifact derived from them."""
    out = set(names)
    grew = True
    while grew:
        grew = False
        for a in ARTIFACTS:
            if a.model and a.name not in out and out & set(a.inputs):
                out.add(a.name)
                grew = True
    return out


@dataclass
class FreshPlan:
    delete: list[str]
    archive: list[str]
    problems: list[str]


def fresh_plan(
    stale: Iterable[str], present: Iterable[str], invocation: Sequence[str]
) -> FreshPlan:
    """What a FRESH run discards, given the stale artifacts (made by another
    model), those that exist, and the steps this invocation runs in order.
    Problems mean the run must be refused before anything is touched."""
    present = set(present)
    gone = downstream(stale) & present
    delete = sorted(n for n in gone if BY_NAME[n].on_fresh == "delete")
    archive = sorted(n for n in gone if BY_NAME[n].on_fresh == "archive")
    problems = []
    for n in delete:
        if BY_NAME[n].step not in invocation:
            problems.append(f"{n} would be discarded, but only {BY_NAME[n].step} makes it again")
    for i, step in enumerate(invocation):
        for a in ARTIFACTS:
            if step not in a.required_by or a.step in invocation[: i + 1]:
                continue
            if a.name not in present or a.name in gone:
                problems.append(f"{step} needs {a.name}, which only {a.step} makes")
    return FreshPlan(delete, archive, problems)


def stage_command(stage: str, llm: str, mode: str) -> str:
    """The command that reruns a whole stage with FRESH=1."""
    if stage.startswith("confirm-"):
        return f"make spike-confirm STEP={stage[-1]} LLM={llm} FRESH=1"
    if stage == "stage1":
        return f"make spike-stage1 LLM={llm} FRESH=1"
    return f"make spike-{stage} LLM={llm} FRESH=1 VECTORS={mode}"
