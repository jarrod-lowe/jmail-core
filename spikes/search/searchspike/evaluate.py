"""Evaluation steps: ground truth, query generation, benchmarks (M1-M9), model
judging, cold probes and the stage report. Results go to
results/vectors=<mode>/<stage>/;
generated queries and grades quote personal mail, so they stay in the spike
bucket (queries/, grades/) and data/, never in git.
"""

from __future__ import annotations

import hashlib
import itertools
import json
import random
import re
import sys
import time
from collections import Counter, defaultdict
from collections.abc import Callable, Iterator
from contextlib import contextmanager
from pathlib import Path
from typing import Any

import numpy as np

from . import chain, chunks, lineage, rarewords
from .aws import INDEX_WAIT_S, DeltestIndex, LabeltestIndex
from .config import LLM_PRESETS, S3V_PUT_PER_GB, TITAN_PRICE_PER_M
from .corpustext import CorpusText
from .corpustext import words as corpus_words
from .deltest import run_delete_test
from .groundtruth import GroundTruth
from .highlight import highlight, stem_set
from .hits import accepted_hits
from .judge import body_identity, grade_pool, pool_results, ranked_grades, topic_ndcg
from .labeltest import generate_labeltest, run_label_test
from .leakage import rare_tokens
from .llm import Llm, parse_json_reply
from .metadata import (
    MAX_CONDITIONS,
    ROUTED_LANGS,
    indexed_text,
    indexed_view,
    person_filter,
    total_size,
)
from .metrics import (
    bootstrap_ci,
    mean,
    paired_bootstrap_diff,
    percentile,
    precision_at_k,
    proportion_ci,
    reciprocal_rank,
    success_at_k,
)
from .paths import (
    bench_key,
    grades_key,
    llm_prefix,
    loaded_prefix,
    model_key,
    queries_key,
    query_stage,
    results_key,
    scheme_key,
    scratch_dir,
    vector_prefix,
)
from .pipeline import (
    NEW_SETS,
    STAGE_SETS,
    Ctx,
    _seed_for,
    embed_stats,
    iter_records,
    npy_load,
)
from .queries import LEGACY_ATTEMPTS, MAX_ATTEMPTS, PROMPTS, STYLES, generate_known_item
from .report import (
    KEYWORD_LIKE,
    agreed_gap,
    agreed_marks,
    chosen_marks,
    enron_gap,
    final_verdict,
    import_projection,
    judged_system,
    render_report,
    stage1_verdict,
    stage2a_decision,
    topup_m3_classes,
    topup_styles,
    topup_text_filter,
)
from .requirements import (
    M1_QUERIES,
    M2_PRECISION_FILTERS,
    M2_RESTRICTIVE_FILTERS,
    M2_SELECTIVE_FILTERS,
    M2_TEXT_FILTER_QUERIES,
    M3_COUNTS,
    M3_RARE_WANT,
    M4_PER_STYLE,
)
from .sampling import near_duplicate_clusters, stratified_sample
from .terminal import show_email
from .testsets import is_test_key, is_test_record

MODES = ("hybrid", "text", "vector")
PER_STYLE = M4_PER_STYLE
BODY_SETS = {"jmap", "needles", "enron-a"}  # bodies kept in memory (targets come from these)


def _res(ctx: Ctx, stage: str, name: str) -> str:
    """Results, keyed by the run's vector mode and vector scheme."""
    return results_key(ctx.mode(stage), stage, name, ctx.cfg.chunking.scheme)


def _b(ctx: Ctx, stage: str, name: str) -> str:
    """Benchmark checkpoints that depend on the vectors, keyed by mode and scheme."""
    return bench_key(ctx.mode(stage), stage, name, ctx.cfg.chunking.scheme)


def _q(ctx: Ctx, stage: str, name: str) -> str:
    """Queries and benchmark checkpoints, keyed by the run's vector mode."""
    return queries_key(ctx.mode(stage), stage, name)


def saved_replies(ctx: Ctx, stage: str) -> Any:
    """Looks up a saved reply by its cache key (None if there is none). It has
    no client, so it can't call the model."""
    return _llm(ctx, stage, None).cached


def llm_for(ctx: Ctx, stage: str) -> Llm:
    return _llm(ctx, stage, ctx.client("bedrock-runtime"))


def _llm(ctx: Ctx, stage: str, client: Any) -> Llm:
    mode = ctx.mode(stage)
    return Llm(
        client,
        ctx.cfg.llm_model_id,
        lineage.untracked(ctx.store, "llm"),
        f"{llm_prefix(mode, stage)}.json",
        ctx.cfg.llm_price_in,
        ctx.cfg.llm_price_out,
        ctx.cfg.llm_cap_usd,
        ctx.cfg.llm_effort,
        cache_prefix=f"llm-cache/vectors={mode}/",
    )


# --- lineage: which artifacts may be used (the rules are in lineage.py) ---


class Stale(RuntimeError):
    """A step would consume or resume stale work: it stops before saving anything."""


class Incomplete(Stale):
    """A step would read another step's work before that step finished it."""


def _owner(name: str, stage: str) -> str:
    """The stage whose artifact it is: personal sets are stage 1's, Enron sets step A's."""
    if name.startswith("personal-"):
        return "stage1"
    if name.startswith("enron-"):
        return "stage2a"
    return stage


def _keys(ctx: Ctx, stage: str, name: str) -> list[str]:
    """The store key an artifact name stands for in a stage (none if it has none there)."""
    mode = ctx.mode(stage)
    later = stage != "stage1"
    own = {
        "personal-queries": queries_key("real", "stage1", "known-item.json"),
        "personal-topics": queries_key("real", "stage1", "topics.json"),
        "enron-queries": queries_key(mode, "stage2a", "known-item.json") if later else None,
        "enron-topics": queries_key(mode, "stage2a", "topics.json") if later else None,
        "topup-queries": _q(ctx, stage, "known-item-topup.json") if later else None,
        "topup-done": _b(ctx, stage, "topup-done.json"),
        "m4-runs": _b(ctx, stage, "m4-runs.json"),
        "deep-runs": _b(ctx, stage, "deep-runs.json"),
        "filtered-plan": _b(ctx, stage, "filtered-plan.json") if later else None,
        "filtered-runs": _b(ctx, stage, "filtered-runs.json") if later else None,
        "filtered": _res(ctx, stage, "filtered.json") if later else None,
        "filtered-rerank": _res(ctx, stage, "filtered-rerank.json") if later else None,
        "m5": None if later else _res(ctx, stage, "m5.json"),
        "report": _res(ctx, stage, "summary.json"),
    }
    key = own[name] if name in own else _res(ctx, stage, f"{name}.json")
    return [key] if key else []


def artifact_key(ctx: Ctx, stage: str, name: str) -> str | None:
    keys = _keys(ctx, stage, name)
    return keys[0] if keys else None


def _named(ctx: Ctx) -> dict[str, tuple[str, str]]:
    """Every artifact's key in this run's modes: (its name, the stage that owns it)."""
    out = {}
    for stage in lineage.STAGES:
        try:
            ctx.mode(stage)
        except ValueError:
            continue  # a confirmation, with synthetic vectors
        for a in lineage.ARTIFACTS:
            for key in _keys(ctx, stage, a.name):
                out[key] = (a.name, _owner(a.name, stage))
    return out


def _current(ctx: Ctx, key: str) -> str:
    """An input's identity as it is now (reading it is not itself a dependency)."""
    with lineage.not_a_dependency("stamp-check"):
        if key.endswith("*"):
            return lineage.listing_identity(ctx.store.list(key[:-1]))
        data = ctx.store.get_bytes(key) if ctx.store.exists(key) else None
    return lineage.identity(key, data)


def _expects(stage: str, name: str, owner: str, model: str | None) -> str | None:
    """The model an artifact must be by: the stage's own model work must be
    `model`'s; another stage's sets, and model-free work, may be any model's."""
    return model if owner == stage and lineage.BY_NAME[name].model else None


def stale(ctx: Ctx, stage: str, name: str, model: str | None) -> str | None:
    """Why the artifact is stale; None if it is valid or doesn't exist."""
    key = artifact_key(ctx, stage, name)
    if key is None or not ctx.store.exists(key):
        return None
    want = _expects(stage, name, _owner(name, stage), model)
    return _check(ctx, name, ctx.store.get_json(key), want)


def _check(ctx: Ctx, name: str, value: Any, want: str | None) -> str | None:
    version = lineage.BY_NAME[name].version
    return lineage.check(value, want, lambda k: _current(ctx, k), version)


def read(ctx: Ctx, stage: str, name: str, model: str | None) -> dict[str, Any] | None:
    """The artifact if it exists and is valid; a stale one is never returned."""
    key = artifact_key(ctx, stage, name)
    if key is None or not ctx.store.exists(key):
        return None
    value = ctx.store.get_json(key)
    want = _expects(stage, name, _owner(name, stage), model)
    return None if _check(ctx, name, value, want) else value


class Making:
    """An artifact being made: `save` stamps it with what was read meanwhile."""

    def __init__(self, ctx: Ctx, p: lineage.Production, version: str | None = None) -> None:
        self.ctx = ctx
        self.p = p
        self.version = version

    def save(self, value: dict[str, Any]) -> None:
        inputs = {k: v or _current(self.ctx, k) for k, v in self.p.reads.items()}
        stamp = lineage.stamp(self.p.model, inputs, self.version)
        self.ctx.store.put_json(self.p.key, {**value, lineage.FIELD: stamp})


@contextmanager
def producing(
    ctx: Ctx, stage: str, name: str, model: str | None, strict: bool = True
) -> Iterator[Making]:
    """Make an artifact: every store read until `save` is recorded in its stamp.

    Strict (every step but the report): reading another step's work that is
    stale, or not complete, raises before anything is saved. The report is
    rewritten every run and reports such work as warnings, so it only records."""
    key = artifact_key(ctx, stage, name)
    assert key is not None, f"{stage} has no {name}"
    a = lineage.BY_NAME[name]
    made_by = model if a.model else None
    guard = _guard(ctx, stage, a.step, model or ctx.cfg.llm) if strict else None
    with lineage.producing(key, stage=stage, step=a.step, model=made_by, guard=guard) as p:
        if a.indexed:
            read_scheme(ctx)
        yield Making(ctx, p, a.version)


def read_scheme(ctx: Ctx) -> dict[str, Any] | None:
    """What the index holds, read (so recorded as an input) by every artifact
    made from it: a result is stale once its index holds other vectors."""
    key = scheme_key(ctx.cfg.index)
    return ctx.store.get_json(key) if ctx.store.exists(key) else None


def _guard(ctx: Ctx, stage: str, step: str, model: str) -> Any:
    """Refuse an input that another step makes if it is stale or incomplete."""
    named = _named(ctx)

    def guard(key: str) -> None:
        if key not in named:
            return
        name, owner = named[key]
        a = lineage.BY_NAME[name]
        if (owner, a.step) == (stage, step):
            return  # this step makes it: its own work in progress
        marker = lineage.BY_NAME.get(a.completed_by or "")
        if marker and (owner, marker.step) != (stage, step):
            mkey = artifact_key(ctx, owner, marker.name)
            assert mkey is not None, f"{owner} has no {marker.name}"
            why = (
                "it has not been made"
                if not ctx.store.exists(mkey)
                else stale(ctx, owner, marker.name, model if owner == stage else None)
            )
            if why:
                raise Incomplete(
                    f"{stage} {step}: nothing was saved. {key} is not complete until "
                    f"{mkey} is ({why}). Run {marker.step} first: "
                    + lineage.step_command(owner, marker.step, model, ctx.mode(owner))
                )
        if a.stamped:
            why = stale(ctx, owner, name, model if owner == stage else None)
            if why:
                raise Stale(
                    f"{stage} {step}: nothing was saved. {key} is stale: {why}. "
                    f"Rebuild it: {_rebuild_command(ctx, owner, model)}"
                )

    return guard


def items(value: dict[str, Any] | None) -> list[dict[str, Any]]:
    return (value or {}).get("items") or []


def _rebuild_command(ctx: Ctx, stage: str, model: str | None) -> str:
    return lineage.stage_command(stage, model or ctx.cfg.llm, ctx.mode(stage))


def _rebuild(ctx: Ctx, stage: str, name: str, model: str | None) -> str:
    """How to rebuild a stale artifact. M3 has a step of its own, which
    remakes nothing else and needs no FRESH=1."""
    whole = _rebuild_command(ctx, stage, model)
    if name != "m3":
        return whole
    alone = lineage.step_command(stage, "m3", model or ctx.cfg.llm, ctx.mode(stage))
    return f"{alone} (M3 alone, no model call), or everything stale in the stage: {whole}"


def check_before(ctx: Ctx, stage: str, step: str, model: str) -> None:
    """Every artifact the step makes, and every one made by a step before it,
    must be valid for `model`. A stale one the step makes is rebuilt only with
    FRESH=1; any other stops the run, naming the command that rebuilds it."""
    order = lineage.STEPS.index(step)
    problems = []
    for a in lineage.ARTIFACTS:
        if not a.stamped or lineage.STEPS.index(a.step) > order:
            continue
        owner = _owner(a.name, stage)
        why = stale(ctx, stage, a.name, model)
        if why is None or (ctx.cfg.fresh and a.step == step and owner == stage):
            continue
        command = _rebuild(ctx, owner, a.name, model)
        key = artifact_key(ctx, stage, a.name)
        problems.append(f"{key} is stale: {why}. Rebuild it: {command}")
    if problems:
        other = stage_model(ctx, stage)
        hint = (
            f" To carry on with the model that made it, rerun with LLM={other}."
            if other and other != model and not ctx.cfg.fresh
            else ""
        )
        raise Stale(f"{stage} {step}: nothing was changed. " + " ".join(problems) + hint)


def prepare(ctx: Ctx, stage: str, step: str) -> None:
    """Called by every model step before it does anything: check_before for
    this run's model, then the stage is stamped with the model."""
    llm = ctx.cfg.llm
    check_before(ctx, stage, step, llm)
    key = model_key(ctx.mode(stage), stage)
    if stage_model(ctx, stage) != llm:
        ctx.store.put_json(key, {"llm": llm, "profile": ctx.cfg.llm_model_id})


def _stamp(ctx: Ctx, mode: str, stage: str) -> str | None:
    key = model_key(mode, stage)
    return ctx.store.get_json(key)["llm"] if ctx.store.exists(key) else None


def stage_model(ctx: Ctx, stage: str) -> str | None:
    """The model doing a stage's model work, as its last model step recorded."""
    return _stamp(ctx, ctx.mode(stage), stage)


def model_summary(ctx: Ctx, stage: str) -> dict[str, Any]:
    """Which model made each input this stage's marks use."""
    out: dict[str, Any] = {f"{stage} model work": stage_model(ctx, stage)}
    if stage != "stage1":
        out["stage1 model work"] = _stamp(ctx, "real", "stage1")  # stage 1 is always real
    labels = [("personal queries (stage1)", "personal-queries")]
    labels.append(("personal topics (stage1)", "personal-topics"))
    if stage != "stage1":
        labels += [("Enron queries (stage2a)", "enron-queries")]
        labels += [("Enron topics (stage2a)", "enron-topics")]
    for label, name in labels:
        found = read(ctx, stage, name, None)
        out[label] = [found[lineage.FIELD]["model"]] if found else []
    return out


