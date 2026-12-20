"""The decision rule (SEARCH-SPIKE.md section 6) and the stage report.

A summary is a plain dict of figures (see tests/test_report.py for its
shape). Red is checked first, then green; anything else is amber, with the
follow-up for each mark it missed. Verdicts use fixed pass marks only (no
external baseline). "pending" means the verdict must wait: a synthetic-vector
step needs a real-embedding rerun before ranking or latency can decide.
Values are taken after any mitigation in our code (codes field, phrase
post-filter, own fusion), so "with no fix in our code" is already accounted
for.
"""

from __future__ import annotations

import copy
from dataclasses import dataclass, field
from typing import Any

M3_MARKS = {
    "rare_word": 0.90,
    "phrase": 0.80,
    "codes": 0.85,
    "email": 0.85,
    "stemming": 0.90,
    "non_english": 0.70,
}
M4_MARKS = {
    "keyword": 0.90,
    "codes": 0.85,
    "filters": 0.90,
    "sender": 0.85,
    "paraphrase": 0.70,
    "meaning": 0.70,
}
KEYWORD_LIKE = ["keyword", "codes", "filters", "sender"]
NARROW_M3 = {"phrase", "codes", "email", "non_english", "stemming"}

WARM_GREEN, WARM_RED = 1.2, 2.0
COLD_GREEN, COLD_RED = 2.0, 3.0
HOURS_GREEN, HOURS_RED = 24, 72
USD_GREEN, USD_RED = 15, 30

FOLLOWUP_NARROW = (
    "Narrow class {name}: design (but don't build) E for that class only, "
    "for example a small per-account index file of extracted codes and phrases."
)
FOLLOWUP_LATENCY = (
    "Latency headroom: record as a risk and re-measure end to end in the first "
    "working slice (0.1); over 2 s warm there counts as red."
)
FOLLOWUP_HIGHLIGHT = (
    "Highlighting: record which cases failed, and make improving the highlighter (or "
    "storing pre-computed snippets) a task in the chosen candidate's first slice."
)
FOLLOWUP_INGEST = (
    "Ingestion headroom: design the Gmail import as a multi-day, resumable job with its own budget."
)


@dataclass
class Check:
    label: str
    mark: str
    value: str
    met: bool | None  # None: not measured


@dataclass
class Verdict:
    colour: str
    reasons: list[str] = field(default_factory=list)
    followups: list[str] = field(default_factory=list)
    checks: list[Check] = field(default_factory=list)


def _get(s: dict[str, Any], path: str) -> Any:
    node: Any = s
    for part in path.split("."):
        if not isinstance(node, dict) or part not in node or node[part] is None:
            return None
        node = node[part]
    return node


def _pct(x: float | None) -> str:
    return "not measured" if x is None else f"{x * 100:.1f}%"


def _secs(x: float | None) -> str:
    return "not measured" if x is None else f"{x:.2f} s"


def _red_reasons(s: dict[str, Any], final: bool) -> list[str]:
    r = []

    def lt(path: str, mark: float, text: str) -> None:
        v = _get(s, path)
        if v is not None and v < mark:
            r.append(text)

    def gt(path: str, mark: float, text: str) -> None:
        v = _get(s, path)
        if v is not None and v > mark:
            r.append(text)

    lt("m2.precision", 1.0, "a filter returned a wrong result")
    lt("m2.selective_recall", 1.0, "a selective filter missed results")
    if final:
        lt("m2.restrictive_recall", 1.0, "a restrictive filter missed results")
    lt("m2.text_filter_recall", 0.85, "text plus filter recall below 85%")
    lt("m3.rare_word", 0.75, "M3 rare words below 75%")
    lt("m4.overall", 0.65, "known-item hybrid success@10 below 65%")
    if _get(s, "m7.pass") is False:
        r.append("deletes not effective at once")
    gt("m1.warm_p95_e2e", WARM_RED, "warm p95 over 2 s")
    gt("m1.cold_p95_e2e", COLD_RED, "cold p95 over 3 s")
    if final:
        gt("m8.hours_500k", HOURS_RED, "500k import over 72 hours")
        gt("m8.usd_500k", USD_RED, "500k import over $30")
    return r


