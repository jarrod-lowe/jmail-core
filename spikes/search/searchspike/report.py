"""The decision rule (SEARCH-SPIKE.md section 6) and the stage report.

A summary is a plain dict of figures (see tests/test_report.py for its
shape). Every pass mark becomes a Check with a band: green, amber or red (or
None when it wasn't measured). Any red band makes the verdict red; all green
makes it green; anything else is amber, "not green, not red", with the
follow-up for each amber reason. Verdicts use fixed pass marks only (no
external baseline).

A mark is measured only if every measurement it needs is there in full
(requirements.py): one missing, empty, under its sample size or None makes
it "not measured", with a follow-up naming what's missing. Only a mark whose
red can't be undone by the missing part (RED_ON_PARTIAL) still goes red.

"pending" means the verdict must wait for the real-embedding confirmation: a
synthetic-vector step would change a ranking result, or its vector or hybrid
latency is within 20% of a threshold. Only real-mode measurements set quality
verdicts. Values are taken after any mitigation in our code (codes field,
phrase post-filter, own fusion), so "with no fix in our code" is already
accounted for.
"""

from __future__ import annotations

import copy
from collections.abc import Callable
from dataclasses import dataclass, field
from typing import Any

from .config import EMBED_QUOTA_TPM, LOADING_MARKS, TITAN_PRICE_PER_M
from .metrics import wilson_ci
from .requirements import get_path, missing_measurements

M3_MARKS = {
    "rare_word": 0.90,
    "phrase": 0.80,
    "codes": 0.85,
    "email": 0.85,
    "stemming": 0.90,
    "non_english": 0.70,
}
M3_RARE_RED = 0.75
# When the owner changed how M3's rare words are chosen (SEARCH-SPIKE.md, M3).
RARE_CHANGED_ON = "2026-12-24"
M4_MARKS = {
    "keyword": 0.90,
    "codes": 0.85,
    "filters": 0.90,
    "sender": 0.85,
    "paraphrase": 0.70,
    "meaning": 0.70,
}
KEYWORD_LIKE = ["keyword", "codes", "filters", "sender"]
SEMANTIC_STYLES = ("paraphrase", "meaning")
# M4's rule for what counts, as the owner changed it (SEARCH-SPIKE.md, "Pass marks").
AGREED_ON = "2026-12-24"
OVERALL_GREEN, OVERALL_RED = 0.80, 0.65
TEXT_FILTER_GREEN, TEXT_FILTER_RED = 0.95, 0.85
TOPIC_NDCG, TOPIC_RELATIVE = 0.6, 0.05

WARM_P50 = 0.4
WARM_GREEN, WARM_RED = 1.2, 2.0
COLD_GREEN, COLD_RED = 2.0, 3.0
TOPK_GREEN, TOPK_LIMIT = 1.5, 3.0
LATENCY_THRESHOLDS = {
    "warm_p50_s3v": (WARM_P50,),
    "warm_p95_e2e": (WARM_GREEN, WARM_RED),
    "cold_p95_e2e": (COLD_GREEN, COLD_RED),
    "topk1000_p95": (TOPK_GREEN, TOPK_LIMIT),
}
# The filtered test's own marks (filtered.py; SEARCH-SPIKE.md, "Filtered search in date
# windows"), fixed on 2026-12-25, before it had run. No verdict reads them. Each must hold
# in every one of these sizes (vectors matched); a larger one is shown only.
FILTERED_MARKS = {
    "bands": (100, 300, 1000),
    "recall10": 0.95,  # windowed against exact, at least
    # Queries whose right email exact search has in its reranked top 10 and the windows
    # don't, at most. With 100 queries that is two, and rules out a loss over about 7 points.
    "lost": 0.02,
    "p95": WARM_GREEN,  # embedding and every search query, timed in-Region, at most
    "min_n": 80,  # queries a size needs, else it is not measured
}
NEAR = 0.20  # vector latency within 20% of a threshold needs real embeddings
EPS = 1e-9

# Amber reasons and their follow-ups (plan, "Final rule").
FOLLOWUPS = {
    "narrow": (
        "Narrow class: design (but don't build) E for that query class only, for example "
        "a small per-account index file of extracted codes and phrases, queried only when "
        "the query contains quotes or a code."
    ),
    "broad": (
        "Broad shortfall: design own fusion (text-only and hybrid in parallel, merged in our "
        "code) and re-run the known-item set in the first working slice (0.1); still under "
        "the mark there counts as red for full text."
    ),
    "topics": (
        "Topics: have the owner judge a sample of topic results in the first slice; if hybrid "
        "still trails the best single mode by more than 5%, design own fusion for topic-like "
        "queries."
    ),
    "latency": (
        "Latency headroom: record as a risk and re-measure search end to end in the first "
        "slice; over 2 s warm there counts as red for latency."
    ),
    "topk_limit": (
        "Top-K 1,000 is over 3 s: date sort and post-filters work on the top 100 only, "
        "written into the design as a limit."
    ),
    "loading": (
        "Loading headroom: design the Gmail import's loading as a resumable, rate-limited job "
        "with its own budget, and re-measure loading throughput in the first slice."
    ),
    "text_filter": (
        "Text plus filter recall: record the missed cases; over-fetch filtered text queries "
        "(a larger top-K, then trim) and re-measure in the first slice; still under 95% there "
        "means designing E for filtered text queries."
    ),
    "highlight": (
        "Highlighting: record which cases failed, and make improving the highlighter (or "
        "storing pre-computed snippets) a task in the first slice, re-measured there."
    ),
    "limits": (
        "Limits or person filter: cap filters at 100 constraints in our code, and split a "
        "larger or cross-type person filter into parallel queries merged in our code; time "
        "it in the first slice."
    ),
    "unmeasured": "Re-measure the marks that weren't measured before relying on the verdict.",
}
# Amber reasons that don't depend on index size: decided at step A (plan, step A).
SIZE_INDEPENDENT = {"highlight", "limits"}
# Marks whose red, once seen, more measurement can't undo: a maximum over
# shapes only rises, two cold probes over 3 s stay over, and a wrong result,
# a missed filter result or an undeleted record is red however many others
# pass. Any other incomplete mark is "not measured", never red or green.
RED_ON_PARTIAL = {
    "m1.warm_p95_e2e",
    "m1.cold_p95_e2e",
    "m2.precision",
    "m2.selective_recall",
    "m2.restrictive_recall",
    "m7.pass",
}


@dataclass
class Check:
    label: str
    mark: str
    value: str
    band: str | None  # green, amber, red, or None when not measured
    reason: str = ""  # amber reason (a FOLLOWUPS key)
    vectors: str = ""  # vector mode, index and stage of the measurement
    path: str = ""  # summary path of the value shown
    key: str = ""  # the mark's identity (requirements.Requirement.marks)
    missing: list[str] = field(default_factory=list)  # unmet requirements

    @property
    def met(self) -> bool | None:
        return None if self.band is None else self.band == "green"


@dataclass
class Verdict:
    colour: str
    reasons: list[str] = field(default_factory=list)
    followups: list[str] = field(default_factory=list)
    checks: list[Check] = field(default_factory=list)


_get = get_path


def _pct(x: Any) -> str:
    return "not measured" if x is None else f"{x * 100:.1f}%"


def _secs(x: Any) -> str:
    return "not measured" if x is None else f"{x:.2f} s"


def _num(x: Any) -> str:
    return "not measured" if x is None else f"{x:.3f}"


def _flag(x: Any) -> str:
    return "not measured" if x is None else ("pass" if x else "fail")


def _hours(x: Any) -> str:
    return "not measured" if x is None else f"{x:.1f} h"


def _usd(x: Any) -> str:
    return "not measured" if x is None else f"${x:.2f}"


def _provenance(s: dict[str, Any]) -> str:
    return f"{s.get('vectors', 'real')}, {s.get('index', 'spike-main')}, {s.get('stage', '?')}"


