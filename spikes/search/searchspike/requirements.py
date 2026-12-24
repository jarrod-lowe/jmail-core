"""Every measurement each pass mark needs, per stage and vector mode, in one
table (SEARCH-SPIKE.md section 2's measures and section 6's decision rule).

The verdict checks this table (report._checks): a mark with any required
measurement missing, None, empty (n = 0) or under its minimum sample size is
"not measured", never green, and the follow-up and the report's WARNING
section name the missing pieces. Aggregates list every member here (the M1
maxima over all shapes, M4 overall over every style in both modes), so an
aggregate over a set with a member missing is incomplete, not quietly
smaller.

A summary holds each figure at its dotted path, and the sample sizes in
``summary["n"]``, keyed by each requirement's ``sample``. The benchmarks draw
their sample sizes from the constants here too.
"""

from __future__ import annotations

from dataclasses import dataclass
from typing import Any

M1_SHAPES = (
    "1-text",
    "2-vector",
    "3-hybrid",
    "4-hybrid-date-person",
    "5-hybrid-selective",
    "6-hybrid-broad-person",
)
M1_RESTRICTIVE_SHAPES = ("7-hybrid-restrictive", "8-text-restrictive")  # stage 2 only
M1_QUERIES = 30  # per shape, and for the top-K 1,000 run
M1_STATS = (
    ("s3v_p50", "warm_p50_s3v", "warm p50 S3 Vectors call"),
    ("e2e_p95", "warm_p95_e2e", "warm p95 end to end"),
)
COLD_PROBES = {"stage1": 5, "stage2": 10}

M2_PRECISION_FILTERS = 50
M2_SELECTIVE_FILTERS = 20
M2_RESTRICTIVE_FILTERS = 20
M2_TEXT_FILTER_QUERIES = 20

# Rare words: the original sampler's 50, which is also the fewest the mark is
# judged on. The verdict's own words (rarewords.py) are M3_RARE_WANT, or as many
# as the corpus has.
M3_RARE_WANT = 200
M3_COUNTS = {
    "rare_word": 50,
    "phrase": 30,
    "codes": 50,
    "email": 30,
    "stemming": 20,
    "non_english": 30,
}

M4_STYLES = ("keyword", "codes", "filters", "sender", "paraphrase", "meaning")
M4_KEYWORD_LIKE = ("keyword", "codes", "filters", "sender")
M4_MODES = ("hybrid", "fusion")  # own fusion may stand in for hybrid on any mark
M4_PER_STYLE = {"stage1": 50, "stage2a": 20}  # personal targets; Enron targets at step A
TOPICS = {"personal": 20, "enron": 10}

M7_RECORDS = 100


@dataclass(frozen=True)
class Requirement:
    name: str  # how the follow-up and the WARNING section name it
    marks: tuple[str, ...]  # the verdict checks (Check.key) it feeds
    value: str | None  # dotted summary path of the figure (None: a sample size only)
    sample: str | None = None  # key in summary["n"] holding its sample size
    min_n: int = 1