def _checks(s: dict[str, Any], final: bool) -> list[Check]:
    c: list[Check] = []

    def at_least(label: str, path: str, mark: float, fmt=_pct, mark_text: str | None = None):
        v = _get(s, path)
        c.append(
            Check(
                label, mark_text or f"≥ {mark * 100:.0f}%", fmt(v), None if v is None else v >= mark
            )
        )

    def at_most(label: str, path: str, mark: float, fmt=_secs, mark_text: str | None = None):
        v = _get(s, path)
        c.append(Check(label, mark_text or f"≤ {mark}", fmt(v), None if v is None else v <= mark))

    at_most("M1 warm p50, S3 Vectors call", "m1.warm_p50_s3v", 0.4, mark_text="≤ 0.4 s")
    at_most("M1 warm p95, end to end", "m1.warm_p95_e2e", WARM_GREEN, mark_text="≤ 1.2 s")
    at_most("M1 cold p95, end to end", "m1.cold_p95_e2e", COLD_GREEN, mark_text="≤ 2 s")
    at_most("M1 top-K 1,000 warm p95", "m1.topk1000_p95", 1.5, mark_text="≤ 1.5 s")
    at_least("M2 precision", "m2.precision", 1.0)
    at_least("M2 selective recall", "m2.selective_recall", 1.0)
    if final:
        at_least("M2 restrictive recall", "m2.restrictive_recall", 1.0)
    at_least("M2 text plus filter recall", "m2.text_filter_recall", 0.95)
    lim = _get(s, "m2.limits_ok")
    c.append(
        Check(
            "M2 limits (40-address person)",
            "fits",
            str(lim) if lim is not None else "not measured",
            lim,
        )
    )
    for name, mark in M3_MARKS.items():
        at_least(f"M3 {name.replace('_', ' ')}", f"m3.{name}", mark)
    for name, mark in M4_MARKS.items():
        at_least(f"M4 {name} (hybrid success@10)", f"m4.styles.{name}", mark)
    at_least("M4 overall success@10", "m4.overall", 0.80)
    topics = _get(s, "m4.topics")
    if topics and not topics.get("indicative_only"):
        hy, best = topics.get("hybrid_ndcg"), topics.get("best_single_ndcg")
        c.append(
            Check(
                "M4 topics hybrid nDCG@10, mean",
                "≥ 0.6",
                "not measured" if hy is None else f"{hy:.3f}",
                None if hy is None else hy >= 0.6,
            )
        )
        c.append(
            Check(
                "M4 topics nDCG@10 vs best single mode",
                "within 5%",
                f"{hy} vs {best}",
                None if hy is None or best is None else hy >= 0.95 * best,
            )
        )
    if final and _get(s, "m4.enron_overall") is not None:
        at_least("M4 Enron known-item overall", "m4.enron_overall", 0.80)
    for m in ("m5", "m7"):
        v = _get(s, f"{m}.pass")
        c.append(Check(f"{m.upper()} pass", "pass", "not measured" if v is None else str(v), v))
    if final:
        at_most(
            "M8 500k import hours",
            "m8.hours_500k",
            HOURS_GREEN - 1e-9,
            fmt=lambda x: "not measured" if x is None else f"{x:.1f} h",
            mark_text="< 24 h",
        )
        at_most(
            "M8 500k import cost",
            "m8.usd_500k",
            USD_GREEN - 1e-9,
            fmt=lambda x: "not measured" if x is None else f"${x:.2f}",
            mark_text="< $15",
        )
    return c


def _followups(s: dict[str, Any], checks: list[Check], final: bool) -> list[str]:
    f: list[str] = []
    warm, cold = _get(s, "m1.warm_p95_e2e"), _get(s, "m1.cold_p95_e2e")
    if (warm is not None and WARM_GREEN < warm <= WARM_RED) or (
        cold is not None and COLD_GREEN < cold <= COLD_RED
    ):
        f.append(FOLLOWUP_LATENCY)
    if final:
        hours, usd = _get(s, "m8.hours_500k"), _get(s, "m8.usd_500k")
        if (hours is not None and HOURS_GREEN <= hours <= HOURS_RED) or (
            usd is not None and USD_GREEN <= usd <= USD_RED
        ):
            f.append(FOLLOWUP_INGEST)
    if _get(s, "m5.pass") is not True:
        f.append(FOLLOWUP_HIGHLIGHT)
    for name in NARROW_M3:
        v = _get(s, f"m3.{name}")
        if v is not None and v < M3_MARKS[name]:
            f.append(FOLLOWUP_NARROW.format(name=f"M3 {name}"))
    for name in KEYWORD_LIKE:
        v = _get(s, f"m4.styles.{name}")
        if v is not None and v < M4_MARKS[name]:
            f.append(FOLLOWUP_NARROW.format(name=f"M4 {name}"))
    return f