def _checks(s: dict[str, Any], final: bool) -> list[Check]:
    """Every pass mark the rule judges at this point, with its band."""
    c: list[Check] = []
    default_src = _provenance(s)
    sources: dict[str, str] = s.get("provenance", {})
    gaps = missing_measurements(s, final, s.get("vectors", "real"))

    def add(label, path, mark, fmt, band_of: Callable[[Any], tuple[str, str]], key=None):
        key = key or path
        v = _get(s, path)
        band, reason = (None, "unmeasured") if v is None else band_of(v)
        missing = gaps.get(key, [])
        if missing and not (band == "red" and key in RED_ON_PARTIAL):
            band, reason = None, "unmeasured"
        src = next((sources[p] for p in sources if path == p or path.startswith(p + ".")), None)
        shown = fmt(v) + (" (incomplete)" if missing and v is not None else "")
        c.append(Check(label, mark, shown, band, reason, src or default_src, path, key, missing))

    def bands(green_ok, red_if=None, reason=""):
        def fn(v):
            if green_ok(v):
                return "green", ""
            if red_if is not None and red_if(v):
                return "red", reason
            return "amber", reason

        return fn

    # M1
    m1 = s.get("m1") or {}
    add(
        "M1 warm p50, S3 Vectors call",
        "m1.warm_p50_s3v",
        "≤ 0.4 s",
        _secs,
        bands(lambda v: v <= WARM_P50 + EPS, reason="latency"),
    )
    add(
        "M1 warm p95, end to end",
        "m1.warm_p95_e2e",
        "≤ 1.2 s",
        _secs,
        bands(lambda v: v <= WARM_GREEN + EPS, lambda v: v > WARM_RED + EPS, "latency"),
    )
    over = m1.get("cold_over_3s") or 0
    add(
        "M1 cold p95, end to end",
        "m1.cold_p95_e2e",
        "≤ 2 s (red: two probes > 3 s)",
        _secs,
        bands(lambda v: v <= COLD_GREEN + EPS, lambda v: over >= 2, "latency"),
    )
    add(
        "M1 top-K 1,000 warm p95",
        "m1.topk1000_p95",
        "≤ 1.5 s",
        _secs,
        bands(
            lambda v: v <= TOPK_GREEN + EPS,
            reason="latency" if (m1.get("topk1000_p95") or 0) <= TOPK_LIMIT else "topk_limit",
        ),
    )
    # M2
    add("M2 precision", "m2.precision", "100%", _pct, bands(lambda v: v >= 1 - EPS, lambda v: True))
    add(
        "M2 selective recall",
        "m2.selective_recall",
        "100%",
        _pct,
        bands(lambda v: v >= 1 - EPS, lambda v: True),
    )
    if final:
        add(
            "M2 restrictive recall",
            "m2.restrictive_recall",
            "100%",
            _pct,
            bands(lambda v: v >= 1 - EPS, lambda v: True),
        )
    add(
        "M2 text plus filter recall",
        "m2.text_filter_recall",
        "≥ 95% (red < 85%)",
        _pct,
        bands(
            lambda v: v >= TEXT_FILTER_GREEN - EPS,
            lambda v: v < TEXT_FILTER_RED - EPS,
            "text_filter",
        ),
    )
    add(
        "M2 limits (100 work, 101 rejected, 40-address person)",
        "m2.limits_ok",
        "pass",
        _flag,
        bands(lambda v: v is True, reason="limits"),
    )
    add(
        "M2 person across address types",
        "m2.person_ok",
        "pass",
        _flag,
        bands(lambda v: v is True, reason="limits"),
    )
    # M3
    for name, mark in M3_MARKS.items():
        if name == "rare_word":
            fn = bands(lambda v, m=mark: v >= m - EPS, lambda v: v < M3_RARE_RED - EPS, "broad")
            mark_text = "≥ 90% (red < 75%)"
        else:
            fn = bands(lambda v, m=mark: v >= m - EPS, reason="narrow")
            mark_text = f"≥ {mark * 100:.0f}%"
        add(f"M3 {name.replace('_', ' ')}", f"m3.{name}", mark_text, _pct, fn)
    # M4 known-item
    rule = ", agreed rule" if _get(s, "m4.rule") == "agreed" else ""
    system = "chosen setup" if _get(s, "m4.system") == "chosen" else "hybrid"
    for name, mark in M4_MARKS.items():
        if name in SEMANTIC_STYLES:
            fn = bands(lambda v, m=mark: v >= m - EPS, lambda v: True)
            mark_text = f"≥ {mark * 100:.0f}% (red below)"
        else:
            fn = bands(
                lambda v, m=mark: v >= m - EPS, reason="narrow" if name == "codes" else "broad"
            )
            mark_text = f"≥ {mark * 100:.0f}%"
        add(f"M4 {name} ({system} success@10{rule})", f"m4.styles.{name}", mark_text, _pct, fn)
    overall_bands = bands(
        lambda v: v >= OVERALL_GREEN - EPS, lambda v: v < OVERALL_RED - EPS, "broad"
    )
    of = f" ({system})" if system != "hybrid" else ""
    add(f"M4 overall success@10{rule}{of}", "m4.overall", "≥ 80% (red < 65%)", _pct, overall_bands)
    if final:  # every Enron step has Enron queries; unmeasured if they're missing
        judged = {
            "chosen": " (chosen setup success@10, agreed rule)",
            "hybrid": " (hybrid success@10, agreed rule)",
        }
        add(
            "M4 Enron known-item overall" + judged.get(_get(s, "m4.enron_judged"), ""),
            "m4.enron_overall",
            "≥ 80% (red < 65%)",
            _pct,
            overall_bands,
        )
    topics = _get(s, "m4.topics")
    if not (topics and (topics.get("indicative_only") or topics.get("cut"))):
        add(
            "M4 topics hybrid nDCG@10, mean",
            "m4.topics.hybrid_ndcg",
            "≥ 0.6",
            _num,
            bands(lambda v: v >= TOPIC_NDCG - EPS, reason="topics"),
        )
        best = _get(s, "m4.topics.best_single_ndcg")
        add(
            "M4 topics nDCG@10 vs best single mode",
            "m4.topics.hybrid_ndcg",
            f"within 5% of {_num(best)}",
            _num,
            bands(
                lambda v: best is not None and v >= (1 - TOPIC_RELATIVE) * best - EPS,
                reason="topics",
            ),
            key="m4.topics.relative",
        )
    # M5, M7
    add(
        "M5 pass",
        "m5.pass",
        "coverage ≥ 95%, ≤ 5 ms",
        _flag,
        bands(lambda v: v is True, reason="highlight"),
    )
    add("M7 pass", "m7.pass", "100%, at once", _flag, bands(lambda v: v is True, lambda v: True))
    # M8 loading (final only; stage 1 records it)
    if final:
        lm = LOADING_MARKS
        add(
            "M8 loading 500k, hours",
            "m8.load_hours_500k",
            f"≤ {lm['green_hours']:g} h",
            _hours,
            bands(
                lambda v: v <= lm["green_hours"] + EPS,
                lambda v: v > lm["red_hours"] + EPS,
                "loading",
            ),
        )
        add(
            "M8 loading 500k, cost",
            "m8.load_usd_500k",
            f"≤ ${lm['green_usd']:g}",
            _usd,
            bands(
                lambda v: v <= lm["green_usd"] + EPS, lambda v: v > lm["red_usd"] + EPS, "loading"
            ),
        )
    return c


def _followups(checks: list[Check]) -> list[str]:
    reasons: list[str] = []
    for c in checks:
        if c.band != "green" and c.reason and c.reason not in reasons:
            reasons.append(c.reason)
            if c.reason == "topk_limit" and "latency" not in reasons:
                reasons.append("latency")
    order = list(FOLLOWUPS)
    out = []
    for r in sorted(reasons, key=order.index):
        out.append(_unmeasured_followup(checks) if r == "unmeasured" else FOLLOWUPS[r])
    return out


def _unmeasured(c: Check) -> str:
    return f"{c.label} ({'; '.join(c.missing) or 'not measured'})"


def _unmeasured_followup(checks: list[Check]) -> str:
    """The re-measure follow-up, naming each missing piece."""
    gaps = [_unmeasured(c) for c in checks if c.band is None or c.missing]
    return FOLLOWUPS["unmeasured"].rstrip(".") + ": " + "; ".join(gaps) + "."


def _describe(c: Check) -> str:
    return f"{c.label}: {c.value} (mark {c.mark})"


def _verdict(s: dict[str, Any], final: bool) -> Verdict:
    checks = _checks(s, final)
    red = [_describe(c) for c in checks if c.band == "red"]
    if red:
        return Verdict("red", red, [], checks)
    missed = [_describe(c) for c in checks if c.band != "green"]
    if not missed:
        return Verdict("green", [], [], checks)
    return Verdict("amber", missed, _followups(checks), checks)


# --- the agreed rule (gradetop.py) ---


def agreed_gap(s: dict[str, Any]) -> str | None:
    """Why M4's marks can't use the stage's graded top 10s; None if they can.
    They must cover every personal query M4 scored, and agree with it on the
    strict hits. (A stale result never reaches the summary.)"""
    graded = s.get("grade-top")
    if not graded:
        return "the top 10s have not been graded"
    hybrid = _get(s, "m4.styles_by_mode.hybrid")
    if not hybrid:
        return "M4's own figures for hybrid are missing"
    if set(graded["styles"]) != set(hybrid):
        return "grade-top and M4 don't cover the same styles"
    for name, d in graded["styles"].items():
        x = d["systems"]["hybrid"]
        same_n = d["n"] == (s.get("n") or {}).get(f"m4.styles.{name}")
        if not same_n or abs(x["strict"] - hybrid[name]) > EPS:
            return f"grade-top and M4 don't agree on the {name} queries"
    return None


def enron_gap(s: dict[str, Any]) -> str | None:
    """Why the Enron mark can't judge the chosen setup under the agreed rule;
    None if it can. The graded top 10s must hold the chosen setup for every
    Enron query M4 scored, and agree with M4 on hybrid's strict hits."""
    graded = s.get("grade-top")
    if not graded:
        return "the top 10s have not been graded"
    e = graded.get("enron")
    if not e:
        return "grade-top covered no Enron queries"
    if "chosen" not in e["systems"]:
        return "the chosen setup wasn't graded for the Enron queries"
    strict = _get(s, "m4.enron_hybrid")
    same_n = e["n"] == (s.get("n") or {}).get("m4.enron_overall")
    if strict is None or not same_n or abs(e["systems"]["hybrid"]["strict"] - strict) > EPS:
        return "grade-top and M4 don't agree on the Enron queries"
    return None


def agreed_marks(s: dict[str, Any], enron: bool = False) -> dict[str, Any]:
    """The summary with M4's personal figures by the agreed rule: hybrid's rate
    with every set-aside or ungraded query counted as a fail. Own fusion may
    still stand in, by its strict figure, as nothing graded its lists.
    `enron`: the Enron figure too, where its queries were graded. That is for
    the verdict shown beside the chosen setup's; hybrid's own stays strict there."""
    out = copy.deepcopy(s)
    m4 = out["m4"]
    hybrid = {
        k: d["systems"]["hybrid"]["as_fails"]["low"] for k, d in s["grade-top"]["styles"].items()
    }
    # The strict figures are already the better of hybrid's and own fusion's,
    # and the agreed rule only adds to hybrid's.
    m4["styles"] = {k: max(v, hybrid[k]) for k, v in m4["styles"].items()}
    m4["styles_by_mode"]["hybrid"] = hybrid
    if m4["overall"] is not None:
        m4["overall"] = max(m4["overall"], sum(hybrid.values()) / len(hybrid))
    m4["rule"] = "agreed"
    if enron and enron_gap(s) is None:
        graded = s["grade-top"]["enron"]["systems"]["hybrid"]["as_fails"]["low"]
        m4["enron_overall"] = max(m4["enron_overall"], graded)
        m4["enron_judged"] = "hybrid"
    return out


def chosen_gap(s: dict[str, Any]) -> str | None:
    """Why M4's marks can't judge the chosen setup (rerank.chosen_list); None if
    they can. It must be graded in every style."""
    if why := agreed_gap(s):
        return why
    styles = s["grade-top"]["styles"]
    missing = [k for k in M4_MARKS if _get(styles, f"{k}.systems.chosen") is None]
    return f"the chosen setup wasn't graded for {', '.join(missing)}" if missing else None


def judged_system(s: dict[str, Any]) -> str | None:
    """What M4's marks judge under the agreed rule: the chosen setup, or else the
    index's own hybrid. None: neither can be, so the strict rule stands."""
    if agreed_gap(s) is not None:
        return None
    return "chosen" if chosen_gap(s) is None else "hybrid"


def chosen_marks(s: dict[str, Any]) -> dict[str, Any]:
    """The summary with M4's personal figures those of the chosen setup, by the
    agreed rule: set-aside and ungraded queries are fails. It is judged as it
    is: own fusion never stands in for it. So is the Enron figure, if its
    queries were graded (`enron_gap`); if not, it is left as M4 has it."""
    out = copy.deepcopy(s)
    m4 = out["m4"]
    styles = s["grade-top"]["styles"]
    m4["styles"] = {k: styles[k]["systems"]["chosen"]["as_fails"]["low"] for k in M4_MARKS}
    m4["overall"] = sum(m4["styles"].values()) / len(m4["styles"])
    m4["rule"], m4["system"] = "agreed", "chosen"
    if enron_gap(s) is None:
        m4["enron_overall"] = s["grade-top"]["enron"]["systems"]["chosen"]["as_fails"]["low"]
        m4["enron_judged"] = "chosen"
    return out


def stage1_verdict(s: dict[str, Any]) -> Verdict:
    return _verdict(s, final=False)


# --- synthetic vectors ---