def required_measurements(final: bool, vectors: str = "real") -> list[Requirement]:
    """What the verdict needs at stage 1 (final False) or at a stage 2 step
    (final True), with real or synthetic vectors. At a synthetic step the
    semantic styles and topic marks are taken from real stage 1, with their
    sample sizes (report.combine_synthetic)."""
    synthetic = vectors == "synthetic"
    r: list[Requirement] = []

    # M1: every shape and statistic feeds the maximum its mark judges.
    shapes = M1_SHAPES + (M1_RESTRICTIVE_SHAPES if final else ())
    for stat_key, mark, stat_name in M1_STATS:
        r.append(Requirement(f"M1 {stat_name}, max over shapes", (f"m1.{mark}",), f"m1.{mark}"))
        for shape in shapes:
            r.append(
                Requirement(
                    f"M1 shape {shape} {stat_name}",
                    (f"m1.{mark}",),
                    f"m1.shapes.{shape}.{stat_key}",
                    f"m1.shapes.{shape}",
                    M1_QUERIES,
                )
            )
    r.append(
        Requirement(
            "M1 top-K 1,000 warm p95",
            ("m1.topk1000_p95",),
            "m1.topk1000_p95",
            "m1.topk1000",
            M1_QUERIES,
        )
    )
    r.append(
        Requirement(
            "M1 cold probes p95 end to end",
            ("m1.cold_p95_e2e",),
            "m1.cold_p95_e2e",
            "m1.cold",
            COLD_PROBES["stage2" if final else "stage1"],
        )
    )

    # M2
    r.append(
        Requirement(
            "M2 precision filter combinations",
            ("m2.precision",),
            "m2.precision",
            "m2.precision",
            M2_PRECISION_FILTERS,
        )
    )
    r.append(
        Requirement(
            "M2 selective filters",
            ("m2.selective_recall",),
            "m2.selective_recall",
            "m2.selective_recall",
            M2_SELECTIVE_FILTERS,
        )
    )
    if final:
        r.append(
            Requirement(
                "M2 restrictive filters",
                ("m2.restrictive_recall",),
                "m2.restrictive_recall",
                "m2.restrictive_recall",
                M2_RESTRICTIVE_FILTERS,
            )
        )
    r.append(
        Requirement(
            "M2 text plus filter queries",
            ("m2.text_filter_recall",),
            "m2.text_filter_recall",
            "m2.text_filter_recall",
            M2_TEXT_FILTER_QUERIES,
        )
    )
    r.append(Requirement("M2 limits", ("m2.limits_ok",), "m2.limits_ok"))
    r.append(Requirement("M2 person across address types", ("m2.person_ok",), "m2.person_ok"))

    # M3
    for cls, n in M3_COUNTS.items():
        r.append(Requirement(f"M3 {cls} class", (f"m3.{cls}",), f"m3.{cls}", f"m3.{cls}", n))

    # M4 known-item: each style, in both modes (a style's mark is the better of
    # the two, overall the better of the modes' means over every style).
    for style in M4_STYLES:
        mark = f"m4.styles.{style}"
        r.append(
            Requirement(
                f"M4 {style} style", (mark, "m4.overall"), mark, mark, M4_PER_STYLE["stage1"]
            )
        )
        for mode in M4_MODES:
            r.append(
                Requirement(
                    f"M4 {style} style, {mode}",
                    (mark, "m4.overall"),
                    f"m4.styles_by_mode.{mode}.{style}",
                )
            )
    r.append(Requirement("M4 overall", ("m4.overall",), "m4.overall"))
    if final:
        styles = M4_KEYWORD_LIKE if synthetic else M4_STYLES
        r.append(
            Requirement(
                "M4 Enron known-item queries",
                ("m4.enron_overall",),
                "m4.enron_overall",
                "m4.enron_overall",
                M4_PER_STYLE["stage2a"] * len(styles),
            )
        )
    # Topics (dropped with their marks if the judge is indicative only, or cut).
    topic_marks = ("m4.topics.hybrid_ndcg", "m4.topics.relative")
    r.append(Requirement("M4 topics hybrid nDCG@10", topic_marks, "m4.topics.hybrid_ndcg"))
    r.append(
        Requirement(
            "M4 topics best single mode nDCG@10 (text and vector)",
            ("m4.topics.relative",),
            "m4.topics.best_single_ndcg",
        )
    )
    r.append(
        Requirement(
            "M4 personal topic queries",
            topic_marks,
            None,
            "m4.topics.personal",
            TOPICS["personal"],
        )
    )
    if final and not synthetic:
        r.append(
            Requirement(
                "M4 Enron topic queries", topic_marks, None, "m4.topics.enron", TOPICS["enron"]
            )
        )

    # M5 (stage 1, carried forward), M7, M8 (stage 2)
    for part in ("pass", "coverage", "ms_p95"):
        r.append(Requirement(f"M5 highlighting {part}", ("m5.pass",), f"m5.{part}", "m5"))
    r.append(Requirement("M7 delete test", ("m7.pass",), "m7.pass", "m7", M7_RECORDS))
    if final:
        for part, label in (("hours", "load_hours_500k"), ("cost", "load_usd_500k")):
            r.append(Requirement(f"M8 loading 500k {part}", (f"m8.{label}",), f"m8.{label}", "m8"))
    return r


def get_path(s: Any, path: str) -> Any:
    """The value at a dotted path, or None if any part is missing or None."""
    node = s
    for part in path.split("."):
        if not isinstance(node, dict) or node.get(part) is None:
            return None
        node = node[part]
    return node


def gap(s: dict[str, Any], req: Requirement) -> str | None:
    """Why a requirement isn't met in summary s, or None if it is."""
    if req.value is not None and get_path(s, req.value) is None:
        return f"{req.name}: not measured"
    if req.sample is None:
        return None
    n = (s.get("n") or {}).get(req.sample)
    if n is None:
        return f"{req.name}: sample size not recorded"
    if n == 0:
        return f"{req.name}: empty (n=0)"
    if n < req.min_n:
        return f"{req.name}: n={n}, needs at least {req.min_n}"
    return None


def missing_measurements(
    s: dict[str, Any], final: bool, vectors: str = "real"
) -> dict[str, list[str]]:
    """Each mark's unmet requirements in summary s, by mark (Check.key)."""
    out: dict[str, list[str]] = {}
    for req in required_measurements(final, vectors):
        why = gap(s, req)
        if why:
            for mark in req.marks:
                out.setdefault(mark, []).append(why)
    return out