def _verdict(s: dict[str, Any], final: bool) -> Verdict:
    checks = _checks(s, final)
    red = _red_reasons(s, final)
    if red:
        return Verdict("red", red, [], checks)
    missed = [f"{c.label}: {c.value} (mark {c.mark})" for c in checks if c.met is not True]
    if not missed:
        return Verdict("green", [], [], checks)
    followups = _followups(s, checks, final)
    if not followups:
        followups = ["Re-measure or top up the missed marks before relying on them."]
    return Verdict("amber", missed, followups, checks)


def stage1_verdict(s: dict[str, Any]) -> Verdict:
    return _verdict(s, final=False)


SEMANTIC_STYLES = ("paraphrase", "meaning")
RANKING_RED = ("known-item hybrid success@10 below 65%",)
LATENCY_RED = ("warm p95 over 2 s", "cold p95 over 3 s")
FOLLOWUP_REAL = (
    "Synthetic vectors can't set this verdict: embed step A for real (about $1.30 "
    "and 3 hours) and re-run before calling it."
)


def combine_synthetic(stage1: dict[str, Any], step: dict[str, Any]) -> dict[str, Any]:
    """Ranking figures for a synthetic-vector step (plan, section 6).

    Paraphrase and meaning come from stage 1 (real vectors); the keyword-like
    styles from the synthetic step. Overall hybrid success@10 is the mean of the
    combined styles (50 queries each).
    """
    out = copy.deepcopy(step)
    styles = out["m4"]["styles"]
    out["m4"]["synthetic_recorded"] = {k: styles.get(k) for k in SEMANTIC_STYLES}
    for k in SEMANTIC_STYLES:
        styles[k] = _get(stage1, f"m4.styles.{k}")
    values = [v for v in styles.values() if v is not None]
    out["m4"]["overall"] = sum(values) / len(values) if values else None
    return out


def final_verdict(s: dict[str, Any], stage1: dict[str, Any] | None = None) -> Verdict:
    if "m5" not in s and stage1 is not None and "m5" in stage1:
        s = dict(s, m5=stage1["m5"])  # highlighting is recorded in stage 1
    if s.get("vectors") != "synthetic":
        return _verdict(s, final=True)
    if stage1 is None:
        raise ValueError("a synthetic-vector step needs the stage 1 summary to be judged")
    combined = combine_synthetic(stage1, s)
    v = _verdict(combined, final=True)
    needs_real = False
    if v.colour == "red" and all(r in RANKING_RED + LATENCY_RED for r in v.reasons):
        needs_real = True
    if v.colour == "amber" and any(
        c.label.startswith("M4") and c.met is not True for c in v.checks
    ):
        needs_real = True
    warm, cold = _get(s, "m1.warm_p95_e2e"), _get(s, "m1.cold_p95_e2e")
    if (warm is not None and warm >= 0.8 * WARM_GREEN) or (
        cold is not None and cold >= 0.8 * COLD_GREEN
    ):
        needs_real = v.colour != "red" or needs_real
    if needs_real:
        return Verdict(
            "pending", v.reasons or ["latency within 20% of a threshold"], [FOLLOWUP_REAL], v.checks
        )
    return v


def topup_styles(styles: dict[str, float]) -> list[str]:
    """Styles within 5 points of their mark get 50 more queries before counting."""
    return [n for n, v in styles.items() if n in M4_MARKS and abs(v - M4_MARKS[n]) <= 0.05]


def adverse_trends(s1: dict[str, Any], s2: dict[str, Any], synthetic: bool = False) -> list[str]:
    t: list[str] = []
    w1, w2 = _get(s1, "m1.warm_p95_e2e"), _get(s2, "m1.warm_p95_e2e")
    if w2 is not None and (w2 > WARM_GREEN or (w1 and w2 > 1.5 * w1)):
        t.append(f"warm p95 {w1} s -> {w2} s")
    c2 = _get(s2, "m1.cold_p95_e2e")
    if c2 is not None and c2 > COLD_GREEN:
        t.append(f"cold p95 {c2} s above 2 s")
    for path in ("m2.selective_recall", "m2.restrictive_recall"):
        v = _get(s2, path)
        if v is not None and v < 1.0:
            t.append(f"{path} {v}")
    v = _get(s2, "m2.text_filter_recall")
    if v is not None and v < 0.95:
        t.append(f"text plus filter recall {v}")
    for name in M3_MARKS:
        a, b = _get(s1, f"m3.{name}"), _get(s2, f"m3.{name}")
        if a is not None and b is not None and a - b > 0.05:
            t.append(f"M3 {name} down {(a - b) * 100:.1f} points")
    a, b = _get(s1, "m4.overall"), _get(s2, "m4.overall")
    style_drops = []
    for name in M4_MARKS:
        x, y = _get(s1, f"m4.styles.{name}"), _get(s2, f"m4.styles.{name}")
        if x is not None and y is not None and x - y > 0.10:
            style_drops.append(name)
    overall_drop = a is not None and b is not None and a - b > 0.05
    if synthetic and set(style_drops) <= {"paraphrase", "meaning"}:
        # Synthetic filler vectors make the semantic styles pessimistic: a drop
        # confined to them is not an adverse trend (plan, section 6).
        style_drops = []
        if _only_semantic(s1, s2):
            overall_drop = False
    if overall_drop:
        t.append(f"known-item overall down {(a - b) * 100:.1f} points")
    t += [f"M4 {n} down more than 10 points" for n in style_drops]
    return t