def combine_synthetic(stage1: dict[str, Any], step: dict[str, Any]) -> dict[str, Any]:
    """Quality figures for a synthetic-vector step (plan, section 6).

    Paraphrase, meaning and the topic marks come from stage 1 (real vectors);
    the keyword-like styles from the synthetic step. Each style's mark keeps
    the better of hybrid and own fusion, but overall is never a per-style mix
    (Implementation notes, "Own fusion"): each mode's keyword-like styles join
    that same mode's stage 1 semantic styles, each mode's mean is taken (each
    style weighted equally), and only then the better mean. A summary without
    per-mode scores (an older checkpoint) leaves overall not measured.
    """
    out = copy.deepcopy(step)
    m4 = out.setdefault("m4", {})
    styles = m4.setdefault("styles", {})
    m4["synthetic_recorded"] = {k: styles.get(k) for k in SEMANTIC_STYLES}
    m4["synthetic_recorded"]["topics"] = m4.get("topics")
    src = f"real, {stage1.get('index', 'spike-main')}, stage1"
    prov = out.setdefault("provenance", {})
    # Sample sizes travel with the figures taken from stage 1.
    n = out["n"] = dict(out.get("n") or {})
    s1_n = stage1.get("n") or {}
    for key in (*(f"m4.styles.{k}" for k in SEMANTIC_STYLES), "m4.topics.personal"):
        n.pop(key, None)
        if s1_n.get(key) is not None:
            n[key] = s1_n[key]
    n.pop("m4.topics.enron", None)  # the step's own topics are recorded only
    for k in SEMANTIC_STYLES:
        styles[k] = _get(stage1, f"m4.styles.{k}")
        prov[f"m4.styles.{k}"] = src
    m4["topics"] = copy.deepcopy(_get(stage1, "m4.topics"))
    prov["m4.topics"] = src
    m4["styles_by_mode"], m4["overall"] = _combine_modes(
        m4.get("styles_by_mode"), _get(stage1, "m4.styles_by_mode")
    )
    if m4["overall"] is None:
        out.setdefault("warnings", []).append(
            "M4 overall is not measured: this step or stage 1 has no per-mode style scores "
            "(an older checkpoint), and the per-style best would mix hybrid and own fusion. "
            "Rerun report from this code's m4.json to measure it."
        )
    prov["m4.overall"] = f"{step.get('vectors')} keyword-like styles plus real stage 1 semantic"
    return out


def _combine_modes(
    step: dict[str, dict[str, Any]] | None, stage1: dict[str, dict[str, Any]] | None
) -> tuple[dict[str, dict[str, Any]], float | None]:
    """Each mode's keyword-like styles from the step with its own stage 1
    semantic styles, and the better of the modes' means. A mean is taken
    only over every style: a mode with one missing has no mean, and overall
    is None (unknown) unless every mode has one."""
    combined: dict[str, dict[str, Any]] = {}
    for mode in sorted(set(step or {}) & set(stage1 or {})):
        styles = {k: v for k, v in step[mode].items() if k not in SEMANTIC_STYLES}
        styles.update({k: stage1[mode].get(k) for k in SEMANTIC_STYLES})
        combined[mode] = styles
    means = []
    for styles in combined.values():
        values = [styles.get(k) for k in M4_MARKS]
        if None in values:
            return combined, None
        means.append(sum(values) / len(values))
    return combined, max(means) if means else None


RANK = {"green": 0, "amber": 1, "red": 2, None: 1}
# Ranking marks a synthetic step measures with synthetic vectors in play: the
# keyword-like styles (hybrid), overall (within each mode, their mean with
# that mode's stage 1 semantic styles) and Enron known-item (text-only,
# standing in for hybrid). A failure on any of them needs the real-embedding
# confirmation before it decides. The semantic styles and topic marks are
# taken from real stage 1, so they decide as measured there.
RANKING_PATHS = (*(f"m4.styles.{k}" for k in KEYWORD_LIKE), "m4.overall", "m4.enron_overall")


def latency_measurements(m1: dict[str, Any]) -> list[dict[str, Any]]:
    """Every M1 latency figure, per query shape and statistic.

    Each is {"stat", "shape", "value", "vector_dependent"}: vector_dependent is
    true for shapes that embed the query or rank by vector (vector, hybrid, the
    top-K run and the cold probes). Summaries without per-shape figures fall
    back to the aggregates: an aggregate above its vector-dependent maximum came
    from a text-only shape; one with no vector-dependent figure can't be
    attributed, so it is treated as vector-dependent.
    """
    if m1.get("measurements") is not None:
        return list(m1["measurements"])
    vd = m1.get("vector_dependent") or {}
    out = []
    for stat in LATENCY_THRESHOLDS:
        agg, vec = m1.get(stat), vd.get(stat)
        if vec is not None:
            out.append(
                {"stat": stat, "shape": "vector or hybrid", "value": vec, "vector_dependent": True}
            )
            if agg is not None and agg > vec + EPS:
                out.append(
                    {"stat": stat, "shape": "text only", "value": agg, "vector_dependent": False}
                )
        elif agg is not None:
            out.append(
                {"stat": stat, "shape": "all shapes", "value": agg, "vector_dependent": True}
            )
    return out


def _near(m: dict[str, Any]) -> bool:
    v = m["value"]
    return any(
        (1 - NEAR) * t - EPS <= v <= (1 + NEAR) * t + EPS for t in LATENCY_THRESHOLDS[m["stat"]]
    )


def _latency_red(m: dict[str, Any], m1: dict[str, Any]) -> bool:
    """Whether this one measurement would make its M1 mark red."""
    if m["stat"] == "warm_p95_e2e":
        return m["value"] > WARM_RED + EPS
    if m["stat"] == "cold_p95_e2e":
        return m["value"] > COLD_GREEN + EPS and (m1.get("cold_over_3s") or 0) >= 2
    return False  # warm p50 and top-K 1,000 are never red on their own


def _deferrable(m: dict[str, Any]) -> bool:
    """A synthetic step's measurement that waits for confirmation before deciding."""
    return bool(m["vector_dependent"]) and _near(m)


def _near_threshold(m1: dict[str, Any]) -> list[str]:
    return [
        f"vector or hybrid {m['stat']} ({m['shape']}) {m['value']:.2f} s is within 20% of a "
        "threshold"
        for m in latency_measurements(m1)
        if _deferrable(m)
    ]


def _decisive_latency_reds(m1: dict[str, Any]) -> list[str]:
    """M1 reds from measurements that decide as measured at a synthetic step."""
    return [
        f"M1 {m['stat']} ({m['shape']}): {m['value']:.2f} s"
        for m in latency_measurements(m1)
        if _latency_red(m, m1) and not _deferrable(m)
    ]


def _confirm_followup(stage: str) -> str:
    step = "b" if stage.endswith("b") else "a"
    return (
        f"Synthetic vectors can't set this verdict: run `make spike-confirm STEP={step}` "
        f"(step {step.upper()} embedded for real in a fresh spike-chunks-confirm-{step} index) and "
        "decide on that."
    )


def final_verdict(s: dict[str, Any], stage1: dict[str, Any] | None = None) -> Verdict:
    if "m5" not in s and stage1 is not None and "m5" in stage1:
        s = dict(s, m5=stage1["m5"])  # highlighting is measured in stage 1 only
        s["provenance"] = dict(s.get("provenance", {}), m5=_provenance(stage1))
        n = dict(s.get("n") or {})
        n.pop("m5", None)
        if (stage1.get("n") or {}).get("m5") is not None:
            n["m5"] = stage1["n"]["m5"]
        s["n"] = n
    if s.get("vectors") != "synthetic":
        return _verdict(s, final=True)
    if stage1 is None:
        raise ValueError("a synthetic-vector step needs the stage 1 summary to be judged")
    v = _verdict(combine_synthetic(stage1, s), final=True)
    base = {c.key: c.band for c in stage1_verdict(stage1).checks}
    # An unmeasured mark needs measuring, not confirming: it stays amber.
    worse = [
        _describe(c)
        for c in v.checks
        if c.key in RANKING_PATHS
        and c.band is not None
        and RANK[c.band] > RANK[base.get(c.key, "green")]
    ]
    m1 = s.get("m1") or {}
    near = _near_threshold(m1)
    # A mark defers only if its failing measurement depends on synthetic vectors:
    # ranking marks (measured with them in play) and vector or hybrid latency
    # near a threshold. Every other red, text-only latency included, decides.
    decisive_red = [
        _describe(c)
        for c in v.checks
        if c.band == "red" and c.path not in RANKING_PATHS and not c.path.startswith("m1.")
    ] + _decisive_latency_reds(m1)
    measured = {m["stat"] for m in latency_measurements(m1)}
    decisive_red += [  # a red latency mark with no per-shape figure can't be deferred
        _describe(c)
        for c in v.checks
        if c.band == "red" and c.path.startswith("m1.") and c.path[3:] not in measured
    ]
    if decisive_red:
        return Verdict("red", decisive_red, [], v.checks)
    if worse or near:
        unmeasured = [f for f in v.followups if f.startswith(FOLLOWUPS["unmeasured"].rstrip("."))]
        return Verdict(
            "pending",
            worse + near + [_describe(c) for c in v.checks if c.band is None],
            [_confirm_followup(s.get("stage", "")), *unmeasured],
            v.checks,
        )
    return v


# --- near-miss top-ups ---


def _within(v: float, mark: float, points: float) -> bool:
    return abs(v - mark) <= points + EPS


def topup_styles(styles: dict[str, float]) -> list[str]:
    """M4 styles within 5 points of their mark get 50 more queries before counting."""
    return [n for n, v in styles.items() if n in M4_MARKS and _within(v, M4_MARKS[n], 0.05)]


def topup_m3_classes(classes: dict[str, float]) -> list[str]:
    """M3 classes within 5 points of their pass mark (or rare words of 75%) are doubled."""
    out = []
    for n, v in classes.items():
        if n not in M3_MARKS or v is None:
            continue
        if _within(v, M3_MARKS[n], 0.05) or (n == "rare_word" and _within(v, M3_RARE_RED, 0.05)):
            out.append(n)
    return out


def topup_text_filter(recall: float | None) -> bool:
    """Text plus filter recall within 3 points of 95% or 85% gets 20 more queries."""
    if recall is None:
        return False
    return _within(recall, TEXT_FILTER_GREEN, 0.03) or _within(recall, TEXT_FILTER_RED, 0.03)


# --- stage 2, step A ---


def adverse_trends(s1: dict[str, Any], s2: dict[str, Any], synthetic: bool = False) -> list[str]:
    """The plan's adverse trends from stage 1 to step A (section 6)."""
    t: list[str] = []
    sh1, sh2 = _get(s1, "m1.shapes") or {}, _get(s2, "m1.shapes") or {}
    pairs = [
        (f"shape {k}", sh1[k].get("e2e_p95"), sh2[k].get("e2e_p95"))
        for k in sorted(sh1)
        if k in sh2
    ]
    if not pairs:
        pairs = [("warm p95", _get(s1, "m1.warm_p95_e2e"), _get(s2, "m1.warm_p95_e2e"))]
    pairs.append(("top-K 1,000", _get(s1, "m1.topk1000_p95"), _get(s2, "m1.topk1000_p95")))
    for name, a, b in pairs:
        if a and b is not None and b > 1.5 * a + EPS:
            t.append(f"{name} warm p95 up {(b / a - 1) * 100:.0f}% ({a:.2f} s -> {b:.2f} s)")
    for name in M3_MARKS:
        a, b = _get(s1, f"m3.{name}"), _get(s2, f"m3.{name}")
        if a is not None and b is not None and a - b > 0.05 + EPS:
            t.append(f"M3 {name} down {(a - b) * 100:.1f} points")
    if synthetic and _get(s2, "m4.styles"):
        # Synthetic filler vectors make the semantic styles pessimistic: a drop
        # confined to them is not an adverse trend, so they come from stage 1.
        s2 = combine_synthetic(s1, s2)
    a, b = _get(s1, "m4.overall"), _get(s2, "m4.overall")
    if a is not None and b is not None and a - b > 0.05 + EPS:
        t.append(f"known-item overall down {(a - b) * 100:.1f} points")
    for name in M4_MARKS:
        x, y = _get(s1, f"m4.styles.{name}"), _get(s2, f"m4.styles.{name}")
        if x is not None and y is not None and x - y > 0.10 + EPS:
            t.append(f"M4 {name} down {(x - y) * 100:.1f} points")
    return t