def load_records(ctx: Ctx, stage: str) -> list[dict[str, Any]]:
    """Each stage set's records as indexed (metadata.indexed_view): ground truth
    and test cases are built only from what S3 Vectors holds."""
    out = []
    corpus = lineage.untracked(ctx.store, "corpus")
    for s in STAGE_SETS[stage]:
        for r in iter_records(corpus, s):
            r = indexed_view(r)
            if s not in BODY_SETS:
                r = {k: v for k, v in r.items() if k not in ("body", "embed_text")}
            out.append(r)
    return out


@contextmanager
def ground_truth(recs: list[dict[str, Any]]) -> Iterator[GroundTruth]:
    """SQLite ground truth under data/scratch/, removed once benchmarking ends.

    It holds personal-mail metadata (subjects, addresses, labels), so it lives
    only under the managed data/ folder and never outlasts the bench step.
    """
    path = scratch_dir() / f"spike-gt-{len(recs)}.sqlite"
    _remove_sqlite(path)
    gt = GroundTruth(str(path))
    try:
        gt.load(recs)
        yield gt
    finally:
        gt.close()
        _remove_sqlite(path)


def _remove_sqlite(path: Path) -> None:
    for p in (path, *(path.with_name(path.name + s) for s in ("-journal", "-wal", "-shm"))):
        p.unlink(missing_ok=True)


def _words(text: str) -> list[str]:
    """Plain words for M3 cases (not the leakage guard: see leakage.words)."""
    return corpus_words(text)


EMAIL_PATTERN = re.compile(r"[\w.+-]+@[\w-]+(?:\.[\w-]+)+")


def doc_freq(recs: list[dict[str, Any]]) -> Counter[str]:
    """M3 document frequencies over _words(); the leakage guard uses leakage.rare_tokens."""
    df: Counter[str] = Counter()
    for r in recs:
        df.update(set(_words(r.get("subject", "") + " " + r.get("body", ""))))
    return df


# --- query generation ---


def _neighbours(vecs: np.ndarray, keys: list[str], subjects: dict[str, str], key: str) -> list[str]:
    i = keys.index(key)
    sims = vecs @ vecs[i]
    order = [j for j in np.argsort(-sims)[:4] if j != i][:3]
    return [subjects.get(keys[j], "") for j in order]


def _validate_filters(f: dict[str, Any], target: dict[str, Any]) -> bool:
    if not f:
        return False
    person, label = f.get("person"), f.get("label")
    if person and person.lower() not in {target.get("from", ""), *target.get("to", [])}:
        return False
    if label and label not in (target.get("labels") or []):
        return False
    try:
        after = int(time.mktime(time.strptime(f["after"], "%Y-%m-%d"))) if f.get("after") else None
        before = (
            int(time.mktime(time.strptime(f["before"], "%Y-%m-%d"))) if f.get("before") else None
        )
    except ValueError:
        return False
    date = target.get("date") or 0
    if (after and date < after) or (before and date > before):
        return False
    if after and before and before - after < 28 * 86400:
        return False  # people remember dates loosely: a month or more
    return bool(person or label or after or before)


def to_filter(f: dict[str, Any]) -> dict[str, Any] | None:
    parts: list[dict[str, Any]] = []
    if f.get("person"):
        parts.append(person_filter([f["person"].lower()]))
    if f.get("label"):
        parts.append({"labels": f["label"]})
    rng: dict[str, int] = {}
    if f.get("after"):
        rng["$gte"] = int(time.mktime(time.strptime(f["after"], "%Y-%m-%d")))
    if f.get("before"):
        rng["$lte"] = int(time.mktime(time.strptime(f["before"], "%Y-%m-%d")))
    if rng:
        parts.append({"date": rng})
    if not parts:
        return None
    return parts[0] if len(parts) == 1 else {"$and": parts}


def gen_queries(ctx: Ctx, stage: str) -> None:
    """Known-item and topic queries: personal in stage 1, Enron at step A.

    Every Enron step (and its confirmation) re-uses step A's queries from the
    same vector mode, since generation shows each target's nearest neighbours.
    A later step run without step A in its mode (confirm B without confirm A,
    say) generates step A's sets here; sets that exist are kept.
    """
    prepare(ctx, stage, "gen-queries")
    qstage = query_stage(stage)
    source = "jmap" if qstage == "stage1" else "enron-a"
    name = "personal-queries" if qstage == "stage1" else "enron-queries"
    existing = items(read(ctx, stage, name, ctx.cfg.llm))
    if existing:
        print(f"{len(existing)} known-item queries already generated")
    else:
        _generate(ctx, stage, source, name, list(STYLES), PER_STYLE[qstage])
    gen_topics(ctx, stage)


def _generate(
    ctx: Ctx, stage: str, source: str, name: str, styles: list[str], per_style: int
) -> None:
    """Generate per_style queries for each style and append them to the query
    set `name` (a stale set is replaced, never appended to). The work so far
    is saved after every target, so a build cut at its deadline resumes there."""
    with producing(ctx, stage, name, ctx.cfg.llm) as made:
        value, saved = _generated(ctx, stage, source, name, styles, per_style)
        made.save(value)
    saved.clear()


# The other sets whose targets a set's new queries must not repeat: those
# drawing on the same source (personal top-ups at stage 2 extend stage 1's set).
SAME_SOURCE = {"personal-queries": (), "enron-queries": (), "topup-queries": ("personal-queries",)}
POOL_FACTOR = 4  # a style's first pool, and each later batch: per_style * 4 targets


class SavedGeneration:
    """A query set's generation so far: the targets each style tried, in
    order, the queries accepted and the rejection counts. Saved after every
    target and resumed only by the same run (`basis`: model, seed, quota,
    styles, attempts, the targets already used and the records)."""

    def __init__(self, ctx: Ctx, stage: str, name: str, n_existing: int, basis: dict) -> None:
        self.store = lineage.untracked(ctx.store, "work-in-progress")
        self.key = _q(ctx, stage, f"gen-wip-{name}-{n_existing}.json")
        found = self.store.get_json(self.key) if self.store.exists(self.key) else None
        if found and found.get("basis") == basis:
            self.state = found
            print(f"resuming {name}: {sum(map(len, found['tried'].values()))} targets tried")
        else:
            if found:
                print(f"{self.key} is from another run: starting {name} afresh")
            self.state = {"basis": basis, "items": [], "tried": {}, "accepted": {}, "rejected": {}}

    def save(self) -> None:
        self.store.put_json(self.key, self.state)

    def clear(self) -> None:
        if self.store.exists(self.key):
            self.store.delete(self.key)


class NotCached(Exception):
    """A reply the first pools' replay needs was never made."""


class _CachedOnly:
    """The model's saved replies only: a reply not saved raises NotCached."""

    def __init__(self, llm: Any) -> None:
        self.llm = llm

    def complete(self, prompt: str, cache_key: str, system: str | None = None) -> str:
        text = self.llm.cached(cache_key) if hasattr(self.llm, "cached") else None
        if text is None:
            raise NotCached(cache_key)
        return text


def _first_pools(
    recs: list[dict[str, Any]],
    styles: list[str],
    n: int,
    per_style: int,
    seed: int,
    used: set[str],
    llm: Any,
    neighbours: Any,
    rare: set[str],
) -> dict[str, list[str]]:
    """Each style's first n targets, as stage 1's first run drew them: a
    style's pool excludes the targets earlier styles took. Which targets those
    were is replayed from that run's saved replies under its rules (up to
    LEGACY_ATTEMPTS attempts), with no new call; where its replies end, so
    does the replay. With no saved replies, each pool excludes only `used`,
    and a target another style takes is skipped as the walk reaches it."""
    pools: dict[str, list[str]] = {}
    cached = _CachedOnly(llm)
    for style in styles:
        pool = stratified_sample(recs, n, seed=_seed_for(seed, style), exclude=used)
        pools[style] = [r["key"] for r in pool]
        took = 0
        for target in pool:
            if took >= per_style:
                break
            try:
                q = generate_known_item(
                    cached,
                    target,
                    style,
                    neighbours(target["key"]),
                    rare,
                    _validate_filters,
                    max_attempts=LEGACY_ATTEMPTS,
                )
            except NotCached:
                break  # that run stopped here
            if q is not None:
                used = used | {target["key"]}
                took += 1
    return pools


def _generated(
    ctx: Ctx, stage: str, source: str, name: str, styles: list[str], per_style: int
) -> tuple[dict[str, Any], SavedGeneration]:
    """Each style first walks its first pool (_first_pools: the first run's
    targets, in its order, so replies already cached are reused); a style still short
    then draws further batches, excluding every target already used or tried,
    until it has per_style queries or has tried ctx.cfg.gen_max_tried targets.
    A style short at its cap is reported as not measured, as any shortfall is.

    The walk is deterministic, so a resumed run replays it: targets tried
    before the cut are taken from the saved work, not regenerated."""
    prior = read(ctx, stage, name, ctx.cfg.llm)
    existing = items(prior)
    corpus = lineage.untracked(ctx.store, "corpus")
    recs = [indexed_view(r) for r in iter_records(corpus, source)]
    needles = iter_records(corpus, "needles") if source == "jmap" else []
    recs_all = recs + [indexed_view(r) for r in needles]
    # Tokenised exactly as check_leakage() does, so identifiers like AB1234 count.
    rare = rare_tokens(f"{r.get('subject', '')} {r.get('body', '')}" for r in recs_all)
    clusters = near_duplicate_clusters(recs)
    vec_keys = [r["key"] for r in recs]
    vecs = _set_vectors(ctx, source, len(recs))
    subjects = {r["key"]: r.get("subject", "") for r in recs}
    by_key = {r["key"]: r for r in recs}
    llm = llm_for(ctx, stage)
    used = {q["target"] for q in existing}
    for other in SAME_SOURCE[name]:
        used |= {q["target"] for q in items(read(ctx, stage, other, ctx.cfg.llm))}
    rng_seed = ctx.cfg.seed + len(used)
    basis = {
        "model": ctx.cfg.llm,
        "seed": rng_seed,
        "per_style": per_style,
        "styles": styles,
        "attempts": MAX_ATTEMPTS,
        "used": _digest(*sorted(used)),
        "records": _digest(*vec_keys),
    }
    saved = SavedGeneration(ctx, stage, name, len(existing), basis)
    st = saved.state
    done = {s: set(st["tried"].get(s, [])) for s in styles}  # before a cut
    took = {s: set(st["accepted"].get(s, [])) for s in styles}
    walked: dict[str, set[str]] = {s: set() for s in styles}  # this walk, so far
    accepted: Counter[str] = Counter()
    cap = ctx.cfg.gen_max_tried
    n = per_style * POOL_FACTOR

    def neighbours(key: str) -> list[str]:
        return _neighbours(vecs, vec_keys, subjects, key)

    if "first_pools" not in st:  # fixed once, so a resumed walk is the same walk
        st["first_pools"] = _first_pools(
            recs, styles, n, per_style, rng_seed, set(used), llm, neighbours, rare
        )
        saved.save()

    def short(style: str) -> bool:
        return accepted[style] < per_style and len(walked[style]) < cap

    def batches(style: str) -> Iterator[list[dict[str, Any]]]:
        yield [by_key[k] for k in st["first_pools"][style]]
        batch = 1
        while True:
            seen = used | walked[style]
            more = stratified_sample(recs, n, seed=_seed_for(rng_seed, style, batch), exclude=seen)
            more = [r for r in more if r["key"] not in seen]
            if not more:
                return  # every eligible target tried
            yield more
            batch += 1

    def visit(style: str, target: dict[str, Any]) -> None:
        key = target["key"]
        if key in used:
            return  # another style's query targets it
        walked[style].add(key)
        if key in done[style]:  # tried before the cut: its outcome is saved
            if key in took[style]:
                used.add(key)
                accepted[style] += 1
            return
        q = generate_known_item(llm, target, style, neighbours(key), rare, _validate_filters)
        st["tried"].setdefault(style, []).append(key)
        rejected = st["rejected"]
        if q is None:
            rejected[style] = rejected.get(style, 0) + 1
        else:
            cluster = sorted(clusters[key])
            q["cluster"] = cluster
            q["hits"] = accepted_hits(q, [by_key[k] for k in cluster if k in by_key])
            q["set"] = source
            q["topup"] = bool(existing)
            st["items"].append(q)
            st["accepted"].setdefault(style, []).append(key)
            used.add(key)
            accepted[style] += 1
            rejected[style] = rejected.get(style, 0) + q["rejections"]
        saved.save()
        ctx.progress.update(
            f"gen-queries-{stage}",
            done=len(existing) + len(st["items"]),
            tried=sum(map(len, st["tried"].values())),
            set=name,
        )

    pools = {}
    for style in styles:  # the first pools, in order: cached replies are reused
        pools[style] = batches(style)
        for target in next(pools[style]):
            if not short(style):
                break
            visit(style, target)
    for style in styles:  # then more targets for each style still short
        while short(style):
            batch = next(pools[style], None)
            if batch is None:
                break
            for target in batch:
                if not short(style):
                    break
                visit(style, target)
    selection = {
        s: {
            "tried": len(walked[s]),
            "accepted": accepted[s],
            "rejected": len(walked[s]) - accepted[s],
            "rate": accepted[s] / len(walked[s]) if walked[s] else None,
            "attempts": MAX_ATTEMPTS,
            "capped": accepted[s] < per_style and len(walked[s]) >= cap,
        }
        for s in styles
    }
    ctx.store.put_json(
        _res(ctx, stage, f"query-rejections-{len(existing)}.json"),
        {"rejections": dict(st["rejected"]), "selection": selection, "model": ctx.cfg.llm},
    )
    run = {"set": source, "topup": bool(existing), "per_style": per_style, "styles": selection}
    value = {
        "items": existing + st["items"],
        "selection": [*((prior or {}).get("selection") or []), run],
    }
    return value, saved


def _set_vectors(ctx: Ctx, set_name: str, expected: int) -> np.ndarray:
    prefix = vector_prefix(ctx.set_mode(set_name), set_name)
    corpus = lineage.untracked(ctx.store, "corpus")
    keys = [k for k in corpus.list(prefix) if k.endswith(".npy")]
    vecs = np.concatenate([npy_load(corpus.get_bytes(k)) for k in keys])
    if len(vecs) != expected:
        raise RuntimeError(f"{set_name}: {len(vecs)} vectors for {expected} records")
    return vecs


def kmeans(vecs: np.ndarray, k: int, seed: int, rounds: int = 25) -> np.ndarray:
    rng = np.random.default_rng(seed)
    centres = vecs[rng.choice(len(vecs), size=k, replace=False)]
    labels = np.zeros(len(vecs), dtype=int)
    for _ in range(rounds):
        labels = np.argmax(vecs @ centres.T, axis=1)
        for c in range(k):
            members = vecs[labels == c]
            if len(members):
                centre = members.mean(axis=0)
                centres[c] = centre / (np.linalg.norm(centre) or 1)
    return labels