def _only_semantic(s1: dict[str, Any], s2: dict[str, Any]) -> bool:
    for name in M4_MARKS:
        if name in ("paraphrase", "meaning"):
            continue
        x, y = _get(s1, f"m4.styles.{name}"), _get(s2, f"m4.styles.{name}")
        if x is not None and y is not None and x - y > 0.05:
            return False
    return True


def stage2a_decision(s1: dict[str, Any], s2a: dict[str, Any], synthetic: bool = False) -> str:
    """'decide-now' if a pass mark failed, 'run-step-b' on an adverse trend, else 'stop'.

    M8's 500k marks are excluded here: at step A they are extrapolated.
    """
    checks = final_verdict(s2a).checks
    if _red_reasons(s2a, final=True) or any(
        c.met is False for c in checks if not c.label.startswith("M8")
    ):
        return "decide-now"
    return "run-step-b" if adverse_trends(s1, s2a, synthetic) else "stop"


def render_report(stage: str, s: dict[str, Any], v: Verdict) -> str:
    lines = [
        f"# Search spike results: {stage}",
        "",
        f"**Verdict: {v.colour.upper()}**",
        "",
        "Figures only: no message text, queries or grades appear here.",
        "",
        "| Measure | Mark | Value | Met |",
        "| --- | --- | --- | --- |",
    ]
    for c in v.checks:
        met = "not measured" if c.met is None else ("yes" if c.met else "no")
        lines.append(f"| {c.label} | {c.mark} | {c.value} | {met} |")
    if v.reasons:
        lines += ["", "## Reasons", ""] + [f"- {r}" for r in v.reasons]
    if v.followups:
        lines += ["", "## Follow-ups", ""] + [f"- {f}" for f in v.followups]
    extra = s.get("notes")
    if extra:
        lines += ["", "## Notes", ""] + [f"- {n}" for n in extra]
    return "\n".join(lines) + "\n"


TITAN_USD_PER_M = 0.026
EMBED_QUOTA_TPM = 300_000
TARGET_MESSAGES = 500_000


def project_500k(
    loaded: int,
    load_seconds: float,
    load_usd: float,
    tokens_per_message: float,
    embed_tokens_per_min: float,
    target: int = TARGET_MESSAGES,
) -> dict[str, float]:
    """Project a 500k import: loading extrapolated, plus embedding at a capped rate."""
    rate = min(embed_tokens_per_min, EMBED_QUOTA_TPM)
    tokens = tokens_per_message * target
    load_hours = load_seconds / loaded * target / 3600
    embed_hours = tokens / rate / 60
    embed_usd = tokens / 1e6 * TITAN_USD_PER_M
    return {
        "load_hours": load_hours,
        "embed_hours": embed_hours,
        "hours": load_hours + embed_hours,
        "embed_usd": embed_usd,
        "usd": load_usd / loaded * target + embed_usd,
        "tokens_per_message": tokens_per_message,
        "embed_tokens_per_min": rate,
    }


def synthetic_projection(stage1: dict[str, Any], step: dict[str, Any]) -> dict[str, float]:
    """With synthetic vectors the projection still includes real embedding.

    Tokens per added message are counted locally: Titan's tokeniser isn't
    published, so characters are converted with stage 1's measured tokens per
    character. The rate is stage 1's measured embedding throughput, capped at
    the quota. The synthetic step's own observed throughput is never used.
    """
    m1, m = stage1["m8"], step["m8"]
    tokens_per_char = m1["embed_tokens"] / m1["embed_chars"]
    tpm = m1["embed_tokens"] / (m1["embed_seconds"] / 60)
    return project_500k(
        loaded=m["loaded"],
        load_seconds=m["load_seconds"],
        load_usd=m["load_usd"],
        tokens_per_message=m["added_chars"] / m["added_messages"] * tokens_per_char,
        embed_tokens_per_min=tpm,
    )