def stage2a_decision(s1: dict[str, Any], s2a: dict[str, Any], synthetic: bool = False) -> str:
    """'decide-now', 'run-step-b', 'stop' (green at 118k) or 'confirm-real'.

    Red decides at once. A synthetic step that can't decide needs the
    real-embedding confirmation. Green with no adverse trend stops. An amber
    whose only reasons don't depend on index size (highlighting, the M2
    limits) is decided now unless something trends the wrong way; any other
    amber, or green with an adverse trend, runs step B.
    """
    v = final_verdict(s2a, stage1=s1)
    if v.colour == "red":
        return "decide-now"
    if v.colour == "pending":
        return "confirm-real"
    trends = adverse_trends(s1, s2a, synthetic)
    if v.colour == "green":
        return "run-step-b" if trends else "stop"
    reasons = {c.reason for c in v.checks if c.band != "green"}
    if reasons <= SIZE_INDEPENDENT and not trends:
        return "decide-now"
    return "run-step-b"


# --- report ---


def render_report(
    stage: str,
    s: dict[str, Any],
    v: Verdict,
    original: Verdict | None = None,
    hybrid: Verdict | None = None,
) -> str:
    """The stage's report. `original` is the verdict under M4's original strict
    rule, given when `v` uses the agreed one; `hybrid` is the agreed rule's verdict
    on the index's own hybrid, given when `v` judges the chosen setup; `s` holds
    the strict figures."""
    lines = [
        f"# Search spike results: {stage}",
        "",
        f"**Verdict: {v.colour.upper()}**",
        "",
        *(_chosen_lines(s, v, original, hybrid) if original and hybrid else []),
        *(_rule_lines(v, original) if original else []),
        *(_enron_rule_lines(s, hybrid is not None) if original else []),
        f"Vectors: {s.get('vectors', 'real')}; index: {s.get('index', 'spike-main')}. "
        "Only real-mode measurements set quality verdicts.",
        "",
    ]
    llm = s.get("llm")
    lines.append(
        f"Model: {llm['name']} ({llm['profile']})."
        if llm
        else "Model: none recorded (no model work in this stage)."
    )
    if s.get("model_note"):
        lines.append(f"{s['model_note']}.")
    lines += [
        "",
        "Figures only: no message text, queries or grades appear here.",
        "",
    ]
    unmeasured = [c for c in v.checks if c.met is None or c.missing]
    warnings = list(s.get("warnings") or [])
    if unmeasured or warnings:
        lines += ["## WARNING: marks not measured", ""]
        lines += [f"- WARNING: {w}" for w in warnings]
        for c in unmeasured:
            gaps = f": {'; '.join(c.missing)}" if c.missing else ""
            lines.append(f"- WARNING: {c.label} was not measured in full{gaps}.")
        lines.append("")
    lines += [
        "| Measure | Mark | Value | Met | Vectors, index, stage |",
        "| --- | --- | --- | --- | --- |",
    ]
    for c in v.checks:
        met = "not measured" if c.met is None else ("yes" if c.met else "no")
        if c.missing and c.met is not None:
            met += " (incomplete)"
        lines.append(f"| {c.label} | {c.mark} | {c.value} | {met} | {c.vectors} |")
    if v.reasons:
        lines += ["", "## Reasons", ""] + [f"- {r}" for r in v.reasons]
    if v.followups:
        lines += ["", "## Follow-ups", ""] + [f"- {f}" for f in v.followups]
    if s.get("m3_rare"):
        lines += ["", *rare_word_lines(s)]
    if original:
        lines += ["", *agreed_lines(s, chosen=hybrid is not None)]
        lines += enron_mark_lines(s)
    figure = "M4's original figure, not the verdict's" if original else "the verdict's figure"
    strict = _get(s, "m4.strict")
    if strict:
        lines += [
            "",
            "## Known-item hybrid success@10: strict beside cluster-accepted",
            "",
            f"Strict counts the target only; cluster-accepted ({figure}) also counts "
            "near-duplicates that satisfy every identifier and filter in the query.",
            "",
            "| Style | Strict | Cluster-accepted |",
            "| --- | --- | --- |",
        ]
        accepted = _get(s, "m4.styles") or {}
        for name, v in (strict.get("styles") or {}).items():
            lines.append(f"| {name} | {_pct(v)} | {_pct(accepted.get(name))} |")
        lines.append(f"| overall | {_pct(strict.get('overall'))} | {_pct(_get(s, 'm4.overall'))} |")
    adjusted = _get(s, "m4.ambiguity.hybrid")
    if adjusted:
        lines += [
            "",
            "## Ambiguity-adjusted hybrid success@10 (not a verdict input)",
            "",
            "Misses whose top result the model judged to answer the query just as well "
            "count as hits here. A large gap from the cluster-accepted figure means vague "
            "generated queries, not failed search.",
            "",
            "| Style | Cluster-accepted | Ambiguity-adjusted |",
            "| --- | --- | --- |",
        ]
        accepted = _get(s, "m4.styles") or {}
        for name, v in (adjusted.get("styles") or {}).items():
            lines.append(f"| {name} | {_pct(accepted.get(name))} | {_pct(v)} |")
        lines.append(
            f"| overall | {_pct(_get(s, 'm4.overall'))} | {_pct(adjusted.get('overall'))} |"
        )
    if s.get("merge"):
        lines += ["", *merge_lines(s["merge"])]
    if s.get("deep"):
        lines += ["", *deep_lines(s["deep"])]
    if s.get("judge-top"):
        lines += ["", *judge_top_lines(s["judge-top"])]
        if s.get("judge-top-check"):
            lines += ["", *judge_top_check_lines(s["judge-top-check"])]
    if s.get("rerank"):
        lines += ["", *rerank_lines(s["rerank"])]
    if s.get("grade-top"):
        lines += ["", *grade_top_lines(s["grade-top"])]
        if s.get("grade-top-check"):
            lines += ["", *grade_top_check_lines(s["grade-top-check"])]
    if s.get("filtered"):
        lines += ["", *filtered_lines(s["filtered"], s.get("filtered-rerank"))]
    selection = s.get("selection")
    if selection:
        lines += [
            "",
            "## Known-item target selection",
            "",
            "Targets each style tried, and how many gave a query the leakage guard passed "
            "within its attempts. A low acceptance rate means the accepted queries favour "
            "messages that are easy to paraphrase.",
            "",
            "| Set | Style | Targets tried | Accepted | Rejected after every attempt "
            "| Acceptance rate |",
            "| --- | --- | --- | --- | --- | --- |",
        ]
        for set_name, styles in selection.items():
            for style, d in styles.items():
                capped = " (stopped at the cap)" if d.get("capped") else ""
                lines.append(
                    f"| {set_name} | {style} | {d['tried']} | {d['accepted']} | "
                    f"{d['rejected']} | {_pct(d.get('rate'))}{capped} |"
                )
    lines += _chunk_lines(s)
    plan = _get(s, "m8.planning")
    if plan:
        lines += [
            "",
            "## Import-planning figure (not a verdict input)",
            "",
            f"- A 500k personal import, loading plus real embedding: {_hours(plan.get('hours'))}, "
            f"{_usd(plan.get('usd'))}, at {plan.get('tokens_per_message', 0):,.0f} tokens a "
            "message (stage 1's measured rate).",
        ]
        alt = _get(s, "m8.planning_step_tokens")
        if alt:
            lines.append(
                f"- At this step's own tokens a message ({alt.get('tokens_per_message', 0):,.0f}): "
                f"{_hours(alt.get('hours'))}, {_usd(alt.get('usd'))}."
            )
    extra = s.get("notes")
    if extra:
        lines += ["", "## Notes", ""] + [f"- {n}" for n in extra]
    return "\n".join(lines) + "\n"


def rare_word_lines(s: dict[str, Any]) -> list[str]:
    """How M3's rare words were chosen, before and after the owner's change."""
    r = s["m3_rare"]
    n, wanted, rate = r["words"], r["wanted"], _get(s, "m3.rare_word")
    lines = [
        "## M3 rare words: how they are chosen",
        "",
        f"**This test was changed by the owner's decision of {RARE_CHANGED_ON}, made after it "
        "missed its mark.** The original sampler took the alphabetically first run of over 4 "
        "letters found in no other message. At stage 1 all 8 of its misses were fragments cut "
        "from tokens inside URLs, which nobody would type. The verdict now uses a random word "
        "from each message's visible text, outside URLs and email addresses, words beside dots, "
        "apostrophes, colons and hyphens included. The mark, and what makes it amber or red, "
        "are unchanged.",
        "",
    ]
    if rate is None:
        lines.append("- new sampler (the verdict's): not measured")
    else:
        lo, hi = wilson_ci(round(rate * n), n)
        short = f"; only {n} of the {wanted} wanted could be found" if n < wanted else ""
        lines.append(
            f"- new sampler (the verdict's): {_pct(rate)} of {n} "
            f"(95% interval {lo * 100:.0f} to {hi * 100:.0f}{short})"
        )
    first = r["original"]
    if first["rate"] is None:
        lines.append("- original sampler: not measured")
    else:
        met = "met" if first["rate"] >= M3_MARKS["rare_word"] - EPS else "missed"
        lines.append(
            f"- original sampler: {_pct(first['rate'])} of {first['n']} ({met} the mark), "
            "not a verdict input"
        )
    partly = (
        f", {r['subject_only']:,} of them by subject only (their text isn't kept in memory)"
        if r["subject_only"]
        else ""
    )
    lines.append(
        f"- {r['elsewhere']} of the {n} words are now in another message too, counted over "
        f"{r['messages']:,} messages{partly}. Words are chosen as rare among personal mail and "
        "needles only, so Enron mail can hold them."
    )
    return lines