def gen_topics(ctx: Ctx, stage: str) -> None:
    qstage = query_stage(stage)
    name = "personal-topics" if qstage == "stage1" else "enron-topics"
    if read(ctx, stage, name, ctx.cfg.llm) is not None:
        return
    with producing(ctx, stage, name, ctx.cfg.llm) as made:
        made.save(_topics(ctx, stage, qstage))


def _topics(ctx: Ctx, stage: str, qstage: str) -> dict[str, Any]:
    source = "jmap" if qstage == "stage1" else "enron-a"
    count = 20 if qstage == "stage1" else 10
    recs = [indexed_view(r) for r in iter_records(lineage.untracked(ctx.store, "corpus"), source)]
    vecs = _set_vectors(ctx, source, len(recs))
    labels = kmeans(vecs, 60, ctx.cfg.seed)
    by_cluster: dict[int, list[str]] = defaultdict(list)
    for r, lab in zip(recs, labels, strict=True):
        by_cluster[int(lab)].append(r.get("subject", ""))
    ordered = sorted(
        (c for c in by_cluster if len(by_cluster[c]) >= 5), key=lambda c: len(by_cluster[c])
    )
    step = max(1, len(ordered) // count)
    chosen = ordered[::step][:count]
    llm = llm_for(ctx, stage)
    rng = random.Random(ctx.cfg.seed)
    topics = []
    tpl = (PROMPTS / "topic_query.txt").read_text()
    for c in chosen:
        subjects = rng.sample(by_cluster[c], min(15, len(by_cluster[c])))
        reply = llm.complete(
            tpl.format(subjects="\n".join(subjects)), cache_key=f"topic:{qstage}:{c}"
        )
        try:
            topics.append(
                {
                    "cluster": c,
                    "size": len(by_cluster[c]),
                    "query": parse_json_reply(reply)["query"],
                }
            )
        except (ValueError, KeyError):
            continue
        finally:
            ctx.progress.update(f"topics-{qstage}", done=len(topics))
    return {"items": topics}


# --- search helpers ---


class Searcher:
    """Every benchmark search. Vector and hybrid searches over-fetch chunks and
    collapse them to messages (chunks.collapse); if fewer messages come back
    than asked for while more exist, it queries again excluding the messages
    it has, and counts a search it can't fill as short (`stats`)."""

    def __init__(self, ctx: Ctx) -> None:
        self.idx = ctx.index()
        self.embedder = ctx.embedder()
        self.cache: dict[str, tuple[list[float], float]] = {}
        self.stats: Counter[str] = Counter()

    def vector(self, text: str) -> tuple[list[float], float]:
        if text not in self.cache:
            t0 = time.perf_counter()
            v = self.embedder.embed(text)
            self.cache[text] = (v, time.perf_counter() - t0)
        return self.cache[text]

    def run(
        self,
        mode: str,
        text: str,
        flt: dict[str, Any] | None = None,
        top_k: int = 10,
        metadata: bool = False,
        scores: bool = False,
        fields: list[str] | None = None,
        fresh_embed: bool = False,
    ) -> dict[str, Any]:
        chain.check("a search")  # every benchmark query, M1 to M9 and judging
        embed_s = 0.0
        vec = None
        if mode in ("vector", "hybrid"):
            if fresh_embed:
                self.cache.pop(text, None)
            vec, embed_s = self.vector(text)
        fetch = chunks.first_fetch(top_k, mode)
        found: list[dict[str, Any]] = []
        s3v_s = 0.0
        rounds = 0
        query_flt = flt
        short = False
        while True:
            res, took = self.idx.query(
                text=text if mode != "vector" else None,
                vector=vec,
                flt=query_flt,
                top_k=fetch,
                metadata=metadata,
                scores=scores,
                fields=fields,
            )
            s3v_s += took
            rounds += 1
            seen = {r["key"] for r in found}
            found += [r for r in chunks.collapse(res) if r["key"] not in seen]
            if len(found) >= top_k or not chunks.is_full(fetch, len(res)):
                break
            query_flt = chunks.excluding(flt, [r["key"] for r in found])
            if query_flt is None or rounds >= chunks.MAX_ROUNDS:
                short = True  # more exist, but can't be reached within the limits
                break
        found = found[:top_k]
        if metadata:
            s3v_s += self._doc_metadata(found)
        self.stats["searches"] += 1
        self.stats["requeried"] += rounds > 1
        self.stats["short"] += short
        self.stats["queries"] += rounds
        return {
            "keys": [r["key"] for r in found],
            "results": found,
            "s3v": s3v_s,
            "embed": embed_s,
            "e2e": s3v_s + embed_s,
            "rounds": rounds,
            "short": short,
        }

    def _doc_metadata(self, found: list[dict[str, Any]]) -> float:
        """A message's subject and body live on its chunk 0: fetch them for
        results whose best chunk was another. Returns the time taken."""
        need = [r["key"] for r in found if r.get("vector_key") != chunks.doc_key(r["key"])]
        if not need:
            return 0.0
        t0 = time.perf_counter()
        got = {
            chunks.message_key(v["key"]): v.get("metadata") or {}
            for v in self.idx.get([chunks.doc_key(k) for k in need], metadata=True)
        }
        for r in found:
            if r["key"] in got:
                r["metadata"] = got[r["key"]]
        return time.perf_counter() - t0

    def collapse_stats(self, since: Counter[str] | None = None) -> dict[str, Any]:
        return collapse_stats(self.stats, since)


def collapse_stats(stats: Counter[str], since: Counter[str] | None = None) -> dict[str, Any]:
    """How often collapsing chunks needed another query, or came back short."""
    st = stats - (since or Counter())
    n = st["searches"]
    return {
        "searches": n,
        "requeried": st["requeried"],
        "short": st["short"],
        "requeried_rate": st["requeried"] / n if n else None,
        "short_rate": st["short"] / n if n else None,
    }


def doc_metadata(idx: Any, keys: list[str]) -> dict[str, dict[str, Any]]:
    """Each message's metadata from its chunk 0 (subject, body), by message key."""
    return {
        chunks.message_key(v["key"]): v.get("metadata") or {}
        for v in idx.get([chunks.doc_key(k) for k in keys], metadata=True)
    }


def query_sets(ctx: Ctx, stage: str, names: tuple[str, ...], model: str | None) -> list[str]:
    """The keys of the named sets that are absent, empty or stale."""
    return [k for n in names for k in _keys(ctx, stage, n) if not items(read(ctx, stage, n, model))]


def warn(msg: str) -> None:
    print(f"WARNING: {msg}", file=sys.stderr, flush=True)


def is_personal(x: dict[str, Any]) -> bool:
    """Whether a query (or its saved run) is about the owner's own mail."""
    return x["set"] == "jmap"


def is_enron(x: dict[str, Any]) -> bool:
    return x["set"].startswith("enron")


def known_items(ctx: Ctx, stage: str, model: str | None) -> list[dict[str, Any]]:
    """Personal queries from stage 1, Enron ones from step A in this run's mode,
    and this stage's own near-miss top-ups: the valid ones only. `model` is the
    model the stage's own sets must be by (None: any, for search load only)."""
    return [x for n in lineage.QUERIES for x in items(read(ctx, stage, n, model))]


def _keyword_texts(ctx: Ctx) -> list[str]:
    """Stage 1's keyword queries, used only as search load (M1, M2, cold)."""
    with lineage.not_a_dependency("search-load"):
        found = known_items(ctx, "stage1", None)
    return [x["query"] for x in found if x["style"] == "keyword"]


# --- benchmarks ---


def bench(ctx: Ctx, stage: str) -> None:
    prepare(ctx, stage, "bench")  # M4 tops up near-miss styles with new queries
    recs = load_records(ctx, stage)
    with ground_truth(recs) as gt:
        _bench(ctx, stage, recs, gt)
    ctx.progress.finish(f"bench-{stage}")


def _bench(ctx: Ctx, stage: str, recs: list[dict[str, Any]], gt: GroundTruth) -> None:
    search = Searcher(ctx)
    steps = [
        ("m1", lambda: m1_latency(ctx, stage, recs, gt, search)),
        ("m2", lambda: m2_filters(ctx, stage, recs, gt, search)),
        ("m3", lambda: m3_bm25(ctx, stage, recs, search)),
        ("m4", lambda: m4_known_item(ctx, stage, search)),
        ("m5", lambda: m5_highlight(ctx, stage)),
        ("m6", lambda: m6_rewrite(ctx, stage, search)),
        ("m7", lambda: m7_delete(ctx, stage, search, recs)),
        ("m8", lambda: m8_ingest(ctx, stage)),
        ("m9", lambda: m9_backfill(ctx, stage)),
    ]
    llm = ctx.cfg.llm
    for name, fn in steps:
        if read(ctx, stage, name, llm) is not None:
            continue
        if name == "m5" and stage != "stage1":
            continue  # recorded in stage 1
        if name == "m9" and stage != "stage2b":
            continue
        if name in ("m6", "m9") and stage.startswith("confirm"):
            continue  # informational; a confirmation re-runs what decides
        # Each phase saves whole or not at all: one cut part way is redone.
        chain.check(f"bench {stage} {name}")
        print(f"bench {stage}: {name}")
        with producing(ctx, stage, name, llm) as made:
            made.save(fn())
        if name == "m3":
            clear_m3_cases(ctx, stage)
        ctx.progress.update(f"bench-{stage}", done=name)


def _senders(gt: GroundTruth, lo: int, hi: int) -> list[str]:
    rows = gt.db.execute(
        "SELECT sender, count(*) c FROM docs WHERE sender IS NOT NULL AND sender != '' "
        "GROUP BY sender HAVING c BETWEEN ? AND ? ORDER BY sender",
        (lo, hi),
    )
    return [r[0] for r in rows]


def _top_addresses(gt: GroundTruth, n: int) -> list[str]:
    rows = gt.db.execute(
        "SELECT sender, count(*) c FROM docs GROUP BY sender ORDER BY c DESC LIMIT ?", (n,)
    )
    return [r[0] for r in rows if r[0]]


def restrictive_folder_filters(
    recs: list[dict[str, Any]], gt: GroundTruth, rng: random.Random, lo: int = 200, hi: int = 500
) -> list[dict[str, Any]]:
    """M1 shape 7: one Enron mailbox's folder plus a date range, matching a few
    hundred messages (lo to hi). Folders too small are skipped; a larger one
    gets a date window over about (lo + hi) / 2 of its messages."""
    dates: dict[str, list[int]] = defaultdict(list)
    for r in recs:
        if str(r.get("set", "")).startswith("enron") and r.get("date") and not is_test_record(r):
            for label in r.get("labels") or []:
                dates[label].append(int(r["date"]))
    out = []
    for label in sorted(dates):
        ds = sorted(dates[label])
        if len(ds) < lo:
            continue
        want = min(len(ds), (lo + hi) // 2)
        i = rng.randrange(len(ds) - want + 1)
        flt = {"$and": [{"labels": label}, {"date": {"$gte": ds[i], "$lte": ds[i + want - 1]}}]}
        if lo <= len(gt.matching(flt)) <= hi:
            out.append(flt)
    return out


def restrictive_text_cases(
    recs: list[dict[str, Any]], gt: GroundTruth, rng: random.Random, n: int = 30, common: int = 100
) -> list[tuple[str, dict[str, Any]]]:
    """M1 shape 8: a single term under a filter matching 3 to 50 messages, where
    the term is also common elsewhere (in at least `common` other messages)."""
    df = doc_freq([r for r in recs if not is_test_record(r)])
    by_sender: dict[str, list[dict[str, Any]]] = defaultdict(list)
    for r in recs:
        if r.get("from") and not is_test_record(r):
            by_sender[r["from"]].append(r)
    eligible = []
    for sender in _senders(gt, 3, 50):
        local = Counter(
            w
            for m in by_sender[sender]
            for w in set(_words(f"{m.get('subject', '')} {m.get('body', '')}"))
        )
        outside = {w: df[w] - c for w, c in local.items() if df[w] - c >= common}
        if outside:
            term = max(sorted(outside), key=lambda w: outside[w])
            eligible.append((term, {"from": sender}))
    rng.shuffle(eligible)
    return [eligible[i % len(eligible)] for i in range(n)] if eligible else []


def m1_latency(ctx, stage, recs, gt, search) -> dict[str, Any]:
    rng = random.Random(ctx.cfg.seed)
    texts = _keyword_texts(ctx)
    texts = (texts * 2)[:M1_QUERIES] or ["invoice", "meeting", "travel"] * (M1_QUERIES // 3)
    dates = sorted(r["date"] for r in recs if r.get("date"))
    lo_d, hi_d = dates[len(dates) // 4], dates[3 * len(dates) // 4]
    top5, top20 = _top_addresses(gt, 5), _top_addresses(gt, 20)
    selective = _senders(gt, 8, 12) or _senders(gt, 3, 50)

    def each(flt: Any) -> list[tuple[str, Any]]:
        return [(t, flt() if callable(flt) else flt) for t in texts]

    shapes: dict[str, tuple[str, list[tuple[str, Any]]]] = {
        "1-text": ("text", each(None)),
        "2-vector": ("vector", each(None)),
        "3-hybrid": ("hybrid", each(None)),
        "4-hybrid-date-person": (
            "hybrid",
            each({"$and": [{"date": {"$gte": lo_d, "$lte": hi_d}}, {"from": {"$in": top5}}]}),
        ),
        "5-hybrid-selective": ("hybrid", each(lambda: {"from": rng.choice(selective)})),
        "6-hybrid-broad-person": (
            "hybrid",
            each({"$or": [{"from": {"$in": top20}}, {"to": {"$in": top20}}]}),
        ),
    }
    if stage != "stage1":
        folders = restrictive_folder_filters(recs, gt, rng)
        if folders:
            shapes["7-hybrid-restrictive"] = ("hybrid", each(lambda: rng.choice(folders)))
        few = restrictive_text_cases(recs, gt, rng, n=len(texts))
        if few:
            shapes["8-text-restrictive"] = ("text", few)
        # An absent shape is left out: the verdict's required-measurements table
        # (requirements.py) names it and keeps the M1 marks from going green.
        for n in ("7-hybrid-restrictive", "8-text-restrictive"):
            if n not in shapes:
                warn(f"{stage}: M1 shape {n} has no filter matching its definition; not measured")
    out: dict[str, Any] = {"shapes": {}}
    since = Counter(search.stats)
    for name, (mode, cases) in shapes.items():
        s3v, emb, e2e = [], [], []
        for t, flt in cases:
            r = search.run(mode, t, flt=flt, top_k=10, fresh_embed=True)
            s3v.append(r["s3v"])
            emb.append(r["embed"])
            e2e.append(r["e2e"])
        out["shapes"][name] = {
            "mode": mode,
            "s3v_p50": percentile(s3v, 50),
            "s3v_p95": percentile(s3v, 95),
            "embed_p50": percentile(emb, 50),
            "embed_p95": percentile(emb, 95),
            "e2e_p50": percentile(e2e, 50),
            "e2e_p95": percentile(e2e, 95),
            "n": len(cases),
        }
    # Chunks collapsed to messages: how often a search needed another query
    # (msg $nin) to fill its top-K, and how often it came back short. Each
    # size has its own counts: top-1,000 searches are expected to be short.
    out["collapse"] = search.collapse_stats(since)
    before_big = Counter(search.stats)
    big_runs = [search.run("hybrid", t, top_k=1000) for t in texts]
    big = [r["e2e"] for r in big_runs]
    out["collapse_topk1000"] = search.collapse_stats(before_big)
    out["topk1000_messages_p50"] = percentile([len(r["keys"]) for r in big_runs], 50)
    out["topk_n"] = len(big)
    out["topk1000_p95"] = percentile(big, 95)
    before_small = Counter(search.stats)
    small = [search.run("hybrid", t, top_k=100)["e2e"] for t in texts]
    out["collapse_topk100"] = search.collapse_stats(before_small)
    out["topk100_p95"] = percentile(small, 95)
    out["warm_p50_s3v"] = max(v["s3v_p50"] for v in out["shapes"].values())
    out["warm_p95_e2e"] = max(v["e2e_p95"] for v in out["shapes"].values())
    vec = [out["shapes"][n] for n, (mode, _) in shapes.items() if mode != "text"]
    # Vector and hybrid shapes only: with synthetic vectors these are the less
    # trustworthy figures (plan, "Synthetic vectors can't decide quality").
    out["vector_dependent"] = {
        "warm_p50_s3v": max(v["s3v_p50"] for v in vec),
        "warm_p95_e2e": max(v["e2e_p95"] for v in vec),
        "topk1000_p95": out["topk1000_p95"],
    }
    return out


def shape_is_vector_dependent(name: str, shape: dict[str, Any]) -> bool:
    """Whether an M1 shape embeds the query or ranks by vector. Older results
    have no mode: the shape's name says it (``1-text``, ``8-text-restrictive``)."""
    mode = shape.get("mode") or name.split("-")[1]
    return mode != "text"


def m1_measurements(m1: dict[str, Any], cold_p95: float | None) -> list[dict[str, Any]]:
    """Every M1 figure per shape and statistic, flagged when it depends on vectors,
    so a synthetic step defers only the failures synthetic vectors could cause."""
    out = []
    for name, sh in m1["shapes"].items():
        vd = shape_is_vector_dependent(name, sh)
        for stat, key in (("warm_p50_s3v", "s3v_p50"), ("warm_p95_e2e", "e2e_p95")):
            out.append({"stat": stat, "shape": name, "value": sh[key], "vector_dependent": vd})
    # The top-K run and the cold probes are hybrid queries.
    for stat, shape, value in (
        ("topk1000_p95", "topk1000", m1.get("topk1000_p95")),
        ("cold_p95_e2e", "cold", cold_p95),
    ):
        if value is not None:
            out.append({"stat": stat, "shape": shape, "value": value, "vector_dependent": True})
    return out


def _label_counts(gt: GroundTruth, lo: int, hi: int) -> list[str]:
    rows = gt.db.execute(
        "SELECT value, count(*) c FROM labels GROUP BY value "
        "HAVING c BETWEEN ? AND ? ORDER BY value",
        (lo, hi),
    )
    return [r[0] for r in rows]


def _random_filter(rng: random.Random, recs: list[dict[str, Any]]) -> dict[str, Any]:
    r = rng.choice([x for x in recs if not is_test_record(x)])
    options: list[dict[str, Any]] = [
        {"type": r.get("type", "email")},
        {"from": {"$in": [r["from"]] if r.get("from") else ["nobody@example.com"]}},
        {"read": bool(r.get("read"))},
        {"flagged": bool(r.get("flagged"))},
    ]
    if r.get("labels"):
        options.append({"labels": rng.choice(r["labels"])})
    if r.get("date"):
        options.append({"date": {"$gte": r["date"] - 90 * 86400, "$lte": r["date"] + 90 * 86400}})
    if r.get("to"):
        options.append(person_filter([r["to"][0]]))
    picked = rng.sample(options, k=rng.randint(1, min(3, len(options))))
    return picked[0] if len(picked) == 1 else {"$and": picked}


def m2_filters(ctx, stage, recs, gt, search) -> dict[str, Any]:
    rng = random.Random(ctx.cfg.seed + 2)
    texts = _keyword_texts(ctx)
    texts = texts or ["invoice"]
    wrong, total = 0, 0
    for _ in range(M2_PRECISION_FILTERS):
        flt = _random_filter(rng, recs)
        res = search.run("hybrid", rng.choice(texts), flt=flt, top_k=100)
        for key in res["keys"]:
            if is_test_key(key):
                continue
            total += 1
            wrong += not gt.satisfies(key, flt)
    out: dict[str, Any] = {
        "precision": 1 - wrong / total if total else None,
        "precision_results": total,
        "precision_filters": M2_PRECISION_FILTERS,
        "wrong": wrong,
    }

    def recall(filters: list[dict[str, Any]], top_k: int, mode: str = "vector") -> float | None:
        found = want = 0
        for flt in filters:
            truth = gt.matching(flt)
            keys = set(search.run(mode, rng.choice(texts), flt=flt, top_k=top_k)["keys"])
            want += len(truth)
            found += len(truth & keys)
        return found / want if want else None

    # Each sample size is recorded: the verdict needs the plan's count of each.
    senders = _senders(gt, 3, 50)
    selective = rng.sample(senders, k=min(M2_SELECTIVE_FILTERS, len(senders)))
    out["selective_recall"] = recall([{"from": s} for s in selective], 100)
    out["selective_n"] = len(selective)
    if stage != "stage1":
        folders = _label_counts(gt, 200, 500)
        picked = rng.sample(folders, k=min(M2_RESTRICTIVE_FILTERS, len(folders)))
        out["restrictive_recall"] = recall([{"labels": f} for f in picked], 1000)
        out["restrictive_n"] = len(picked)
    found, want, used = _text_filter_recall(rng, recs, search, gt)
    recall_tf = found / want if want else None
    out["text_filter_topped_up"] = topup_text_filter(recall_tf)
    if out["text_filter_topped_up"]:  # within 3 points of 95% or 85%: 20 more queries
        f2, w2, used2 = _text_filter_recall(rng, recs, search, gt, exclude=used)
        found, want, used = found + f2, want + w2, used | used2
        recall_tf = found / want if want else None
    out["text_filter_recall"] = recall_tf
    out["text_filter_expected"] = want
    out["text_filter_n"] = len(used)
    out.update(_limits(search, gt, recs))
    out["person_across_types"] = _person_across_types(search, recs, gt)
    return out


def stems(text: str) -> set[str]:
    """Tokenised and stemmed as the highlighter does (M5)."""
    return stem_set(text)


def text_filter_truth(msgs: list[dict[str, Any]], term: str) -> set[str]:
    """Messages whose indexed subject or body contains the term, after stemming."""
    stem = next(iter(stems(term)), term)
    return {m["key"] for m in msgs if stem in stems(indexed_text(m))}


def _text_filter_recall(
    rng,
    recs,
    search,
    gt: GroundTruth,
    n: int = M2_TEXT_FILTER_QUERIES,
    exclude: set[str] | None = None,
) -> tuple[int, int, set[str]]:
    """Pooled recall of single-term text queries under a sender filter.

    The true set is every message the filter matches in SQLite whose indexed
    subject or body holds the term, so a sender is used only if the text of
    all its matching messages is known. Returns found, expected and the
    senders used (so a top-up can avoid them).
    """
    exclude = exclude or set()
    by_sender: dict[str, list[dict[str, Any]]] = defaultdict(list)
    for r in recs:
        if r.get("from") and r.get("set") in BODY_SETS and not is_test_record(r):
            by_sender[r["from"]].append(indexed_view(r))
    candidates = sorted(
        s
        for s, rs in by_sender.items()
        if 10 <= len(rs) <= 80
        and s not in exclude
        and any(m.get("set") == "jmap" for m in rs)
        and len(gt.matching({"from": s})) == len(rs)
    )
    found = want = 0
    used: set[str] = set()
    for sender in rng.sample(candidates, k=min(n, len(candidates))):
        msgs = by_sender[sender]
        counts = Counter(w for m in msgs for w in set(_words(m["subject"] + " " + m["body"])))
        terms = [w for w, c in counts.items() if 3 <= c <= 40 and len(w) > 4]
        if not terms:
            continue
        used.add(sender)
        term = rng.choice(sorted(terms))
        truth = text_filter_truth(msgs, term)
        keys = set(
            search.run(
                "text", term, flt={"from": sender}, top_k=100, fields=["subject", "body_en"]
            )["keys"]
        )
        want += len(truth)
        found += len(truth & keys)
    return found, want, used


def person_needles(recs: list[dict[str, Any]]) -> tuple[set[str], list[str]]:
    """The dedicated person-across-types needles (class ``person_rss``) and
    their addresses, as needles.json defines them."""
    person = [r for r in recs if r.get("needle_class") == "person_rss"]
    return {r["key"] for r in person}, sorted({r["from"] for r in person if r.get("from")})


def _accepts(search, gt, flt) -> dict[str, Any]:
    """Whether the filter is accepted, and if so whether it returns exactly
    the records ground truth says it matches (top-K above the true count)."""
    truth = gt.matching(flt)
    try:
        keys = set(search.run("vector", "test", flt=flt, top_k=len(truth) + 10)["keys"])
    except Exception as exc:  # the rejection itself is the measurement
        return {"accepted": False, "error": type(exc).__name__ + ": " + str(exc)[:200]}
    return {
        "accepted": True,
        "error": "",
        "exact": keys == truth,
        "missing": sorted(truth - keys),
        "wrong": sorted(keys - truth),
    }


def _limits(search, gt, recs) -> dict[str, Any]:
    # The person's real addresses first, padded with addresses nothing uses,
    # so a working filter has a known, non-empty answer to compare.
    _, real = person_needles(recs)
    addrs = [*real, *(f"limit{i}@example.com" for i in range(MAX_CONDITIONS + 1))]
    addrs = addrs[: MAX_CONDITIONS + 1]
    out = {}
    for label, n in (("in_100", MAX_CONDITIONS), ("in_101", MAX_CONDITIONS + 1)):
        out[label] = _accepts(search, gt, {"from": {"$in": addrs[:n]}})
    for label, n in (("or_100", MAX_CONDITIONS), ("or_101", MAX_CONDITIONS + 1)):
        out[label] = _accepts(search, gt, {"$or": [{"from": a} for a in addrs[:n]]})
    out["person_40"] = _accepts(search, gt, person_filter(addrs[:40]))
    return {
        "limits": out,
        "limits_ok": limits_ok(out),
        "in_values_counted": "per value"
        if not out["in_101"]["accepted"] and out["in_100"]["accepted"]
        else ("per operator" if out["in_101"]["accepted"] else "unclear"),
    }


def limits_ok(out: dict[str, dict[str, Any]]) -> bool:
    """100 constraints work (return exactly the true matches), 101 are rejected
    cleanly, and a 40-address person fits and works.

    The `$or` form is the one whose constraint count is unambiguous; how `$in`
    values are counted is recorded separately.
    """

    def works(r: dict[str, Any]) -> bool:
        return bool(r["accepted"] and r.get("exact"))

    return works(out["or_100"]) and not out["or_101"]["accepted"] and works(out["person_40"])


def _person_across_types(search, recs, gt) -> dict[str, Any]:
    """Every dedicated person_rss needle comes back under one filter on the
    person's addresses. Another record counts only if ground truth says it
    matches the filter (needle:0664 is an ordinary needle from the same email
    address): it is a genuine match, so allowed, but never stands in for a
    missing dedicated record."""
    expected, addresses = person_needles(recs)
    flt = person_filter(addresses)
    truth = gt.matching(flt)
    returned = set(search.run("vector", "garden notes", flt=flt, top_k=len(truth) + 10)["keys"])
    wrong = {k for k in returned if not gt.satisfies(k, flt)}
    missing = expected - returned
    types = {r.get("type") for r in recs if r["key"] in expected}
    return {
        "returned": len(returned),
        "expected": sorted(expected),
        "missing": sorted(missing),
        "extra": sorted(returned - expected - wrong),
        "wrong": sorted(wrong),
        "types": sorted(t for t in types if t),
        "pass": bool(expected) and len(types) > 1 and not missing and not wrong,
    }


def _hit(keys: list[str], hits: set[str], k: int = 10) -> int:
    return success_at_k(keys, hits, k)


M3_WANT = M3_COUNTS  # the original sampler's quotas (m3_cases)
RARE_WANT = M3_RARE_WANT


def m3(ctx: Ctx, stage: str) -> None:
    """M3 on its own (`make spike-local STEP=m3 STAGE=stage1`): remakes a missing
    or stale result, such as one from the original rare-word sampler, and
    nothing else. It needs no FRESH=1, which guards work that costs money: this
    makes no model call, and only the report reads the result."""
    if read(ctx, stage, "m3", None) is not None:
        print(f"M3: {artifact_key(ctx, stage, 'm3')} is current: nothing to do")
        return
    recs = load_records(ctx, stage)
    with producing(ctx, stage, "m3", None) as made:
        made.save(m3_bm25(ctx, stage, recs, Searcher(ctx)))
    clear_m3_cases(ctx, stage)


def m3_bm25(ctx, stage, recs, search) -> dict[str, Any]:
    """Every class, with rare words from rarewords.py. The original sampler's
    words are scored too, for the report only: they are drawn first and as they
    always were, so the other classes' cases (whose top-ups avoid the messages
    already used) are unchanged."""
    out, cases = _m3_original(ctx, stage, recs, search)
    originals = cases.pop("rare_word", [])
    near = [c for c in out["topped_up"] if c != "rare_word"]
    original = {"rate": out["classes"].get("rare_word"), "n": len(originals)}

    want, wanted = {"rare_word": RARE_WANT}, RARE_WANT
    first, extra = RARE_SEED_OFFSETS
    found = saved_m3_cases(ctx, stage, recs, want, set(), first, rarewords.cases)
    scored = _score_m3(search, found)
    if topup_m3_classes(scored["classes"]):
        used = {c["target"] for c in found["rare_word"]}
        more = saved_m3_cases(ctx, stage, recs, want, used, extra, rarewords.cases)
        found = {"rare_word": found["rare_word"] + more.get("rare_word", [])}
        scored = _score_m3(search, found)
        near.append("rare_word")
        wanted += RARE_WANT
    for part in ("classes", "raw", "counts"):
        kept = {c: v for c, v in out.get(part, {}).items() if c != "rare_word"}
        out[part] = {**scored.get(part, {}), **kept}
    rare = found.get("rare_word", [])
    out["original_sampler"] = original
    out["rare_words"] = {"wanted": wanted, **rarewords.elsewhere(recs, rare)}
    out["topped_up"] = near
    saved = {**cases, "rare_word": rare, "rare_word_original": originals}
    ctx.store.put_json(_q(ctx, stage, "m3-cases.json"), saved)
    out["probes"] = m3_probes(search)
    return out


def _m3_original(ctx, stage, recs, search) -> tuple[dict[str, Any], dict[str, list]]:
    """M3 as first run: every class by m3_cases, near misses doubled. Returns
    the scores and the cases."""
    cases = saved_m3_cases(ctx, stage, recs, M3_WANT, set(), seed_offset=3)
    out = _score_m3(search, cases)
    # Near misses: a class within 5 points of its mark is doubled with new targets.
    near = topup_m3_classes(out["classes"])
    if near:
        used = {c["target"] for items in cases.values() for c in items}
        want = {c: M3_WANT[c] for c in near}
        extra = saved_m3_cases(ctx, stage, recs, want, used, seed_offset=4)
        for cls, items in extra.items():
            cases[cls] = cases.get(cls, []) + items
        out = _score_m3(search, cases)
    out["topped_up"] = near
    return out, cases


M3_SEED_OFFSETS = (3, 4)  # the cases, then a near miss's extra cases
RARE_SEED_OFFSETS = (30, 31)  # the same, for the rare words in visible text


def _m3_wip_key(ctx: Ctx, stage: str, seed_offset: int) -> str:
    return _q(ctx, stage, f"m3-cases-wip-{seed_offset}.json")


def _m3_basis(
    ctx: Ctx, recs: list[dict[str, Any]], want: dict[str, int], exclude: set[str], seed_offset: int
) -> dict[str, Any]:
    """Everything m3_cases reads: its seed, quotas, exclusions and the indexed
    text and needle fields of the personal messages and needles."""
    h = hashlib.sha256()
    for r in recs:
        if r.get("set") not in ("jmap", "needles"):
            continue
        v = indexed_view(r)
        for part in ("key", "set", "subject", "body", "needle_class", "needle_query", "lang"):
            h.update(str(v.get(part) or "").encode())
            h.update(b"\x00")
    return {
        "seed": ctx.cfg.seed + seed_offset,
        "want": want,
        "exclude": _digest(*sorted(exclude)),
        "records": h.hexdigest()[:16],
    }


def saved_m3_cases(
    ctx: Ctx,
    stage: str,
    recs: list[dict[str, Any]],
    want: dict[str, int],
    exclude: set[str],
    seed_offset: int,
    build: Callable[..., dict[str, list[dict[str, Any]]]] | None = None,
) -> dict[str, list[dict[str, Any]]]:
    """m3_cases (or `build`'s cases), saved as soon as they are built: a build cut while scoring
    them resumes with the same cases rather than build them again. Kept only
    while every input is the same (the basis); removed once M3 is saved."""
    store = lineage.untracked(ctx.store, "work-in-progress")
    key = _m3_wip_key(ctx, stage, seed_offset)
    basis = _m3_basis(ctx, recs, want, exclude, seed_offset)
    if store.exists(key):
        found = store.get_json(key)
        if found.get("basis") == basis:
            print(f"M3: reusing the cases saved in {key}")
            return found["cases"]
        print(f"M3: {key} is from other inputs: building the cases again")
    cases = (build or m3_cases)(ctx, recs, want, exclude, seed_offset)
    store.put_json(key, {"basis": basis, "cases": cases})
    return cases


def clear_m3_cases(ctx: Ctx, stage: str) -> None:
    store = lineage.untracked(ctx.store, "work-in-progress")
    for offset in (*M3_SEED_OFFSETS, *RARE_SEED_OFFSETS):
        key = _m3_wip_key(ctx, stage, offset)
        if store.exists(key):
            store.delete(key)


def _score_m3(search, cases: dict[str, list[dict[str, Any]]]) -> dict[str, Any]:
    out: dict[str, Any] = {"classes": {}, "raw": {}, "analyzers": {}}
    postfilter_ms: list[float] = []
    for cls, items in cases.items():
        ok = ok_raw = 0
        per_field: Counter[str] = Counter()
        field_n: Counter[str] = Counter()
        for c in items:
            hits = set(c["hits"])
            if cls == "stemming":
                for field in ("body_en", "body_std"):
                    res = search.run(
                        "text", c["query"], flt={"threadId": c["target"]}, top_k=5, fields=[field]
                    )
                    per_field[field] += bool(hits & set(res["keys"]))
                continue
            raw = search.run(
                "text",
                c["query"],
                top_k=10,
                fields=["subject", "body_en", "body_std", "from_display"],
            )
            ok_raw += _hit(raw["keys"], hits)
            res = search.run("text", c["query"], top_k=10)
            keys = res["keys"]
            if cls == "phrase":
                keys, added_s = phrase_postfilter(search, c["query"])
                postfilter_ms.append(added_s * 1000)
            ok += _hit(keys, hits)
            if cls == "non_english":  # each analyzer, the routed language's included
                routed = [f"body_{c['lang']}"] if c.get("lang") in ROUTED_LANGS else []
                for field in ("body_en", "body_std", *routed):
                    r2 = search.run("text", c["query"], top_k=10, fields=[field])
                    per_field[field] += _hit(r2["keys"], hits)
                    field_n[field] += 1
        n = len(items) or 1
        if cls == "stemming":
            out["classes"][cls] = per_field["body_en"] / n
            out["analyzers"][cls] = {k: v / n for k, v in per_field.items()}
        else:
            out["classes"][cls] = ok / n
            out["raw"][cls] = ok_raw / n
            if per_field:
                out["analyzers"][cls] = {k: v / field_n[k] for k, v in per_field.items()}
        out.setdefault("counts", {})[cls] = len(items)
    # The phrase post-filter's added latency (plan, M3 mitigations).
    out["phrase_postfilter_ms"] = {
        "p50": percentile(postfilter_ms, 50),
        "p95": percentile(postfilter_ms, 95),
    }
    return out


def phrase_postfilter(search: Searcher, query: str) -> tuple[list[str], float]:
    """Fetch the top 200 by BM25 and put results containing the exact phrase
    (its words adjacent, as M3 cases are chosen) first. Returns the keys and
    the added time in seconds."""
    phrase = " ".join(_words(query))
    t0 = time.perf_counter()
    res = search.run("text", query.strip('"'), top_k=200, metadata=True)
    exact = []
    for r in res["results"]:
        md = r.get("metadata") or {}
        if any(phrase in " ".join(_words(md.get(f) or "")) for f in ("subject", "body_en")):
            exact.append(r["key"])
    rest = [k for k in res["keys"] if k not in exact]
    return exact + rest, time.perf_counter() - t0


def m3_cases(
    ctx, recs, want: dict[str, int], exclude: set[str], seed_offset: int
) -> dict[str, list[dict[str, Any]]]:
    """Known-item cases for the classes in `want`, avoiding targets in `exclude`.

    `exclude` limits only which messages become targets: excluded messages are
    still in the index, so document frequencies, near-duplicate clusters and
    the messages holding a phrase or address are counted over all of them.
    Each body is tokenised once (corpustext.CorpusText): the cases are those a
    scan of every body per phrase or address finds, in near-linear time.
    """
    rng = random.Random(ctx.cfg.seed + seed_offset)
    # Words, phrases and addresses come from the indexed text only: one past
    # the 32 KiB body cut would be an unanswerable query, a false red.
    jmap = [indexed_view(r) for r in recs if r.get("set") == "jmap" and r.get("body")]
    needles = [indexed_view(r) for r in recs if r.get("set") == "needles"]
    text = CorpusText(jmap, needles, check=chain.check)
    chain.check("M3 near-duplicate clusters")
    clusters = near_duplicate_clusters(jmap) if jmap else {}
    targets = [i for i, r in enumerate(jmap) if r["key"] not in exclude]
    cases: dict[str, list[dict[str, Any]]] = defaultdict(list)
    for n, i in enumerate(rng.sample(targets, k=len(targets)) if "rare_word" in want else []):
        if len(cases["rare_word"]) >= want["rare_word"]:
            break
        if n % 500 == 0:
            chain.check("M3 rare-word cases")
        r = jmap[i]
        words = text.unique_words(i, longer_than=4)
        if words:
            word = words[0]
            # A near duplicate counts only if it holds the word too (plan, M4:
            # every cluster hit satisfies what is identifying in the query).
            cluster = clusters.get(r["key"], {r["key"]})
            hits = {r["key"]} | {
                text.keys[j] for k in cluster for j in text.position.get(k, ()) if text.has(j, word)
            }
            cases["rare_word"].append({"target": r["key"], "query": word, "hits": sorted(hits)})
    for n, i in enumerate(rng.sample(targets, k=len(targets)) if "phrase" in want else []):
        if len(cases["phrase"]) >= want["phrase"]:
            break
        if n % 100 == 0:
            chain.check("M3 phrase cases")
        toks = text.joined[i].split(" ")
        for a, b in itertools.pairwise(toks):
            if text.df(a) >= 20 and text.df(b) >= 20:
                holders = text.phrase_holders(a, b, most=3)
                if holders:
                    cases["phrase"].append(
                        {"target": jmap[i]["key"], "query": f'"{a} {b}"', "hits": holders}
                    )
                    break
    by_class = defaultdict(list)
    for nd in needles:
        if nd["key"] not in exclude:
            by_class[nd.get("needle_class")].append(nd)
    # Email addresses: half from real mail bodies, the rest from the needles.
    real_emails: list[dict[str, Any]] = []
    for n, i in enumerate(targets if "email" in want else []):
        if len(real_emails) >= want["email"] // 2:
            break
        if n % 500 == 0:
            chain.check("M3 email cases")
        r = jmap[i]
        for addr in EMAIL_PATTERN.findall(r["body"]):
            holders = text.address_holders(addr)
            if len(holders) <= 3:
                real_emails.append({"target": r["key"], "query": addr.lower(), "hits": holders})
                break
    quota = {c: want.get(c, 0) for c in ("codes", "email", "stemming", "non_english")}
    if "email" in want:
        quota["email"] = want["email"] - len(real_emails)
    for cls in ("codes", "email", "stemming", "non_english"):
        if cls not in want:
            continue
        for nd in rng.sample(by_class[cls], k=min(quota[cls], len(by_class[cls]))):
            if cls == "stemming":
                q = nd["needle_query"].split()[0]
                hits = [nd["key"]]
            elif cls == "non_english":
                # Every needle whose indexed text holds the shared query word
                # answers it equally: ground truth by content, not by class.
                q = nd["needle_query"]
                hits = [x["key"] for x in needles if q.lower() in indexed_text(x).lower()]
            else:
                q, hits = nd["needle_query"], [nd["key"]]
            cases[cls].append(
                {"target": nd["key"], "query": q, "hits": hits, "lang": nd.get("lang")}
            )
    if real_emails:
        cases["email"] += real_emails
    return dict(cases)


def m3_probes(search: Searcher) -> dict[str, Any]:
    """Behaviour the docs don't state: AND or OR, quoting, how tokens split."""
    out: dict[str, Any] = {}
    a = search.run("text", "jane.doe+billing@example.co.nz", top_k=5, scores=True)
    out["email_scores"] = [r.get("scores") for r in a["results"]][:3]
    for q in ("B-213", "113-4829301-2217465", '"kitchen tap"', "garden notes"):
        r = search.run("text", q, top_k=10, scores=True)
        out[q] = {
            "returned": len(r["keys"]),
            "scores": [r2.get("scores", {}).get("bm25Scores") for r2 in r["results"][:3]],
        }
    one = search.run("text", "marae", top_k=50)["keys"]
    two = search.run("text", "marae tandarts", top_k=50)["keys"]
    out["multi_term"] = "OR" if set(two) - set(one) else "AND or subset"
    return out


def run_id(q: dict[str, Any]) -> str:
    """An M4 run's address: a hash of the query it ran, so a run is only ever
    scored for that query."""
    return _digest(json.dumps(q, sort_keys=True))


def m4_runs(ctx: Ctx, stage: str, queries: list[dict[str, Any]]) -> dict[str, Any]:
    """The stored M4 run of each query, by query id (queries not yet run are absent)."""
    key = _b(ctx, stage, "m4-runs.json")
    cache = ctx.store.get_json(key) if ctx.store.exists(key) else {}
    out = {}
    for q in queries:
        run = cache.get(run_id(q))
        if run is not None:
            out[query_id(q)] = run
    return out


def query_id(q: dict[str, Any]) -> str:
    return f"{q['set']}:{q['target']}:{q['style']}"


def complete_runs(ctx: Ctx, stage: str) -> tuple[list[dict[str, Any]], dict[str, Any]]:
    """The stage's known-item queries and the M4 run of every one of them."""
    queries = known_items(ctx, stage, ctx.cfg.llm)
    runs = m4_runs(ctx, stage, queries)
    if len(runs) != len(queries):  # every query M4 scored must have its run
        raise Incomplete(
            f"{stage}: {_b(ctx, stage, 'm4-runs.json')} has runs for {len(runs)} of "
            f"{len(queries)} known-item queries. Run bench first: "
            + lineage.step_command(stage, "bench", ctx.cfg.llm, ctx.mode(stage))
        )
    return queries, runs


def m4_known_item(ctx, stage, search) -> dict[str, Any]:
    llm = ctx.cfg.llm
    runs_key = _b(ctx, stage, "m4-runs.json")
    cache = ctx.store.get_json(runs_key) if ctx.store.exists(runs_key) else {}
    while True:
        queries = known_items(ctx, stage, llm)
        for i, q in enumerate(queries):
            if run_id(q) in cache:
                continue
            try:
                chain.check(f"M4 query {i + 1} of {len(queries)}")
            except chain.Deadline:
                ctx.store.put_json(runs_key, cache)  # the runs so far, to resume from
                ctx.progress.update(f"bench-{stage}-m4", done=len(cache))
                raise
            flt = to_filter(q.get("filters") or {}) if q["style"] == "filters" else None
            run: dict[str, Any] = {k: q[k] for k in ("style", "set", "hits", "target")}
            for mode in MODES:
                r = search.run(
                    mode,
                    q["query"],
                    flt=flt,
                    top_k=10,
                    metadata=mode != "vector",
                    scores=mode != "vector",
                )
                run[mode] = r["keys"]
                run[f"{mode}_e2e"] = r["e2e"]
                if mode != "vector":
                    run[f"{mode}_bm25"] = [
                        bool((x.get("scores") or {}).get("bm25Scores")) for x in r["results"]
                    ]
            cache[run_id(q)] = run
            if i % 25 == 0:
                ctx.store.put_json(runs_key, cache)
                ctx.progress.update(f"bench-{stage}-m4", done=len(cache))
        ctx.store.put_json(runs_key, cache)
        summary = summarise_m4(m4_runs(ctx, stage, queries), stage, ctx.mode(stage))
        summary["missing_inputs"] = query_sets(ctx, stage, lineage.QUERIES[:2], llm)
        if read(ctx, stage, "topup-done", llm) is not None:
            break
        # Near misses, at every stage: a style within 5 points of its mark gets
        # 50 more personal queries. With synthetic vectors the semantic styles
        # are recorded only, so they aren't topped up.
        styles = topup_styles(summary["styles"])
        if ctx.mode(stage) == "synthetic":
            styles = [st for st in styles if st not in ("paraphrase", "meaning")]
        if styles:
            print(f"topping up styles within 5 points of their mark: {styles}")
            name = "personal-queries" if stage == "stage1" else "topup-queries"
            _generate(ctx, stage, "jmap", name, styles, 50)
        _topups_done(ctx, stage, styles)
        if not styles:
            break
    for k in summary["missing_inputs"]:
        warn(f"{stage}: known-item queries {k} are missing; their marks are not measured")
    return summary


def _topups_done(ctx: Ctx, stage: str, styles: list[str]) -> None:
    """The marker that the stage's top-ups are complete: it reads the set they
    went into, so it is valid only while that set is as it was then."""
    name = "personal-queries" if stage == "stage1" else "topup-queries"
    with producing(ctx, stage, "topup-done", ctx.cfg.llm) as made:
        read(ctx, stage, name, ctx.cfg.llm)
        made.save({"styles": styles})


RRF_K = 60


def own_fusion(text: list[str], hybrid: list[str], k: int = 10) -> list[str]:
    """Own fusion (plan, M3 mitigations): text-only and hybrid run in parallel and
    merged in our code by reciprocal rank (1 / (60 + rank), summed)."""
    score: dict[str, float] = defaultdict(float)
    for ranked in (hybrid, text):
        for i, key in enumerate(ranked, 1):
            score[key] += 1 / (RRF_K + i)
    order = list(dict.fromkeys([*hybrid, *text]))
    return sorted(order, key=lambda key: -score[key])[:k]


def _ranked(r: dict[str, Any], mode: str) -> list[str]:
    return own_fusion(r["text"], r["hybrid"]) if mode == "fusion" else r[mode]


def summarise_m4(runs: dict[str, Any], stage: str, vectors: str) -> dict[str, Any]:
    personal = {k: v for k, v in runs.items() if v["set"] == "jmap"}
    enron = {k: v for k, v in runs.items() if v["set"].startswith("enron")}
    out: dict[str, Any] = {"modes": {}, "styles": {}, "n": len(personal)}
    for mode in (*MODES, "fusion"):
        by_style: dict[str, list[int]] = defaultdict(list)
        s5: dict[str, list[int]] = defaultdict(list)
        rr: dict[str, list[float]] = defaultdict(list)
        for r in personal.values():
            hits, ranked = set(r["hits"]), _ranked(r, mode)
            by_style[r["style"]].append(_hit(ranked, hits, 10))
            s5[r["style"]].append(_hit(ranked, hits, 5))
            rr[r["style"]].append(reciprocal_rank(ranked, hits))
        allv = [v for vs in by_style.values() for v in vs]
        out["modes"][mode] = {
            "success10": mean(allv),
            "success5": mean([v for vs in s5.values() for v in vs]),
            "mrr": mean([v for vs in rr.values() for v in vs]),
            "ci": proportion_ci(mean(allv), len(allv)),
            "styles": {
                s: {
                    "success10": mean(v),
                    "success5": mean(s5[s]),
                    "mrr": mean(rr[s]),
                    "n": len(v),
                    "ci": proportion_ci(mean(v), len(v)),
                }
                for s, v in by_style.items()
            },
        }
    hyb = {s: v["success10"] for s, v in out["modes"]["hybrid"]["styles"].items()}
    fus = {s: v["success10"] for s, v in out["modes"]["fusion"]["styles"].items()}
    out["styles_hybrid"], out["styles_fusion"] = hyb, fus
    # Kept per mode so a synthetic step can join each mode with its own stage 1
    # semantic styles before choosing between modes (report.combine_synthetic).
    out["styles_by_mode"] = {"hybrid": hyb, "fusion": fus}
    # Own fusion may stand in for hybrid on any mark (plan, M4 pass marks): each
    # style's mark takes the better of the two; overall takes hybrid's or
    # fusion's mean whole, so it is never a per-style mix. Each style weighs
    # the same, so a near-miss top-up only refines its own style.
    out["styles"] = {s: max(hyb[s], fus[s]) for s in hyb}
    out["fusion_used"] = [s for s in hyb if fus[s] > hyb[s]]
    out["overall"] = max(mean(list(hyb.values())), mean(list(fus.values()))) if hyb else None
    par = [
        max(r["hybrid_e2e"], r["text_e2e"])
        for r in personal.values()
        if r.get("hybrid_e2e") is not None and r.get("text_e2e") is not None
    ]
    out["fusion_e2e_p95"] = percentile(par, 95)
    out["hybrid_e2e_p95"] = percentile(
        [r["hybrid_e2e"] for r in personal.values() if r.get("hybrid_e2e") is not None], 95
    )
    strict: dict[str, list[int]] = defaultdict(list)
    for r in personal.values():
        strict[r["style"]].append(_hit(r["hybrid"], {r.get("target") or r["hits"][0]}, 10))
    strict_styles = {s: mean(v) for s, v in strict.items()}
    out["strict"] = {
        "styles": strict_styles,
        "overall": mean(list(strict_styles.values())) if strict_styles else None,
    }
    out["overall_bootstrap"] = bootstrap_ci(
        [_hit(r["hybrid"], set(r["hits"])) for r in personal.values()]
    )
    for other in ("text", "vector"):
        a = [_hit(r["hybrid"], set(r["hits"])) for r in personal.values()]
        b = [_hit(r[other], set(r["hits"])) for r in personal.values()]
        if a:
            out[f"hybrid_minus_{other}"] = paired_bootstrap_diff(a, b)
    if enron:
        # With synthetic vectors the Enron queries are scored text-only, over the
        # four keyword-like styles (plan, section 6): text-only can't answer the
        # paraphrase and meaning styles, so they'd pull the mark down unfairly.
        synthetic = vectors == "synthetic"
        mode = "text" if synthetic else "hybrid"
        scored = [r for r in enron.values() if not synthetic or r["style"] in KEYWORD_LIKE]
        hits = [_hit(r[mode], set(r["hits"])) for r in scored]
        out["enron_overall"] = mean(hits) if hits else None  # unmeasured, never 0%
        if hits and not synthetic:  # own fusion may stand in for hybrid
            out["enron_hybrid"] = out["enron_overall"]  # what grade-top must agree with
            fused = mean([_hit(_ranked(r, "fusion"), set(r["hits"])) for r in scored])
            if fused > out["enron_overall"]:
                out["enron_overall"], mode = fused, "fusion"
        out["enron_mode"] = mode
        out["enron_n"] = len(scored)
    return out


# The fields M5 highlights: the subject, sender display name and body as the
# index returns them (metadata.indexed_view's subject, from_name and body),
# all searched by default, so a BM25 match in any of them can be highlighted.
HIGHLIGHT_FIELDS = ("subject", "from_display", "body_en")


def highlight_result(query: str, md: dict[str, Any]) -> tuple[int, str]:
    """Matches across the highlighted fields, and the best field's snippet."""
    matches, snippet, best = 0, "", 0
    for field in HIGHLIGHT_FIELDS:
        h = highlight(query, md.get(field) or "")
        matches += h.matches
        if h.matches > best:
            best, snippet = h.matches, h.snippet
    return matches, snippet


def measure_highlighting(search: Any, queries: list[str]) -> dict[str, Any]:
    """M5 over the text-only and hybrid top 10 of each query: coverage of BM25
    hits, the time per result to highlight all its fields, and the metadata
    payload a page of 100 results would carry."""
    bm25_hits = matched = vector_only_none = vector_total = 0
    times: list[float] = []
    sizes: list[int] = []
    snippets: list[str] = []
    for query, mode in ((q, m) for q in queries for m in ("text", "hybrid")):
        res = search.run(mode, query, top_k=10, metadata=True, scores=True)
        for x in res["results"]:
            md = x.get("metadata") or {}
            sizes.append(total_size(md))
            t0 = time.perf_counter()
            matches, snippet = highlight_result(query, md)
            times.append((time.perf_counter() - t0) * 1000)
            if (x.get("scores") or {}).get("bm25Scores"):
                bm25_hits += 1
                matched += matches > 0
                if len(snippets) < 20 and matches:
                    snippets.append(snippet)
            else:
                vector_total += 1
                vector_only_none += matches == 0
    coverage = matched / bm25_hits if bm25_hits else None
    p95_ms = percentile(times, 95)
    return {
        "coverage": coverage,
        "ms_p95": p95_ms,
        "bm25_hits": bm25_hits,
        "vector_only_nothing_share": vector_only_none / vector_total if vector_total else None,
        "pass": coverage is not None and coverage >= 0.95 and (p95_ms or 0) <= 5,
        # Returning body_en for 100 results can pass the 500 KB free per query.
        "payload_bytes_per_100": 100 * mean(sizes) if sizes else None,
        "times_ms": times,
        "snippets": snippets,
    }


def m5_highlight(ctx, stage) -> dict[str, Any]:
    texts = [q["query"] for q in known_items(ctx, stage, ctx.cfg.llm)]  # all M4 queries
    out = measure_highlighting(Searcher(ctx), texts)
    snippets = out.pop("snippets")
    out.pop("times_ms")
    # Snippets quote personal mail: a separate file, never copied into git.
    ctx.store.put_bytes(
        _res(ctx, stage, "m5-snippets.md"),
        ("\n\n".join(f"- {s}" for s in snippets) + "\n").encode(),
    )
    return out


def corpus_chunk_counts(ctx: Ctx, stage: str) -> list[int]:
    """Body chunks per message over the stage's sets, from the embed stats."""
    corpus = lineage.untracked(ctx.store, "corpus")
    scheme = ctx.cfg.chunking.scheme
    out: list[int] = []
    for s in STAGE_SETS[stage]:
        out += embed_stats(corpus, ctx.set_mode(s), s, scheme)["chunks_per_message"]
    return out


def m6_rewrite(ctx, stage, search) -> dict[str, Any]:
    """Informational: relabel dedicated label-test threads, never the corpus.
    Each test message has as many chunks as a message drawn from the corpus,
    and every chunk carries the label, so every chunk is rewritten."""
    index = LabeltestIndex(search.idx, search.embedder, ctx.cfg.chunking)
    records = generate_labeltest(stage, corpus_chunk_counts(ctx, stage))
    return run_label_test(index, stage, records)


M7_CONTROLS = 20


def m7_delete(ctx, stage, search, recs) -> dict[str, Any]:
    """Controls: corpus keys checked before and after, so a delete that takes
    more than the delete-test keys fails. A delete removes every chunk."""
    keys = sorted(r["key"] for r in recs if not is_test_record(r))
    controls = random.Random(ctx.cfg.seed + 7).sample(keys, k=min(M7_CONTROLS, len(keys)))
    index = DeltestIndex(search.idx, search.embedder, ctx.cfg.chunking)
    return run_delete_test(index, stage, controls=controls)


def m8_ingest(ctx, stage) -> dict[str, Any]:
    """Loading figures from the load markers: the message count, the vector
    count, the time and the billed PUT bytes all come from the same markers,
    so the per-message cost (every chunk of a message included) doesn't
    depend on how a stage's sets are split (a confirmation PUTs its reused
    personal vectors too, and pays for them)."""
    sets = NEW_SETS[stage]
    loaded = load_s = 0.0
    put_bytes = put_calls = vectors = 0
    corpus = lineage.untracked(ctx.store, "corpus")
    scheme = ctx.cfg.chunking.scheme
    for s in sets:
        prefix = loaded_prefix(ctx.set_mode(s), ctx.cfg.index, s)
        for key in corpus.list(prefix):
            m = corpus.get_json(key)
            loaded += m["count"]
            load_s += m["seconds"]
            put_bytes += m["bytes"]
            put_calls += m["calls"]
            vectors += m.get("vectors", m["count"])
    stats = [embed_stats(corpus, ctx.set_mode(s), s, scheme) for s in sets]
    emb = {
        k: sum(st[k] for st in stats)
        for k in ("count", "vectors", "chars", "tokens", "seconds", "shortened")
    }
    per_chunks = [c for st in stats for c in st["chunks_per_message"]]
    per_tokens = [t for st in stats for t in st["tokens_per_message"]]
    load_usd = put_bytes / 1e9 * S3V_PUT_PER_GB  # PutVectors is billed by size
    out = {
        "loaded": loaded,
        "vectors_loaded": vectors,
        "vectors_per_message": vectors / loaded if loaded else None,
        "load_seconds": load_s,
        "load_usd": load_usd,
        "vectors_per_s": vectors / load_s if load_s else None,
        "embed_tokens": emb["tokens"],
        "embed_chars": emb["chars"],
        "embed_seconds": emb["seconds"],
        # Reported, not judged (plan, M8): this step's embedding cost and rate.
        "embed_usd": emb["tokens"] / 1e6 * TITAN_PRICE_PER_M,
        "embed_tokens_per_message": emb["tokens"] / emb["count"] if emb["count"] else None,
        "embed_vectors": emb["vectors"],
        # Chunks Titan rejected as over 8,192 tokens: halved here, but the real
        # indexer would fail on them and the message would not be indexed.
        "embed_shortened": emb["shortened"],
        "chunks_per_message": chunks.percentiles(per_chunks),
        "tokens_per_message": chunks.percentiles(per_tokens),
        "scheme": scheme,
        "added_chars": emb["chars"],
        "added_messages": emb["count"],
        "put_gb": put_bytes / 1e9,
        "put_calls": put_calls,
        "put_usd_per_gb": S3V_PUT_PER_GB,
    }
    synthetic = ctx.mode(stage) == "synthetic"
    s1 = out if stage == "stage1" else read(ctx, "stage1", "m8", None)
    if s1 is None:
        raise Incomplete(f"{stage} M8 projects from stage 1's M8, which is missing or stale")
    out.update(import_projection(s1, out, synthetic))
    return out


def m9_backfill(ctx, stage) -> dict[str, Any]:
    """Resumable: whether the field was added is read from the index itself,
    never from a marker, so a failed request is made again and a build cut
    while the field backfills waits on in the next, timed from the first start."""
    idx = ctx.index()
    name = f"M9 backfill of from on {ctx.cfg.index}"
    with chain.waiting(ctx.store, name, INDEX_WAIT_S) as since:
        status = idx.text_fields().get("from")
        if status is None:
            idx.c.update_metadata_configuration(
                vectorBucketName=idx.bucket,
                indexName=idx.index,
                add={"textSearchConfigurations": [{"metadataKey": "from"}]},
            )
        else:
            print(f"M9: the index has the field already ({status}); waiting for its backfill")
        try:
            waited = idx.wait_active(since, timeout_s=INDEX_WAIT_S)
        except chain.Deadline:  # still backfilling: chain.waiting counts it as progress
            ctx.progress.update(f"m9-{stage}", waiting_s=int(chain.now() - since))
            raise
    out: dict[str, Any] = {"field": "from", "building_to_active_s": waited}
    needles = iter_records(lineage.untracked(ctx.store, "corpus"), "needles")
    out.update(m9_searchable(Searcher(ctx), list(needles)))
    return out


def m9_searchable(search: Any, needles: list[dict[str, Any]]) -> dict[str, Any]:
    """Whether the backfilled field answers: a text query on ``from`` for the
    rss feed address must return every needle sent from it. Other results are
    allowed (BM25 ORs the address's words), so they are recorded, not judged."""
    _, addresses = person_needles(needles)
    feeds = [a for a in addresses if a.startswith("feed:")]
    if not feeds:
        return {"searchable": None}
    expected = {r["key"] for r in needles if r.get("from") == feeds[0]}
    returned = set(search.run("text", feeds[0], top_k=len(expected) + 10, fields=["from"])["keys"])
    return {
        "searchable": expected <= returned,
        "searchable_expected": sorted(expected),
        "searchable_missing": sorted(expected - returned),
        "searchable_other": sorted(returned - expected),
    }


def m9(ctx: Ctx, stage: str) -> None:
    """M9 on its own: the stage 2b bench runs it, but if stage 2 stops at step A
    the plan adds it in a short extra build (`make spike-run STEP=m9
    STAGE=stage2a`). Informational; skipped if already recorded."""
    if stage not in ("stage2a", "stage2b"):
        raise SystemExit("M9 runs at the last stage 2 step run: STAGE=stage2a or stage2b")
    if read(ctx, stage, "m9", None) is not None:
        return
    why = stale(ctx, stage, "m9", None)
    if why and not ctx.cfg.fresh:
        raise Stale(
            f"{stage} m9: nothing was changed. {artifact_key(ctx, stage, 'm9')} is stale: "
            f"{why}. Rebuild it: make spike-run STEP=m9 STAGE={stage} FRESH=1"
        )
    with producing(ctx, stage, "m9", None) as made:
        made.save(m9_backfill(ctx, stage))


# --- cold probes ---


def cold(ctx: Ctx, stage: str) -> None:
    if read(ctx, stage, "cold", None) is not None:
        return
    with producing(ctx, stage, "cold", None) as made:
        made.save(_cold(ctx, stage))


# Time for one probe (embed and query) after its idle, kept in the same build.
COLD_PROBE_S = 120
# A shorter rest of an idle is slept out in the build; a longer one ends the build.
COLD_SLEEP_IN_BUILD_S = 60


def _cold(ctx: Ctx, stage: str) -> dict[str, Any]:
    """Probes so far are kept (unstamped) as they are taken, to resume from.

    Each probe follows `cold_sleep_s` with no query on the index. The idle is
    timed from the index's last activity (`idle_since`, saved): when the step
    first began, then the moment each probe's query returned, so a slow cold
    query doesn't eat into the next idle. In a build, a longer wait ends the
    build at once (chain.IdleWait): the state machine waits it out and starts
    the next build, which probes as soon as it gets here. Nothing touches the
    index in between: earlier steps are finished, and rerunning them only
    reads the store and the index's status. So the measured idle is always at
    least `cold_sleep_s`; each probe records it (`idle_s`)."""
    key = _res(ctx, stage, "cold.json")
    data = ctx.store.get_json(key) if ctx.store.exists(key) else {"probes": []}
    data.pop(lineage.FIELD, None)
    n = ctx.cfg.cold_probes if stage == "stage1" else 2 * ctx.cfg.cold_probes
    search = Searcher(ctx)
    texts = _keyword_texts(ctx)
    chain.require_fits_a_build(COLD_PROBE_S, "a cold probe")
    if len(data["probes"]) < n and data.get("idle_since") is None:
        data["idle_since"] = chain.now()
        ctx.store.put_json(key, data)
    in_build = chain.current() is not None
    while len(data["probes"]) < n:
        idle_since = data["idle_since"]
        wait = max(0.0, idle_since + ctx.cfg.cold_sleep_s - chain.now())
        if in_build and (wait > COLD_SLEEP_IN_BUILD_S or not chain.fits(wait + COLD_PROBE_S)):
            idle = int(chain.now() - idle_since)
            ctx.progress.update(f"cold-{stage}", done=len(data["probes"]), total=n, idle_s=idle)
            raise chain.IdleWait(
                wait,
                f"cold probe {len(data['probes']) + 1}/{n} needs {wait:.0f} s more idle "
                f"({idle} of {ctx.cfg.cold_sleep_s} s so far)",
            )
        print(f"cold probe {len(data['probes']) + 1}/{n}: idle {wait:.0f}s more first")
        chain.sleep(wait)
        idle = chain.now() - idle_since
        r = search.run(
            "hybrid", texts[len(data["probes"]) % len(texts)], top_k=10, fresh_embed=True
        )
        data["probes"].append(
            {
                "e2e": r["e2e"],
                "s3v": r["s3v"],
                "embed": r["embed"],
                "idle_s": int(idle),
                "at": int(chain.now()),
            }
        )
        data["idle_since"] = chain.now()  # the probe's query was the last activity
        ctx.store.put_json(key, data)
        ctx.progress.update(f"cold-{stage}", done=len(data["probes"]), total=n, idle_s=0)
    data.pop("idle_since", None)
    data["cold_p95_e2e"] = percentile([p["e2e"] for p in data["probes"]], 95)
    return data


# --- model judging ---


def judge(ctx: Ctx, stage: str) -> None:
    prepare(ctx, stage, "judge")
    llm_name = ctx.cfg.llm
    if read(ctx, stage, "topics", llm_name) is not None:
        return
    with producing(ctx, stage, "topics", llm_name) as made:
        made.save(_judged(ctx, stage, llm_name))


def _judged(ctx: Ctx, stage: str, llm_name: str) -> dict[str, Any]:
    topics, n_by_set, missing = topic_sets(ctx, stage, llm_name)
    for tk in missing:
        warn(f"{stage}: topic queries {tk} are missing; the topic marks are not measured")
    search = Searcher(ctx)
    llm = llm_for(ctx, stage)
    per_mode: dict[str, list[float]] = defaultdict(list)
    p5: dict[str, list[float]] = defaultdict(list)
    disagreements = []
    regraded = 0
    for i, t in enumerate(topics):
        # Each topic's grades are saved as it is judged; the next build reuses them.
        chain.check(f"judging topic {i + 1} of {len(topics)}")
        runs = {}
        docs: dict[str, Any] = {}
        for mode in MODES:
            res = search.run(mode, t["query"], top_k=10, metadata=True)
            runs[mode] = res["keys"]
            for x in res["results"]:
                md = x.get("metadata") or {}
                docs[x["key"]] = {"subject": md.get("subject", ""), "body": md.get("body_en", "")}
        bodies = {k: d["body"] for k, d in docs.items()}
        pool = pool_results(runs, bodies)
        # Grades are content-addressed by vector mode, model and query, so they
        # carry over by message only for the same query and model: a stage
        # judged by a different model regrades every pooled result.
        gkey = grades_key(ctx.mode(stage), llm_name, t["query"])
        known = ctx.store.get_json(gkey)["grades"] if ctx.store.exists(gkey) else {}
        regraded += sum(1 for k in pool if k not in known)
        grades, dis = grade_pool(llm, t["query"], pool, docs, seed=ctx.cfg.seed + i, known=known)
        ctx.store.put_json(gkey, {"query": t["query"], "model": llm_name, "grades": grades})
        ctx.progress.update(f"judge-{stage}", done=i + 1, total=len(topics))
        disagreements.append(dis)
        # Scored with identical bodies collapsed, as the pool was graded.
        for mode, v in topic_ndcg(runs, bodies, pool, grades, 10).items():
            per_mode[mode].append(v)
        by_body = {body_identity(k, bodies): grades.get(k, 0.0) for k in pool}
        for mode in MODES:
            p5[mode].append(precision_at_k(ranked_grades(runs[mode], bodies, by_body, 10), 5))
    print(f"judge {stage}: graded {regraded} new pooled results with {llm_name}")
    out = {
        "n": len(topics),
        "n_by_set": n_by_set,
        "missing_inputs": missing,
        "ndcg": {m: mean(v) for m, v in per_mode.items()},
        "p5": {m: mean(v) for m, v in p5.items()},
        "disagree_by_2": mean(disagreements),
    }
    out["hybrid_ndcg"] = out["ndcg"].get("hybrid")
    out["best_single_ndcg"] = best_single_ndcg(out["ndcg"])
    out["ambiguity"] = ambiguity_checks(ctx, stage, llm)
    return out


def topic_sets(
    ctx: Ctx, stage: str, model: str | None
) -> tuple[list[dict[str, Any]], dict[str, int], list[str]]:
    """The topic queries a stage judges, how many came from each set (personal
    from stage 1; Enron from step A at stage 2), and the sets that are absent."""
    topics: list[dict[str, Any]] = []
    n_by_set: dict[str, int] = {}
    names = lineage.TOPICS if stage != "stage1" else lineage.TOPICS[:1]
    for name in names:
        got = items(read(ctx, stage, name, model))
        topics += got
        n_by_set[name.split("-")[0]] = len(got)
    return topics, n_by_set, query_sets(ctx, stage, names, model)


def best_single_ndcg(ndcg: dict[str, float]) -> float | None:
    """The better of text-only's and vector-only's mean nDCG@10, each mean taken
    within its mode; unmeasured (never 0) unless both were measured."""
    single = [ndcg.get("text"), ndcg.get("vector")]
    return None if None in single else max(single)


def ambiguity_cases(runs: dict[str, Any]) -> list[tuple[str, str, str, str]]:
    """(query id, mode, target, that mode's top result) for every mode that
    misses a personal known-item query and returned something."""
    out = []
    for qid, r in runs.items():
        if r["set"] != "jmap":
            continue
        for mode in MODES:
            if r[mode] and not _hit(r[mode], set(r["hits"])):
                out.append((qid, mode, r.get("target") or r["hits"][0], r[mode][0]))
    return out


def adjusted_success(runs: dict[str, Any], equivalent: set[tuple[str, str]]) -> dict[str, Any]:
    """Success@10 per mode with misses judged "just as good" counted as hits:
    per style, and overall as the mean of the styles (as the verdict's figure)."""
    out: dict[str, Any] = {}
    for mode in MODES:
        by_style: dict[str, list[int]] = defaultdict(list)
        for qid, r in runs.items():
            if r["set"] == "jmap":
                ok = _hit(r[mode], set(r["hits"])) or (qid, mode) in equivalent
                by_style[r["style"]].append(int(ok))
        styles = {st: mean(v) for st, v in by_style.items()}
        out[mode] = {"styles": styles, "overall": mean(list(styles.values())) if styles else None}
    return out


def _digest(*parts: str) -> str:
    return hashlib.sha256("\x00".join(parts).encode()).hexdigest()[:16]


def ambiguity_key(stage: str, mode: str, qid: str, query: str, target: str, top: str) -> str:
    """The query and both results name the reply: a reply is never reused for
    another query that has the same id."""
    return f"ambig:{stage}:{mode}:{qid}:{_digest(query, target, top)}"


def ambiguity_checks(ctx: Ctx, stage: str, llm: Llm) -> dict[str, Any]:
    """When a mode misses, the model judges whether that mode's top result
    answers the query just as well as the target (plan, M4 part 1)."""
    queries, runs = complete_runs(ctx, stage)
    qs = {query_id(q): q for q in queries}
    cases = ambiguity_cases(runs)
    if not cases:
        return {"checked": 0, "adjusted": None}
    idx = ctx.index()
    tpl = (PROMPTS / "ambiguity.txt").read_text()
    equivalent: set[tuple[str, str]] = set()
    for n, (qid, mode, target, top) in enumerate(cases):
        if n % 10 == 0:  # each reply is cached; this only shows the build moved on
            ctx.progress.update(f"judge-{stage}-ambiguity", done=n, total=len(cases))
        chain.check(f"ambiguity check {n + 1} of {len(cases)}")
        got = doc_metadata(idx, [target, top])
        t, o = got.get(target, {}), got.get(top, {})
        reply = llm.complete(
            tpl.format(
                query=qs[qid]["query"],
                target_subject=t.get("subject", ""),
                target_body=(t.get("body_en") or "")[:3000],
                other_subject=o.get("subject", ""),
                other_body=(o.get("body_en") or "")[:3000],
            ),
            cache_key=ambiguity_key(stage, mode, qid, qs[qid]["query"], target, top),
        )
        try:
            if parse_json_reply(reply).get("just_as_good"):
                equivalent.add((qid, mode))
        except ValueError:
            continue
    return {
        "checked": len(cases),
        "just_as_good": len(equivalent),
        "adjusted": adjusted_success(runs, equivalent),
    }


# --- report ---


def query_selection(ctx: Ctx, stage: str, model: str) -> dict[str, dict[str, Any]]:
    """Per query set and style: the targets tried, the queries accepted and the
    targets rejected after every attempt, over all of the set's runs."""
    out: dict[str, dict[str, Any]] = {}
    for name in lineage.QUERIES:
        for run in (read(ctx, stage, name, model) or {}).get("selection") or []:
            for style, d in run["styles"].items():
                agg = out.setdefault(name, {}).setdefault(
                    style, {"tried": 0, "accepted": 0, "rejected": 0, "capped": False}
                )
                for k in ("tried", "accepted", "rejected"):
                    agg[k] += d[k]
                agg["capped"] = agg["capped"] or d["capped"]
                agg["attempts"] = d["attempts"]
    for styles in out.values():
        for d in styles.values():
            d["rate"] = d["accepted"] / d["tried"] if d["tried"] else None
    return out


# Chunked-vector figures the report's chunk section shows (report._chunk_lines).
CHUNK_M1_KEYS = ("collapse", "collapse_topk100", "collapse_topk1000", "topk1000_messages_p50")
CHUNK_M8_KEYS = (
    "chunks_per_message",
    "tokens_per_message",
    "vectors_per_message",
    "vectors_500k",
    "vectors_loaded",
    "embed_vectors",
    "embed_shortened",
)


def summary(ctx: Ctx, stage: str) -> dict[str, Any]:
    llm = stage_model(ctx, stage)
    checks: list[str] = []
    # With no model recorded for the stage, none of its model work can be its.
    want = llm or "the stage's model (none recorded)"

    def result(name: str) -> dict[str, Any] | None:
        """A result, used only if it is valid (for the stage's model, if it is
        model work) and its inputs are as they were."""
        why = stale(ctx, stage, name, want)
        if why:
            command = _rebuild(ctx, stage, name, llm)
            checks.append(f"{name} is stale and was ignored: {why}. Rebuild it: {command}")
        return read(ctx, stage, name, want)

    m1, m2, m3 = result("m1"), result("m2"), result("m3")
    m4, m5, topics = result("m4"), result("m5"), result("topics")
    m7, m8, cold_r = result("m7"), result("m8"), result("cold")
    m6 = result("m6")
    review = applicable_review(ctx, stage, want, topics, checks)
    optional = {}
    # Each made by its own step only.
    for name in (
        "merge",
        "deep",
        "judge-top",
        "judge-top-check",
        "rerank",
        "grade-top",
        "grade-top-check",
        "filtered",  # stage 2 only: stage 1 has no such artifact
        "filtered-rerank",
    ):
        why = stale(ctx, stage, name, want)
        if why:
            remake = lineage.step_command(stage, name, llm or ctx.cfg.llm, ctx.mode(stage))
            checks.append(f"{name} is stale and was ignored: {why}. Remake it: {remake}")
        optional[name] = read(ctx, stage, name, want)
    s: dict[str, Any] = {
        "stage": stage,
        "vectors": ctx.mode(stage),
        "index": ctx.cfg.index,
        "scheme": ctx.cfg.chunking.scheme,
        "llm": {"name": llm, "profile": LLM_PRESETS[llm].profile_id} if llm else None,
        "models": model_summary(ctx, stage),
        "notes": [],
        "warnings": checks,
    }
    selection = query_selection(ctx, stage, want)
    if selection:
        s["selection"] = selection
    by_stage = [("stage1", s["models"].get("stage1 model work"))]
    if stage not in ("stage1", "stage2a"):
        by_stage.append(("stage2a", _stamp(ctx, ctx.mode(stage), "stage2a")))
    if stage != "stage1":
        by_stage.append((stage, llm))
    if len({m for _, m in by_stage if m}) > 1:
        s["model_note"] = "Stages used different models: " + ", ".join(
            f"{st} {m}" for st, m in by_stage if m
        )
        s["notes"].append(
            s["model_note"] + ". Query sets are reused as made; topic grades come from "
            "the model that judged each stage."
        )
    if m1:
        cold_p95 = (cold_r or {}).get("cold_p95_e2e")
        s["m1"] = {
            "warm_p50_s3v": m1.get("warm_p50_s3v"),
            "warm_p95_e2e": m1.get("warm_p95_e2e"),
            "topk1000_p95": m1.get("topk1000_p95"),
            "cold_p95_e2e": cold_p95,
            "cold_over_3s": cold_over(cold_r),
            "shapes": {
                k: {"s3v_p50": v.get("s3v_p50"), "e2e_p95": v.get("e2e_p95")}
                for k, v in m1["shapes"].items()
            },
            "vector_dependent": dict(m1.get("vector_dependent") or {}, cold_p95_e2e=cold_p95),
            "measurements": m1_measurements(m1, cold_p95),
        }
        # Chunks collapsed to messages: re-query and short rates, each size apart.
        for k in CHUNK_M1_KEYS:
            if m1.get(k) is not None:
                s["m1"][k] = m1[k]
    if m2:
        s["m2"] = {
            k: m2.get(k)
            for k in (
                "precision",
                "selective_recall",
                "restrictive_recall",
                "text_filter_recall",
                "limits_ok",
            )
        }
        s["m2"]["person_ok"] = (m2.get("person_across_types") or {}).get("pass")
    if m3:
        s["m3"] = m3["classes"]
        if m3.get("rare_words"):
            s["m3_rare"] = {"original": m3["original_sampler"], **m3["rare_words"]}
    if m4:
        s["m4"] = {"styles": m4["styles"], "overall": m4["overall"], "strict": m4.get("strict")}
        by_mode = m4.get("styles_by_mode")
        if by_mode is None and "styles_hybrid" in m4 and "styles_fusion" in m4:
            by_mode = {"hybrid": m4["styles_hybrid"], "fusion": m4["styles_fusion"]}
        if by_mode is not None:  # absent from older results: overall then unmeasured
            s["m4"]["styles_by_mode"] = by_mode
        if m4.get("fusion_used"):
            p95 = m4.get("fusion_e2e_p95")
            s["notes"].append(
                "Own fusion (text-only and hybrid in parallel, merged in our code) stands in "
                f"for hybrid on: {', '.join(m4['fusion_used'])}; its warm p95 end to end is "
                + ("not measured" if p95 is None else f"{p95:.2f} s")
                + (
                    f" against hybrid's {m4['hybrid_e2e_p95']:.2f} s."
                    if m4.get("hybrid_e2e_p95") is not None
                    else "."
                )
            )
        for k in m4.get("missing_inputs") or []:
            s["warnings"].append(f"Known-item queries {k} were missing when M4 ran.")
        if stage != "stage1":
            # Every Enron step needs this mark: never drop it, report it unmeasured.
            s["m4"]["enron_overall"] = m4.get("enron_overall")
            if m4.get("enron_hybrid") is not None:
                s["m4"]["enron_hybrid"] = m4["enron_hybrid"]
            if s["m4"]["enron_overall"] is None:
                s["warnings"].append(
                    "M4 Enron known-item overall is not measured: no Enron known-item queries "
                    f"were scored. Generate them (`gen-queries` for {stage}), delete this "
                    "stage's m4.json and m4-runs.json, and rerun bench and report."
                )
        if topics and (topics.get("ambiguity") or {}).get("adjusted"):
            s["m4"]["ambiguity"] = topics["ambiguity"]["adjusted"]
        if topics:
            s["m4"]["topics"] = {
                "hybrid_ndcg": topics["hybrid_ndcg"],
                "best_single_ndcg": topics["best_single_ndcg"],
                "indicative_only": bool((review or {}).get("indicative_only")),
            }
            if topics.get("missing_inputs"):  # their sample sizes keep the marks unmeasured
                for k in topics["missing_inputs"]:
                    s["warnings"].append(
                        f"Topic queries {k} were missing when judge ran, so the topic marks "
                        "are not measured: generate them, delete this stage's topics.json "
                        "and rerun judge and report."
                    )
        else:
            s["warnings"].append(
                "Topics were not judged for this stage, so the topic marks are not measured."
            )
    for name, found in optional.items():
        if found:
            s[name] = {k: v for k, v in found.items() if k != lineage.FIELD}
    if m5:
        s["m5"] = {k: m5.get(k) for k in ("pass", "coverage", "ms_p95")}
    if m6:  # informational: the vectors and calls a label change took
        s["m6"] = {
            k: {f: v.get(f) for f in ("messages", "vectors", "get_calls", "put_calls")}
            for k, v in m6.items()
            if k.startswith("thread_") and isinstance(v, dict)
        }
    if m7:
        s["m7"] = {"pass": m7["pass"], "records": m7.get("records"), "vectors": m7.get("vectors")}
    if m8:
        s["m8"] = {
            k: m8.get(k)
            for k in (
                "load_hours_500k",
                "load_usd_500k",
                "planning",
                "planning_step_tokens",
                *CHUNK_M8_KEYS,
            )
        }
    s["n"] = samples(m1, cold_r, m2, m3, m4, topics, m5, m7, m8)
    if s.get("grade-top") and (why := agreed_gap(s)):
        s["warnings"].append(f"The verdict uses M4's original strict rule: {why}.")
    elif s.get("grade-top") and stage != "stage1" and (why := enron_gap(s)):
        s["warnings"].append(f"The Enron mark uses M4's original strict rule: {why}.")
    if review is None:
        s["notes"].append("Optional human review not done; model results are unchecked.")
    for w in s["warnings"]:
        warn(f"{stage}: {w}")
    return s


def samples(m1, cold_r, m2, m3, m4, topics, m5, m7, m8) -> dict[str, int]:
    """Each measurement's sample size, keyed as requirements.Requirement.sample.
    A result that didn't record one (an older checkpoint) leaves it out, so the
    marks it feeds are not measured."""
    n: dict[str, Any] = {}
    for name, shape in ((m1 or {}).get("shapes") or {}).items():
        n[f"m1.shapes.{name}"] = shape.get("n")
    n["m1.topk1000"] = (m1 or {}).get("topk_n")
    n["m1.cold"] = len(cold_r["probes"]) if cold_r and "probes" in cold_r else None
    for path, key in (
        ("precision", "precision_filters"),
        ("selective_recall", "selective_n"),
        ("restrictive_recall", "restrictive_n"),
        ("text_filter_recall", "text_filter_n"),
    ):
        n[f"m2.{path}"] = (m2 or {}).get(key)
    for cls, count in ((m3 or {}).get("counts") or {}).items():
        n[f"m3.{cls}"] = count
    hybrid = (((m4 or {}).get("modes") or {}).get("hybrid") or {}).get("styles") or {}
    for style, d in hybrid.items():
        n[f"m4.styles.{style}"] = d.get("n")
    n["m4.enron_overall"] = (m4 or {}).get("enron_n")
    for name, count in ((topics or {}).get("n_by_set") or {}).items():
        n[f"m4.topics.{name}"] = count
    n["m5"] = (m5 or {}).get("bm25_hits")
    n["m7"] = (m7 or {}).get("records")
    n["m8"] = (m8 or {}).get("loaded")
    return {k: v for k, v in n.items() if v is not None}


def cold_over(cold_r: dict[str, Any] | None, limit: float = 3.0) -> int | None:
    """How many cold probes took over 3 s end to end (red needs two)."""
    if not cold_r:
        return None
    return sum(1 for p in cold_r.get("probes", []) if p["e2e"] > limit)


def report(ctx: Ctx, stage: str) -> str:
    # Rewritten every run, reporting stale or missing work as warnings: it
    # records what it read, but does not refuse it.
    with producing(ctx, stage, "report", stage_model(ctx, stage), strict=False) as made:
        return _report(ctx, stage, made)


def _report(ctx: Ctx, stage: str, made: Making) -> str:
    s = summary(ctx, stage)
    stage1 = summary(ctx, "stage1") if stage != "stage1" else None
    # M4's marks use the owner's agreed rule where this stage's top 10s were
    # graded for it, else the original strict one. The report gives both verdicts.
    # The agreed rule judges the setup the owner chose if it was graded in every
    # style, else the index's own hybrid, whose verdict is always given too.
    system = judged_system(s)
    agreed, chosen = system is not None, system == "chosen"
    judged = chosen_marks(s) if chosen else agreed_marks(s) if agreed else s
    hybrid = None
    if stage == "stage1":
        v = stage1_verdict(judged)
        original = stage1_verdict(s) if agreed else v
        if chosen:
            hybrid = stage1_verdict(agreed_marks(s))
    else:
        # Stage 1's figures count by the same rule as this stage's, or not at all.
        base = stage1
        if stage1 and agreed_gap(stage1) is None:
            if agreed:
                base = agreed_marks(stage1)
            else:
                s["notes"].append(
                    "Stage 1's M4 figures are taken by the original strict rule here, because "
                    f"{stage}'s top 10s were not graded for the agreed one."
                )
        if chosen:
            hybrid = final_verdict(agreed_marks(s, enron=True), stage1=base)
            if stage1 and judged_system(stage1) == "chosen":
                base = chosen_marks(stage1)
            else:
                s["notes"].append(
                    "Stage 1's M4 figures are for the index's own hybrid here, because its top "
                    "10s were not graded for the chosen setup."
                )
        v = final_verdict(judged, stage1=base)
        original = final_verdict(s, stage1=stage1) if agreed else v
        if stage in ("stage2a", "confirm-a") and stage1:
            s["notes"].append(
                "Step A decision: "
                + stage2a_decision(base, judged, synthetic=ctx.mode(stage) == "synthetic")
            )
        if stage.startswith("confirm"):
            s["notes"].append(
                "Real-embedding confirmation in a fresh index: this verdict replaces the "
                "synthetic step's pending one."
            )
    md = render_report(stage, s, v, original if agreed else None, hybrid)
    ctx.store.put_bytes(_res(ctx, stage, "report.md"), md.encode())
    made.save(
        {
            "summary": s,
            "verdict": v.colour,
            "reasons": v.reasons,
            "m4_rule": "agreed" if agreed else "strict",
            "strict_verdict": original.colour,
            "m4_system": "chosen" if chosen else "hybrid",
            **({"hybrid_verdict": hybrid.colour} if hybrid else {}),
            **(
                {"m4_enron": judged["m4"].get("enron_judged", "strict")}
                if judged.get("m4") and stage != "stage1"
                else {}
            ),
        }
    )
    m4 = read(ctx, stage, "m4", stage_model(ctx, stage))
    if m4:
        lines = ["mode,style,success10,n"]
        for mode, d in m4["modes"].items():
            lines += [f"{mode},{st},{x['success10']:.4f},{x['n']}" for st, x in d["styles"].items()]
        ctx.store.put_bytes(_res(ctx, stage, "m4-styles.csv"), ("\n".join(lines) + "\n").encode())
    print(md)
    where = _res(ctx, stage, "")
    if hybrid:
        print(f"The index's own hybrid under the agreed rule: {hybrid.colour.upper()}")
    if agreed:
        print(f"Under M4's original strict rule: {original.colour.upper()}")
    print(f"VERDICT {stage}: {v.colour.upper()}  (s3://{ctx.cfg.bucket}/{where})")
    return v.colour


def applicable_review(
    ctx: Ctx,
    stage: str,
    llm: str,
    topics: dict[str, Any] | None,
    checks: list[str],
) -> dict[str, Any] | None:
    """The human review that applies to the stage's judged topics, if any: the
    stage's own, else stage 1's (the optional checks run once, on stage 1's
    queries and grades). A review applies only if it checked the model that
    judged these topics, and every set it checked (queries, topics, the grade
    cache) is one these topics used, unchanged."""
    review_stage = stage
    found = read_raw(ctx, stage, "review")
    if found is None and stage != "stage1":
        review_stage = "stage1"
        found = read_raw(ctx, "stage1", "review")
    if found is None or topics is None:
        return None
    why = lineage.check(found, llm, topics[lineage.FIELD]["inputs"])
    if why:
        checks.append(
            f"The human review of {review_stage} doesn't apply to {stage}'s judged topics and "
            f"was ignored: {why}. Rerun it (make spike-review STAGE={stage}) to use one."
        )
        return None
    return found


def read_raw(ctx: Ctx, stage: str, name: str) -> dict[str, Any] | None:
    """An artifact as stored, unchecked: only for checking against another artifact."""
    key = artifact_key(ctx, stage, name)
    return ctx.store.get_json(key) if key and ctx.store.exists(key) else None


def review(ctx: Ctx, stage: str = "stage1") -> None:
    """Optional human checks, in the terminal (plan, M4 part 3)."""
    rng = random.Random(ctx.cfg.seed + 9)
    # The work of the model that judged this stage, and only if it is valid.
    llm = stage_model(ctx, stage) or ctx.cfg.llm
    check_before(ctx, stage, "review", llm)
    with producing(ctx, stage, "review", llm) as made:
        out = _reviewed(ctx, stage, llm, rng)
        # Stamped with what it checked: summary() uses it only for that model and those sets.
        made.save(out)
    print(json.dumps(out, indent=1))


def _reviewed(ctx: Ctx, stage: str, llm: str, rng: random.Random) -> dict[str, Any]:
    from .metrics import exact_agreement, weighted_kappa

    qs = known_items(ctx, stage, llm)
    by_style = defaultdict(list)
    for q in qs:
        by_style[q["style"]].append(q)
    plausible = total = 0
    print("Realism: is this how you'd search? y = plausible, n = not how I'd search")
    for style, items in by_style.items():
        for q in rng.sample(items, k=min(5, len(items))):
            ans = input(f"[{style}] {q['query']}  {q.get('filters') or ''} > ").strip().lower()
            total += 1
            plausible += ans.startswith("y")
    grades = []
    for t in topic_sets(ctx, stage, llm)[0]:
        key = grades_key(ctx.mode(stage), llm, t["query"])
        if ctx.store.exists(key):
            g = ctx.store.get_json(key)
            grades += [(g["query"], k, v) for k, v in g["grades"].items()]
    sample = rng.sample(grades, k=min(30, len(grades)))
    idx = ctx.index()
    human, model = [], []
    print("\nJudge check: 0 unrelated, 1 related, 2 what you wanted")
    for i, (topic, key, g) in enumerate(sample, 1):
        md = doc_metadata(idx, [key]).get(key, {})
        text = f"Subject: {md.get('subject', '')}\n{(md.get('body_en') or '')[:600]}"
        show_email(i, len(sample), topic, text)
        ans = input("grade > ").strip()
        if ans in ("0", "1", "2"):
            human.append(int(ans))
            model.append(round(g))
    kappa = weighted_kappa(human, model) if human else None
    agree = exact_agreement(human, model) if human else None
    return {
        "realism_plausible": plausible / total if total else None,
        "judge_kappa": kappa,
        "judge_exact": agree,
        "indicative_only": bool(human) and ((kappa or 0) < 0.4 or (agree or 0) < 0.6),
    }