def _chosen_lines(s: dict[str, Any], v: Verdict, original: Verdict, hybrid: Verdict) -> list[str]:
    """What the report must say up front when the verdict judges the chosen setup."""
    r = s.get("rerank") or {}
    t = r.get("latency_chosen") or {}
    if t.get("n"):
        times = (
            f"Its requests took {_secs(t['p50'])} (p50) and {_secs(t['p95'])} (p95), over "
            f"{t['n']} of up to 50 candidates"
        )
    elif (t := r.get("latency") or {}).get("n"):
        times = (
            f"Its requests took {_secs(t['p50'])} (p50) and {_secs(t['p95'])} (p95), over "
            f"{t['n']} of up to 100 candidates"
        )
    else:
        times = "Its request time was not measured"
    lines = [
        f"**What M4's marks judge was changed by the owner's decision of {AGREED_ON}, made after "
        "seeing the results.** The verdict above judges the chosen setup, not the index's own "
        "hybrid: split's merge (k 1, vector weight 0.7) with Cohere Rerank 3.5 in Oregon "
        "reordering its first 50 candidates, except that lookups (a code, an address or a quoted "
        "phrase) keep the index's hybrid. Set-aside and ungraded queries count as fails, and own "
        "fusion doesn't stand in for it.",
        "",
        "| Judged | Rule | Verdict |",
        "| --- | --- | --- |",
        f"| The chosen setup | agreed | {v.colour.upper()} |",
        f"| The index's own hybrid | agreed | {hybrid.colour.upper()} |",
        f"| The index's own hybrid | original, strict | {original.colour.upper()} |",
        "",
        f"**M1's latency does not include the reranker.** {times}, measured from where the step "
        "ran, not from Sydney.",
        "",
    ]
    if hybrid.reasons:
        lines += ["Reasons for the index's own hybrid under the agreed rule:", ""]
        lines += [*(f"- {r}" for r in hybrid.reasons), ""]
    return lines


def _rule_lines(v: Verdict, original: Verdict) -> list[str]:
    """What the report must say up front when the verdict uses the agreed rule."""
    lines = [
        f"**Under M4's original strict rule the verdict would be {original.colour.upper()}.** "
        f"The owner changed what counts as a found email on {AGREED_ON}, after seeing the "
        "results: a result now counts if it matches the whole query, not only if it is the "
        "email the query was made from. The pass marks themselves (the keyword-like ones "
        "included) and what makes a miss red or amber are unchanged.",
        "",
    ]
    if original.reasons:
        lines += ["Reasons under the original strict rule:", ""]
        lines += [*(f"- {r}" for r in original.reasons), ""]
    return lines


def agreed_lines(s: dict[str, Any], chosen: bool = False) -> list[str]:
    """M4's marks by both rules, side by side, and the chosen setup's if it is judged."""
    after = agreed_marks(s)["m4"]
    before = s["m4"]
    hybrid = before["styles_by_mode"]["hybrid"]
    agreed = after["styles_by_mode"]["hybrid"]
    lines = [
        "## M4's marks: the original strict rule beside the agreed rule",
        "",
        "Strict: the expected email (or an accepted near duplicate) is in hybrid's top 10. "
        "Agreed: that, or one of hybrid's top 3 matches every part of the query. Set-aside and "
        "ungraded queries count as fails here. `Judged` is the figure held to the mark: "
        "own fusion may stand in for hybrid, by its strict figure, as its lists weren't graded. "
        "Any note below on own fusion describes the strict figures.",
        "",
        "| Style | Mark | Hybrid, strict | Hybrid, agreed | Judged, strict | Judged, agreed |",
        "| --- | --- | --- | --- | --- | --- |",
    ]
    for name, mark in M4_MARKS.items():
        if name in hybrid:
            lines.append(
                f"| {name} | ≥ {mark * 100:.0f}% | {_pct(hybrid[name])} | {_pct(agreed[name])} | "
                f"{_pct(before['styles'][name])} | {_pct(after['styles'][name])} |"
            )
    means = [_pct(sum(d.values()) / len(d)) for d in (hybrid, agreed)]
    lines.append(
        f"| overall | ≥ {OVERALL_GREEN * 100:.0f}% | {means[0]} | {means[1]} | "
        f"{_pct(before['overall'])} | {_pct(after['overall'])} |"
    )
    if chosen:
        lines[2] += (
            " Those two columns are for the index's own hybrid. The verdict is held to the "
            "chosen setup's agreed figure, in the last column."
        )
        picked = chosen_marks(s)["m4"]
        strict = {k: d["systems"]["chosen"]["strict"] for k, d in s["grade-top"]["styles"].items()}
        ends = [
            ("Chosen, strict", "Chosen, agreed"),
            ("---", "---"),
            *((_pct(strict[k]), _pct(picked["styles"][k])) for k in M4_MARKS if k in hybrid),
            (_pct(sum(strict.values()) / len(strict)), _pct(picked["overall"])),
        ]
        first = len(lines) - len(ends)
        lines[first:] = [
            f"{line} {a} | {b} |" for line, (a, b) in zip(lines[first:], ends, strict=True)
        ]
    return lines


def _enron_rule_lines(s: dict[str, Any], chosen: bool) -> list[str]:
    """Which rule and setup the marks other than the personal ones judge, said
    up front. Stage 1 has no Enron queries, so nothing to say."""
    if "enron_overall" not in s["m4"]:
        return []
    why = enron_gap(s) if chosen else "the verdict judges the index's own hybrid"
    if why is None:
        enron = (
            "The Enron known-item mark judges the chosen setup under the agreed rule too, as "
            "the personal marks do."
        )
    else:
        enron = (
            "**M4's known-item marks are judged by two rules here.** The personal ones judge "
            + ("the chosen setup" if chosen else "the index's own hybrid")
            + " under the agreed rule. The Enron one still judges the index's own hybrid (or own "
            f"fusion, if better) by the original strict rule, because {why}."
        )
    return [
        enron + " The topic marks (nDCG@10) judge the index's own hybrid whatever the others "
        "judge: topics were not run through the chosen setup.",
        "",
    ]


def enron_mark_lines(s: dict[str, Any]) -> list[str]:
    """The Enron mark's figures by both rules, apart from the personal ones."""
    e = (s.get("grade-top") or {}).get("enron")
    if not e or enron_gap(s) is not None:
        return []
    lines = [
        "",
        "## M4's Enron mark: both rules",
        "",
        f"{e['n']} Enron known-item queries, every style together and apart from the personal "
        f"figures. The mark is ≥ {OVERALL_GREEN * 100:.0f}% (red < {OVERALL_RED * 100:.0f}%) of "
        "all of them, set-aside and ungraded queries counted as fails.",
        "",
        "| Judged | Rule | Success@10 |",
        "| --- | --- | --- |",
    ]
    for name, label in (("chosen", "The chosen setup"), ("hybrid", "The index's own hybrid")):
        x = e["systems"][name]
        lines.append(f"| {label} | agreed | {_pct(x['as_fails']['low'])} |")
        lines.append(f"| {label} | strict | {_pct(x['strict'])} |")
    lines.append(
        "| M4's original figure (own fusion, if better than hybrid) | strict | "
        f"{_pct(_get(s, 'm4.enron_overall'))} |"
    )
    return lines


def _points(d: Any) -> str:
    return "{:+.1f} points ({:+.1f} to {:+.1f})".format(*(x * 100 for x in d))


def merge_lines(m: dict[str, Any]) -> list[str]:
    """The merge step's figures (rescore.py), aggregates only."""
    styles = [x for x in M4_MARKS if x in m["ceilings"]["text+vector"]]
    head = ["| Candidate | " + " | ".join(styles) + " | mean |", "| --- " * (len(styles) + 2) + "|"]

    def row(name: str, values: list[str], overall: Any) -> str:
        return (
            f"| {name} | "
            + " | ".join(values)
            + (" | |" if overall is None else f" | {_pct(overall)} |")
        )

    def strict(name: str, by_style: dict[str, float], overall: Any = None) -> str:
        return row(name, [_pct(by_style.get(x)) for x in styles], overall)

    def adjusted(d: dict[str, Any]) -> str:
        low, high = _pct(d["adjusted_low"]), _pct(d["adjusted_high"])
        return low if not d["unjudged"] else f"{low} to {high}"

    lines = [
        "## Merging and routing (not a verdict input)",
        "",
        f"M4's saved top-10 lists for {m['n']} personal queries, combined in other ways. "
        "`merge-k<k>-w<w>` is reciprocal rank fusion of text and vector, w being vector's "
        "weight; `route-<rule>-<list>` returns the vector list for a query that reads as "
        "natural language and the named list for any other; `split` returns hybrid for a code, "
        "address or quoted phrase and the merge for any other. Success@10, as the verdict "
        "counts it:",
        "",
        *head,
        strict("mark", M4_MARKS),
        strict("ceiling: text or vector found it", m["ceilings"]["text+vector"]),
        strict("ceiling: any list found it", m["ceilings"]["any list"]),
    ]
    for name, c in m["candidates"].items():
        label = f"**{name}**" if name == m["best"] else name
        lines.append(
            strict(label, {k: d["success10"] for k, d in c["styles"].items()}, c["overall"])
        )
    held = m["held_out"]
    lines.append(strict("held out", held["styles"], held["overall"]))
    lines += [
        "",
        "Bold is nearest to the marks on these queries. As it was picked from "
        f"{sum(c['kind'] != 'mode' for c in m['candidates'].values())} on the same queries, "
        "its figures flatter it: `held out` is what picking that way scores on queries not "
        "used to pick. Most often picked: "
        + ", ".join(f"{k} ({v})" for k, v in list(held["chosen"].items())[:3])
        + ".",
        "",
        "Counting misses whose top result was judged just as good (a range where some top "
        "results were never judged):",
        "",
        *head,
    ]
    for name, c in m["candidates"].items():
        lines.append(row(name, [adjusted(c["styles"][x]) for x in styles], None))
    lines += ["", "Share of each style's queries that each rule sends to vector:", "", *head]
    for name, c in m["candidates"].items():
        if name.endswith("-hybrid") and "to_vector" in c:
            lines.append(strict(name.split("-")[1], c["to_vector"]))
    if m["best_minus_hybrid"]:
        lines += ["", f"{m['best']} minus hybrid (95% interval, paired):", ""]
        lines += [f"- {x}: {_points(m['best_minus_hybrid'][x])}" for x in styles]
    return lines


def deep_lines(m: dict[str, Any]) -> list[str]:
    """The deep step's figures (deepen.py), aggregates only."""
    styles = [x for x in M4_MARKS if x in m["found"]["any list"]["10"]]
    head = ["| | " + " | ".join(styles) + " |", "| --- " * (len(styles) + 1) + "|"]

    def row(name: str, by_style: dict[str, float]) -> str:
        return f"| {name} | " + " | ".join(_pct(by_style.get(x)) for x in styles) + " |"

    def rates(name: str, figure: str) -> dict[str, float]:
        return {x: d[figure] for x, d in m["candidates"][name]["styles"].items()}

    lines = [
        "## Deeper lists (not a verdict input)",
        "",
        f"{m['n']} personal queries searched again for {m['depth']} results a list. How often "
        "a right answer is in each list's first N results:",
        "",
        *head,
        row("mark (first 10)", M4_MARKS),
    ]
    for name, by_depth in m["found"].items():
        lines += [row(f"{name}, first {d}", v) for d, v in by_depth.items()]
    lines += [
        "",
        "Success@10 when the lists are cut to d results and merged: `split-d<d>-k<k>-w<w>` "
        "returns hybrid's top 10 for a code, address or quoted phrase, and the text and vector "
        "merge for any other query (w is vector's weight):",
        "",
        *head,
        row("mark", M4_MARKS),
    ]
    for name in m["candidates"]:
        label = f"**{name}**" if name == m["best"] else name
        lines.append(row(label, rates(name, "success10")))
    lines.append(row("held out", m["held_out"]["styles"]))
    if m["best"]:
        lines += [
            row(f"{m['best']}, equally good counted, at least", rates(m["best"], "adjusted_low")),
            row(f"{m['best']}, equally good counted, at most", rates(m["best"], "adjusted_high")),
        ]
    lines += [
        "",
        "Bold is nearest to the marks on these queries, which flatters it; `held out` is what "
        "picking that way scores on queries not used to pick. Most often picked: "
        + ", ".join(f"{k} ({v})" for k, v in list(m["held_out"]["chosen"].items())[:3])
        + ".",
        "",
        "Queries whose top 10 is still what M4 saved: "
        + ", ".join(f"{k} {_pct(v)}" for k, v in m["same_top10"].items())
        + ". Asking for more results, or records added since, can change it.",
    ]
    if e := m.get("enron"):
        depths = list(e["found"]["any list"])
        lines += [
            "",
            f"Enron, apart from every figure above: {e['n']} known-item queries, every style "
            "together (too few of each to give its own rate). How often a right answer is in "
            "each list's first N results:",
            "",
            "| List | " + " | ".join(depths) + " |",
            "| --- " * (len(depths) + 1) + "|",
            *(
                f"| {name} | " + " | ".join(_pct(d[x]) for x in depths) + " |"
                for name, d in e["found"].items()
            ),
            "",
            "Enron success@10 (95% interval, Wilson): "
            + "; ".join(
                f"{k} {_pct(x['success10'])} ({_pct(x['ci'][0])} to {_pct(x['ci'][1])})"
                for k, x in e["systems"].items()
            )
            + ".",
        ]
    return lines


def judge_top_lines(m: dict[str, Any]) -> list[str]:
    """The judge-top step's figures (judgetop.py), aggregates only."""

    def ci(pair: Any) -> str:
        return "" if pair is None else f" ({_pct(pair[0])} to {_pct(pair[1])})"

    def ranged(d: dict[str, Any]) -> str:
        low, high = _pct(d["low"]), _pct(d["high"])
        return (low if not d["unjudged"] else f"{low} to {high}") + ci(d["ci"])

    def control(d: dict[str, Any]) -> str:
        if d["rate"] is None:
            return "not measured"
        unjudged = f", {d['unjudged']} unjudged" if d["unjudged"] else ""
        return f"{_pct(d['rate'])} of {d['n']}{ci(d['ci'])}{unjudged}"

    lines = [
        "## Judged top 10 (not a verdict input)",
        "",
        f"{m['n']} personal queries. Where hybrid or split (`{m['split']}`) has no right answer "
        "in its top 10, the model judged each result in that top 10: would the person accept it "
        f"as what they were looking for? It judged {m['judged']} queries.",
        "",
        "**Strict hits are counted as good without being judged**, so an accepted figure can "
        "only be at or above the strict one. A strict hit is a right answer in the top 10; "
        "`accepted` also counts a miss with an accepted result in its top 10, and `accepted in "
        "top 3` a miss with one in its top 3. Brackets are 95% intervals (Wilson). `Open` is "
        "the queries (top 10, top 3) left undecided by a result with no usable verdict; they "
        "make a figure a range.",
        "",
        "| Style | n | System | strict success@10 | accepted | accepted in top 3 | Open |",
        "| --- | --- | --- | --- | --- | --- | --- |",
    ]
    for style, d in m["styles"].items():
        for name, x in d["systems"].items():
            top10, top3 = x["accepted"], x["accepted_top3"]
            lines.append(
                f"| {style} | {d['n']} | {name} | {_pct(x['strict'])}{ci(x['strict_ci'])} | "
                f"{ranged(top10)} | {ranged(top3)} | {top10['unjudged']}, {top3['unjudged']} |"
            )
    lines += ["", "Split minus hybrid (95% interval, paired; open queries count as misses):", ""]
    lines += [
        f"- {style}: strict {_points(d['split_minus_hybrid']['strict'])}; "
        f"accepted {_points(d['split_minus_hybrid']['accepted'])}"
        for style, d in m["styles"].items()
    ]
    lines += [
        "",
        "How far to trust the judge. Each call also held the query's own target, which it "
        "should accept, and another query's target, which it should reject, unmarked:",
        "",
        "| Style | Queries judged | Targets accepted | Decoys accepted "
        "| Results accepted a judged query |",
        "| --- | --- | --- | --- | --- |",
    ]
    for style, d in m["styles"].items():
        per = d["accepted_per_query"]
        lines.append(
            f"| {style} | {d['judged']} | {control(d['target_control'])} | "
            f"{control(d['decoy_control'])} | {'not measured' if per is None else f'{per:.1f}'} |"
        )
    lines += [
        "",
        "A miss has up to ten chances to be accepted, so even a small rate of wrong accepts "
        "lifts the accepted figures. Decoys are easy to reject: real near misses are harder.",
    ]
    return lines


def judge_top_check_lines(m: dict[str, Any]) -> list[str]:
    """The owner's check of the judge-top verdicts, counts only."""

    def rate(side: str) -> str:
        yes, no = m["counts"][side]["owner_yes"], m["counts"][side]["owner_no"]
        return f"{yes} of {yes + no} ({_pct(yes / (yes + no))})" if yes + no else "none checked"

    return [
        f"The owner's check of {m['n']} of those verdicts, made without seeing them:",
        "",
        f"- of the results the judge accepted, the owner accepted {rate('judge_accepted')};",
        f"- of the results the judge rejected, the owner accepted {rate('judge_rejected')};",
        f"- agreement: {_pct(m['agreement'])}. The sample takes as many accepted as rejected "
        "results, so this isn't the agreement over all results: read the two rates above.",
    ]


def _chosen_minus(m: dict[str, Any]) -> list[str]:
    return [
        f"- {style}: minus hybrid {_points(d['chosen_minus']['hybrid'])}; "
        f"minus split {_points(d['chosen_minus']['split'])}"
        for style, d in m["styles"].items()
        if "chosen_minus" in d
    ]


def rerank_lines(m: dict[str, Any]) -> list[str]:
    """The rerank step's figures (rerank.py), aggregates only."""

    def ci(pair: Any) -> str:
        return f" ({_pct(pair[0])} to {_pct(pair[1])})"

    def ranged(d: dict[str, Any]) -> str:
        low, high = _pct(d["low"]), _pct(d["high"])
        return (low if not d["unjudged"] else f"{low} to {high}") + ci(d["ci"])

    chosen = "lookups" in m  # absent from a result made before the step had it
    lines = [
        "## Reranked in Oregon (not a verdict input)",
        "",
        f"{m['n']} personal queries. {m['model']}, in {m['region']}, scored up to "
        f"{m['candidates']} candidates a query"
        + (" (up to 50 for keyword, codes and filters)" if chosen else "")
        + ": the saved text and vector top 100s, merged "
        f"(k {m['k']}, vector weight {m['weight']}). `rerank-50` reorders the first 50 "
        "candidates by those scores, `rerank-100` all of them. `hybrid` and `split` "
        f"(`{m['split']}`) are M4's saved lists.",
        "",
        *(
            [
                "`chosen` is the setup the owner picked: `rerank-50`, except that a lookup (a "
                "code, an address or a quoted phrase) keeps hybrid's list. Lookups are never "
                "sent; there are "
                + (", ".join(f"{n} {k}" for k, n in m["lookups"].items()) or "none")
                + ". Any that `rerank-50` and `rerank-100` show were scored before that was "
                f"decided ({m['lookups_unscored']} were not, and keep the merge's order there). "
                "Filters searches were sent as their text alone, since their candidates were "
                "found with the filters applied. The verdict takes `chosen` from the graded "
                "results, not from this table.",
                "",
            ]
            if chosen
            else []
        ),
        "`Strict` is a right answer in the first 1, 3 or 10. `Accepted` also counts a miss "
        "with a result in its top 10 that the judge-top step's saved verdicts accept; "
        "nothing new was judged. `Open` is the queries left undecided by a result that was "
        "never judged, which make the figure a range: a reranked list has more of those, so "
        "its range is wider, and its low end isn't comparable with hybrid's or split's. "
        "Brackets are 95% intervals (Wilson).",
        "",
        "| Style | n | System | strict@1 | strict@3 | strict@10 | accepted@10 | Open "
        "| Answer in the pool |",
        "| --- | --- | --- | --- | --- | --- | --- | --- | --- |",
    ]
    for style, d in m["styles"].items():
        for name, x in d["systems"].items():
            strict = " | ".join(_pct(v["rate"]) + ci(v["ci"]) for v in x["strict"].values())
            accepted = x["accepted"]  # None: the judge-top step doesn't cover the style
            judged = f"{ranged(accepted)} | {accepted['unjudged']}" if accepted else " | "
            ceiling = d["ceilings"].get(name)
            lines.append(
                f"| {style} | {d['n']} | {name} | {strict} | {judged} | "
                f"{'' if ceiling is None else _pct(ceiling)} |"
            )
    lines += ["", "strict@10, rerank-100 minus each baseline (95% interval, paired):", ""]
    lines += [
        f"- {style}: minus split {_points(d['rerank_100_minus']['split'])}; "
        f"minus hybrid {_points(d['rerank_100_minus']['hybrid'])}"
        for style, d in m["styles"].items()
        if "rerank_100_minus" in d
    ]
    if chosen:
        lines += ["", "strict@10, chosen minus each baseline (95% interval, paired):", ""]
        lines += _chosen_minus(m)
    t = m["latency"]
    if t["n"]:
        lines += [
            "",
            f"Request time: p50 {t['p50']:.2f} s, p95 {t['p95']:.2f} s over {t['n']} requests, "
            "retries included. That is from wherever the step ran to Oregon and back, so it "
            "isn't what a service in Sydney would see.",
        ]
        small = m.get("latency_chosen") or {}
        if small.get("n"):
            lines[-1] += (
                f" With at most 50 candidates, as in `chosen`: p50 {small['p50']:.2f} s, p95 "
                f"{small['p95']:.2f} s over {small['n']}."
            )
    lines += [
        "",
        f"Candidates no longer in the index, so left out: {m['dropped']}. Documents the model "
        f"returned no score for, so ranked last: {m['unscored']}.",
        "",
        "Limits: "
        + (
            ""
            if chosen
            else "only paraphrase, meaning and sender queries were reranked, so keyword, codes "
            "and filters searches are untested; "
        )
        + "the model read at most "
        f"{m['doc_chars']:,} characters of query, headers and body together, not whole emails; "
        "and there are only "
        + ", ".join(f"{d['n']} {style}" for style, d in m["styles"].items())
        + " queries.",
    ]
    if e := m.get("enron"):
        lines += [
            "",
            f"Enron, apart from every figure above: {e['n']} known-item queries over public "
            "mail, every style together (too few of each to give its own rate), up to 50 "
            f"candidates each. {e['lookups']} lookups were not sent. An answer is among the "
            f"candidates for {_pct(e['ceiling'])}.",
            "",
            "| System | strict@1 | strict@3 | strict@10 |",
            "| --- | --- | --- | --- |",
            *(
                f"| {name} | "
                + " | ".join(_pct(v["rate"]) + ci(v["ci"]) for v in x.values())
                + " |"
                for name, x in e["systems"].items()
            ),
            "",
            "Enron strict@10, chosen minus each baseline (95% interval, paired): "
            f"hybrid {_points(e['chosen_minus']['hybrid'])}; "
            f"split {_points(e['chosen_minus']['split'])}.",
        ]
    return lines


def grade_top_lines(m: dict[str, Any]) -> list[str]:
    """The grade-top step's figures (gradetop.py), aggregates only."""

    def ranged(d: dict[str, Any] | None) -> str:
        if d is None:
            return "none left"
        low, high = _pct(d["low"]), _pct(d["high"])
        ci = f" ({_pct(d['ci'][0])} to {_pct(d['ci'][1])})"
        return (low if low == high else f"{low} to {high}") + ci

    def spread(d: dict[str, int]) -> str:
        return " | ".join(str(d[k]) for k in ("2", "1", "0", "ungraded"))

    added = m.get("added")  # absent if `chosen` was not graded
    lines = [
        "## Graded top 10: does a result match the whole query?",
        "",
        f"{m['n']} personal queries. The model graded every result in the top 10s that missed "
        f"({m['asked']} queries, {m['calls']} calls, up to {m['excerpt']:,} characters of each "
        "body): 2 matches every part of the query, 1 only some parts, 0 doesn't match. `split` "
        f"is `{m['split']}`. "
        + (
            "The reranked lists come from the rerank step's saved scores, for its three styles."
            if m["reranked"]
            else "**The reranked lists are not graded: the rerank step had not been run.**"
        )
        + (
            " `chosen` is the setup the owner picked: `rerank-50`, except that a lookup (a code, "
            "an address or a quoted phrase) keeps hybrid's list."
            if added
            else ""
        ),
        "",
        f"The rule, agreed by the owner on {AGREED_ON} after seeing the results: a query passes "
        "if the expected email is in the top 10, or if one of the top 3 is graded 2 and at least "
        "as high as the expected email. If the expected email itself isn't graded 2, a missed "
        "query is set aside. `Ungraded` is the queries left open by a missing grade.",
        "",
        "The pass rate is given both ways, so that setting queries aside can't hide failures. "
        f"The verdict uses {'`chosen`' if added else 'hybrid'}'s, set-asides and ungraded counted "
        "as fails (the low end of a range). Brackets are 95% intervals (Wilson).",
        "",
        "| Style | System | n | Pass | Fail | Set aside | Ungraded | Strict success@10 "
        "| Pass rate, set-asides as fails | Pass rate, set-asides left out |",
        "| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |",
    ]
    for style, d in m["styles"].items():
        for name, x in d["systems"].items():
            lines.append(
                f"| {style} | {name} | {x['n']} | {x['pass']} | {x['fail']} | {x['set_aside']} | "
                f"{x['ungraded']} | {_pct(x['strict'])} | {ranged(x['as_fails'])} | "
                f"{ranged(x['excluded'])} |"
            )
    if added:
        lines += [
            "",
            "Pass rate, chosen minus each baseline, with set-asides and ungraded as fails (95% "
            "interval, paired by query):",
            "",
            *_chosen_minus(m),
        ]
    lines += [
        "",
        "Not marks. `Pass within the top 3` is the expected email in the top 3, or a pass by the "
        "graded rule. The last two columns are shares of the graded results in the top 10s of "
        "the queries that system missed (if the expected email is graded 0, every result is at "
        "least as high):",
        "",
        "| Style | System | Pass within the top 3 | Results | Graded at least as high as the "
        "expected email | Partial matches (grade 1) |",
        "| --- | --- | --- | --- | --- | --- |",
    ]
    for style, d in m["styles"].items():
        for name, x in d["systems"].items():
            lines.append(
                f"| {style} | {name} | {ranged(x['top3'])} | {x['missed_results']} | "
                f"{_pct(x['at_least_expected'])} | {_pct(x['partial'])} |"
            )
    lines += [
        "",
        "How far to trust the grades. Each call also held the query's expected email, which "
        "should be graded 2, and another query's (a decoy), which should be 0, unmarked. The "
        "columns count each grade, expected emails a query and decoys a call:",
        "",
        "| Style | Queries graded | Expected: 2 | 1 | 0 | Ungraded | Decoys: 2 | 1 | 0 "
        "| Ungraded |",
        "| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |",
    ]
    for style, d in m["styles"].items():
        lines.append(
            f"| {style} | {d['asked']} | {spread(d['expected'])} | {spread(d['decoys'])} |"
        )
    b = m["batched"]
    lines += [
        "",
        f"{b['n']} queries were graded in more than one batch, with the expected email in each: "
        f"its grade differed between batches in {b['differ']}, and the lowest was used.",
    ]
    if added:
        changed = ", ".join(f"{n} for {name}" for name, n in added["changed"].items()) or "none"
        lines += [
            "",
            f"`chosen` was added after the other systems were graded. Its results not graded yet "
            f"took {added['calls']} more calls, for {added['queries']} queries. "
            f"{added['again']} of those had been graded before, and the extra call lowered or "
            f"lost the expected email's grade in {added['lowered']}, which can set a query aside. "
            f"Queries whose outcome changed because of it: {changed}.",
        ]
    if e := m.get("enron"):
        lines += [
            "",
            f"Enron, apart from every figure above: {e['n']} known-item queries over public "
            f"mail, every style together (too few of each to give its own rate). {e['asked']} "
            f"queries were graded, in {e['calls']} calls, with decoys from other Enron queries."
            + (
                ""
                if e["reranked"]
                else " **`chosen` is not graded: the rerank step had not covered them.**"
            ),
            "",
            "| System | n | Pass | Fail | Set aside | Ungraded | Strict success@10 "
            "| Pass rate, set-asides as fails | Pass rate, set-asides left out |",
            "| --- | --- | --- | --- | --- | --- | --- | --- | --- |",
        ]
        for name, x in e["systems"].items():
            lines.append(
                f"| {name} | {x['n']} | {x['pass']} | {x['fail']} | {x['set_aside']} | "
                f"{x['ungraded']} | {_pct(x['strict'])} | {ranged(x['as_fails'])} | "
                f"{ranged(x['excluded'])} |"
            )
        if "chosen_minus" in e:
            lines += [
                "",
                "Enron pass rate, chosen minus each baseline: "
                f"hybrid {_points(e['chosen_minus']['hybrid'])}; "
                f"split {_points(e['chosen_minus']['split'])}.",
            ]
        lines += [
            "",
            "Enron controls: "
            + "; ".join(
                f"{label} graded 2, 1, 0 or ungraded: "
                + ", ".join(str(d[k]) for k in ("2", "1", "0", "ungraded"))
                for label, d in (("expected emails", e["expected"]), ("decoys", e["decoys"]))
            )
            + f". The expected email's grade differed between batches in {e['batched']['differ']} "
            f"of {e['batched']['n']} queries.",
        ]
    return lines


def grade_top_check_lines(m: dict[str, Any]) -> list[str]:
    """The owner's check of the grade-top grades, counts only."""
    counts = m["counts"]
    lines = [
        f"The owner's check of {sum(sum(d.values()) for d in counts.values())} of those grades, "
        "made without seeing them:",
        "",
        "| Model's grade | Owner: full match | Owner: partial | Owner: no match |",
        "| --- | --- | --- | --- |",
    ]
    lines += [f"| {g} | {d['full']} | {d['partial']} | {d['no']} |" for g, d in counts.items()]
    lines += [
        "",
        "The sample takes as many of each grade as it can, so read each row by itself: this "
        "isn't the agreement over all results.",
    ]
    return lines


_ARMS = ("exact", "plain", "windowed")


def filtered_marks(
    m: dict[str, Any], reranked: dict[str, Any] | None = None
) -> list[tuple[str, dict[str, str], bool | None]]:
    """Each mark of the filtered test: its label, its value by size, and whether
    it is met in every size it covers (None: not measured in one of them)."""
    marks = FILTERED_MARKS
    values: list[tuple[str, dict[str, Any], Callable[[float], bool], Callable[[Any], str]]] = [
        (
            f"Vector recall@10 against exact, at least {_pct(marks['recall10'])}",
            {b: d["recall"]["windowed"]["10"]["mean"] for b, d in m["bands"].items()},
            lambda v: v >= marks["recall10"] - EPS,
            _pct,
        ),
        (
            "Right emails exact search has in its reranked top 10 and windows lose, at most "
            f"{_pct(marks['lost'])}",
            {b: d["lost"]["rate"] for b, d in (reranked or {"bands": {}})["bands"].items()},
            lambda v: v <= marks["lost"] + EPS,
            _pct,
        ),
        (
            f"Search part p95, at most {_secs(marks['p95'])}",
            {
                b: d["seconds"]["windowed"]["p95"] if d["in_build"] else None
                for b, d in m["bands"].items()
            },
            lambda v: v <= marks["p95"] + EPS,
            _secs,
        ),
    ]
    out = []
    for label, by_band, ok, fmt in values:
        judged = [
            None if m["bands"][b]["n"] < marks["min_n"] else by_band.get(b)
            for b in map(str, marks["bands"])
        ]
        if any(v is not None and not ok(v) for v in judged):
            met: bool | None = False
        else:
            met = None if None in judged else True
        out.append((label, {b: fmt(by_band.get(b)) for b in m["bands"]}, met))
    return out


def filtered_lines(m: dict[str, Any], reranked: dict[str, Any] | None = None) -> list[str]:
    """The filtered steps' figures and marks (filtered.py), aggregates only."""
    bands = m["bands"]
    head = [
        "| | " + " | ".join(f"up to {int(b):,}" for b in bands) + " |",
        "| --- " * (len(bands) + 1) + "|",
    ]

    def row(name: str, value: Callable[[dict[str, Any]], str], of: Any = None) -> str:
        return f"| {name} | " + " | ".join(value(d) for d in (of or bands).values()) + " |"

    def with_ci(value: float, ci: Any) -> str:
        return f"{_pct(value)} ({_pct(ci[0])} to {_pct(ci[1])})"

    def found(arm: str) -> Callable[[dict[str, Any]], str]:
        return lambda d: with_ci(d["found"][arm]["rate"], d["found"][arm]["ci"])

    def recalled(arm: str, k: str) -> Callable[[dict[str, Any]], str]:
        return lambda d: with_ci(d["recall"][arm][k]["mean"], d["recall"][arm][k]["ci"])

    def pairs(d: dict[str, Any]) -> str:
        return (
            f"{d['lost']['n']} lost, {d['gained']} gained; loss "
            f"{with_ci(d['lost']['rate'], d['lost']['ci'])}"
        )

    checks = filtered_marks(m, reranked)
    met = [ok for _, _, ok in checks]
    verdict = (
        "The windows MISS a mark."
        if False in met
        else "Not every mark is measured yet."
        if None in met
        else "The windows meet every mark."
    )
    judged = ", ".join(f"{b:,}" for b in FILTERED_MARKS["bands"])
    lines = [
        "## Filtered search in date windows (a result of its own, not a verdict input)",
        "",
        f"**{verdict}** This changes neither the verdict above nor M2's marks.",
        "",
        "A filtered vector query returns only part of its matches once a few hundred vectors "
        f"match. `windowed` splits the filter's dates into windows of at most {m['window']} "
        "matching vectors and merges their results; `plain` is one filtered query; `exact` "
        "scores every match from the saved vectors, and is the truth. Each is merged with the "
        "same filtered text search as in the chosen setup. "
        + ", ".join(f"{n} {k}" for k, n in m["styles"].items())
        + " personal queries, each with one date range a size, by vectors matched. The same "
        "queries are in every column. Brackets are 95% intervals.",
        "",
        head[0].replace("| |", "| Mark |", 1)[:-1] + "| Met |",
        "| --- " * (len(bands) + 2) + "|",
    ]
    for label, by_band, ok in checks:
        shown = "not measured" if ok is None else "yes" if ok else "no"
        lines.append(f"| {label} | " + " | ".join(by_band.values()) + f" | {shown} |")
    lines += [
        "",
        f"The marks cover up to {judged}. The largest size is there to show where splitting "
        "stops being sensible.",
        "",
        *head,
        row("Queries", lambda d: str(d["n"])),
        row(
            "Vectors matched, mean (messages)",
            lambda d: f"{d['vectors']['mean']:,.0f} ({d['messages']['mean']:,.0f})",
        ),
        row(
            "Windows a search, mean (most)",
            lambda d: f"{d['windows']['mean']:.1f} ({d['windows']['max']})",
        ),
        row("Windows returned in full", lambda d: _pct(d["windows_full"])),
    ]
    for arm in ("plain", "windowed"):
        lines += [row(f"Vector recall@{k}, {arm}", recalled(arm, k)) for k in ("10", "50")]
    lines += [row(f"Right email in the merged top 10, {arm}", found(arm)) for arm in _ARMS]
    lines.append(row("Before reranking, windowed against exact", pairs))
    lines.append(
        row("Windowed minus plain, paired", lambda d: _points(d["windowed_minus"]["plain"]))
    )
    if reranked:
        after = reranked["bands"]
        lines += [row(f"Reranked top 10, {arm}", found(arm), after) for arm in _ARMS]
        lines.append(row("After reranking, windowed against exact", pairs, after))
        lines.append(
            row(
                "After reranking, windowed minus plain, paired",
                lambda d: _points(d["windowed_minus"]["plain"]),
                after,
            )
        )
    for arm in ("plain", "windowed"):
        lines += [
            row(
                f"S3 Vectors queries a search, {arm}, mean (most)",
                lambda d, a=arm: f"{d['queries'][a]['mean']:.1f} ({d['queries'][a]['max']})",
            ),
            row(
                f"Search part, {arm}, p50 / p95",
                lambda d, a=arm: (
                    f"{_secs(d['seconds'][a]['p50'])} / {_secs(d['seconds'][a]['p95'])}"
                ),
            ),
        ]
    lines += [
        "",
        "The search part is embedding the query, then the text query and every window side by "
        f"side, at most {m['parallel']} at once, one search at a time. It leaves out reranking, "
        "the API and the database's count of matches."
        + (
            ""
            if all(d["in_build"] for d in bands.values())
            else " It was NOT all timed in a build, so not in-Region: its mark isn't measured."
        ),
    ]
    if reranked:
        t = reranked["latency"]
        lines += [
            "",
            f"Reranking ({reranked['model']}, in {reranked['region']}): {reranked['requests']} "
            f"requests, one a search holding every arm's first 50 (mean "
            f"{reranked['documents']['mean']:.0f} emails, most {reranked['documents']['max']})"
            + (f", p50 {_secs(t['p50'])}, p95 {_secs(t['p95'])}" if t["n"] else "")
            + ", from wherever the step ran, not from Sydney. The real setup would send 50. "
            f"Candidates no longer in the index, so left out: {reranked['dropped']}.",
        ]
    else:
        lines += ["", "Not reranked yet: the second mark needs `filtered-rerank`."]
    lines += [
        "",
        "Limits: a right email is the expected one or an accepted near duplicate (the strict "
        "count: nothing was graded). Dates are the only filter tried. "
        f"{m['skipped']} queries were left out, as no range of every size fits their email. "
        "Two lost in 100 is as fine as this sample can judge: it rules out a loss over about 7 "
        "points, not one over 2.",
    ]
    return lines


def _rate(st: dict[str, Any] | None, key: str) -> str:
    return _pct((st or {}).get(key)) if st and st.get("searches") else "not measured"


def _chunk_lines(s: dict[str, Any]) -> list[str]:
    """Chunked vectors: how messages became vectors, and what collapsing cost."""
    cpm = _get(s, "m8.chunks_per_message")
    m1 = s.get("m1") or {}
    if (
        not cpm
        and not m1.get("collapse")
        and not s.get("m6")
        and "vectors" not in (s.get("m7") or {})
    ):
        return []
    lines = ["", "## Chunked vectors", "", f"Chunk settings: {s.get('scheme', 'not recorded')}."]
    if cpm:
        tpm = _get(s, "m8.tokens_per_message") or {}
        lines += [
            f"- Body chunks a message: mean {cpm.get('mean') or 0:.2f}, p50 {cpm.get('p50')}, "
            f"p95 {cpm.get('p95')}, max {cpm.get('max')}.",
            f"- Embedded tokens a message: mean {tpm.get('mean') or 0:,.0f}, "
            f"p95 {tpm.get('p95') or 0:,.0f}.",
            f"- Vectors a message: {_get(s, 'm8.vectors_per_message') or 0:.2f}; "
            f"500k messages are about {_get(s, 'm8.vectors_500k') or 0:,.0f} vectors.",
        ]
        if _get(s, "m8.embed_shortened") is not None:
            lines.append(
                "- Chunks Titan refused and that were shortened: "
                f"{_get(s, 'm8.embed_shortened'):,} of {_get(s, 'm8.embed_vectors') or 0:,}."
            )
    if m1.get("collapse"):
        lines += [
            "- Top-10 searches that queried again to fill 10 messages: "
            f"{_rate(m1.get('collapse'), 'requeried_rate')}; still short: "
            f"{_rate(m1.get('collapse'), 'short_rate')}.",
            "- Top-100 searches short of 100 messages: "
            f"{_rate(m1.get('collapse_topk100'), 'short_rate')}.",
            "- Top-1,000 searches short of 1,000 messages: "
            f"{_rate(m1.get('collapse_topk1000'), 'short_rate')} "
            f"(median {m1.get('topk1000_messages_p50', 'not measured')} messages).",
        ]
    for t in sorted((s.get("m6") or {}).values(), key=lambda t: t.get("messages") or 0):
        if t.get("vectors") is not None:
            lines.append(
                f"- M6: a label change on a {t['messages']}-message thread rewrote "
                f"{t['vectors']:,} vectors ({t.get('get_calls')} gets, {t.get('put_calls')} puts)."
            )
    m7 = s.get("m7") or {}
    if m7.get("vectors") is not None:
        lines.append(
            f"- M7: deleting {m7.get('records')} messages removed {m7['vectors']:,} vectors."
        )
    return lines


# --- M8 projection ---

TARGET_MESSAGES = 500_000


def project_500k(
    loaded: float,
    load_seconds: float,
    load_usd: float,
    tokens_per_message: float,
    embed_tokens_per_min: float,
    target: int = TARGET_MESSAGES,
) -> dict[str, float]:
    """Project a 500k import: loading extrapolated, plus embedding at a capped rate."""
    rate = min(embed_tokens_per_min, EMBED_QUOTA_TPM) or EMBED_QUOTA_TPM
    tokens = tokens_per_message * target
    load_hours = load_seconds / loaded * target / 3600 if loaded else 0.0
    load_cost = load_usd / loaded * target if loaded else 0.0
    embed_hours = tokens / rate / 60
    embed_usd = tokens / 1e6 * TITAN_PRICE_PER_M
    return {
        "load_hours": load_hours,
        "load_usd": load_cost,
        "embed_hours": embed_hours,
        "embed_usd": embed_usd,
        "hours": load_hours + embed_hours,
        "usd": load_cost + embed_usd,
        "tokens_per_message": tokens_per_message,
        "embed_tokens_per_min": rate,
    }


def import_projection(
    stage1_m8: dict[str, Any], step_m8: dict[str, Any], synthetic: bool
) -> dict[str, Any]:
    """M8 for one step: the loading figures the verdict uses, and the import-planning figure.

    Loading (PutVectors only) is extrapolated from this step, per message: a
    message is all its chunk vectors, so chunks per message are inside it. The planning figure
    adds real embedding at stage 1's measured tokens per message (personal mail),
    at this step's measured embedding rate, or stage 1's for a synthetic step
    (capped at the quota). The step's own tokens per message are reported beside
    it; for a synthetic step they are counted locally as characters times stage
    1's tokens per character, since Titan's tokeniser isn't published.
    """
    s1_tokens, s1_msgs = stage1_m8["embed_tokens"], stage1_m8["added_messages"]
    s1_tpm = s1_tokens / s1_msgs if s1_msgs else 0.0
    s1_rate = s1_tokens / (stage1_m8["embed_seconds"] / 60) if stage1_m8["embed_seconds"] else 0
    msgs = step_m8["added_messages"]
    if synthetic or not step_m8.get("embed_tokens"):
        rate = s1_rate
        per_char = s1_tokens / stage1_m8["embed_chars"] if stage1_m8["embed_chars"] else 0
        step_tpm = step_m8["added_chars"] / msgs * per_char if msgs else 0.0
    else:
        secs = step_m8["embed_seconds"]
        rate = step_m8["embed_tokens"] / (secs / 60) if secs else s1_rate
        step_tpm = step_m8["embed_tokens"] / msgs if msgs else 0.0
    loading = (step_m8["loaded"], step_m8["load_seconds"], step_m8["load_usd"])
    planning = project_500k(*loading, tokens_per_message=s1_tpm, embed_tokens_per_min=rate)
    step_based = project_500k(*loading, tokens_per_message=step_tpm, embed_tokens_per_min=rate)
    # Chunked vectors: a message is several vectors, so the loading figures are
    # per message with all its chunks; the vector count is projected too.
    vpm = step_m8.get("vectors_per_message") or 1.0
    return {
        "vectors_per_message": vpm,
        "vectors_500k": vpm * TARGET_MESSAGES,
        "load_hours_500k": planning["load_hours"],
        "load_usd_500k": planning["load_usd"],
        "planning": planning,
        "planning_step_tokens": step_based,
    }
