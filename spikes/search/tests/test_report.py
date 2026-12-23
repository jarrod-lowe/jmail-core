"""Decision rule (SEARCH-SPIKE.md section 6) and report rendering.

Table-driven: one case per band edge of every pass mark, for stage 1 and the
final rule. A result exactly on a mark meets it.
"""

import copy

import pytest
from hypothesis import given
from hypothesis import strategies as st

from searchspike import config
from searchspike.report import (
    adverse_trends,
    combine_synthetic,
    final_verdict,
    import_projection,
    project_500k,
    render_report,
    stage1_verdict,
    stage2a_decision,
    topup_m3_classes,
    topup_styles,
    topup_text_filter,
)

SHAPES = (
    "1-text",
    "2-vector",
    "3-hybrid",
    "4-hybrid-date-person",
    "5-hybrid-selective",
    "6-hybrid-broad-person",
    "7-hybrid-restrictive",
    "8-text-restrictive",
)
STYLES = ("keyword", "codes", "filters", "sender", "paraphrase", "meaning")


def plan_samples():
    """Every sample size at the plan's count (SEARCH-SPIKE.md sections 2 and 6)."""
    n = {f"m1.shapes.{k}": 30 for k in SHAPES}
    n.update({"m1.topk1000": 30, "m1.cold": 10})
    n.update(
        {
            "m2.precision": 50,
            "m2.selective_recall": 20,
            "m2.restrictive_recall": 20,
            "m2.text_filter_recall": 20,
        }
    )
    n.update(
        {
            "m3.rare_word": 50,
            "m3.phrase": 30,
            "m3.codes": 50,
            "m3.email": 30,
            "m3.stemming": 20,
            "m3.non_english": 30,
        }
    )
    n.update({f"m4.styles.{k}": 50 for k in STYLES})
    n.update({"m4.enron_overall": 120, "m4.topics.personal": 20, "m4.topics.enron": 10})
    n.update({"m5": 400, "m7": 100, "m8": 100_000})
    return n


def green_summary():
    shapes = {k: {"s3v_p50": 0.2, "e2e_p95": 0.8} for k in SHAPES}
    shapes["1-text"]["e2e_p95"] = 0.5
    s = {
        "stage": "stage2a",
        "index": "spike-main",
        "vectors": "real",
        "m1": {
            "warm_p50_s3v": 0.2,
            "warm_p95_e2e": 0.8,
            "cold_p95_e2e": 1.5,
            "cold_over_3s": 0,
            "topk1000_p95": 1.0,
            "shapes": shapes,
        },
        "m2": {
            "precision": 1.0,
            "selective_recall": 1.0,
            "restrictive_recall": 1.0,
            "text_filter_recall": 0.98,
            "limits_ok": True,
            "person_ok": True,
        },
        "m3": {
            "rare_word": 0.95,
            "phrase": 0.85,
            "codes": 0.9,
            "email": 0.9,
            "stemming": 0.95,
            "non_english": 0.8,
        },
        "m4": {
            "styles": {
                "keyword": 0.95,
                "codes": 0.9,
                "filters": 0.95,
                "sender": 0.9,
                "paraphrase": 0.8,
                "meaning": 0.8,
            },
            "overall": 0.88,
            "topics": {"hybrid_ndcg": 0.7, "best_single_ndcg": 0.7, "indicative_only": False},
            "enron_overall": 0.85,
        },
        "m5": {"pass": True, "coverage": 0.99, "ms_p95": 1.0},
        "m7": {"pass": True},
        "m8": {"load_hours_500k": 2.0, "load_usd_500k": 2.0},
        "n": plan_samples(),
    }
    return sync_modes(s)


def sync_modes(s):
    """Both modes score every style as the per-style figures do."""
    st_ = s["m4"]["styles"]
    s["m4"]["styles_by_mode"] = {"hybrid": dict(st_), "fusion": dict(st_)}
    return s


def stage1_summary():
    s = green_summary()
    s["stage"] = "stage1"
    for k in ("restrictive_recall",):
        del s["m2"][k]
    del s["m4"]["enron_overall"]
    for k in SHAPES[6:]:
        del s["m1"]["shapes"][k]
    return s


def with_(path, value, base=None):
    s = copy.deepcopy(base or green_summary())
    node = s
    *head, last = path.split(".")
    for p in head:
        node = node[p]
    if value is DELETE:
        del node[last]
    else:
        node[last] = value
    return s


DELETE = object()


def test_all_green():
    assert stage1_verdict(stage1_summary()).colour == "green"
    assert final_verdict(green_summary()).colour == "green"


# One row per band edge: (path, value, stage 1 colour, final colour).
# "-" means the mark isn't judged at that point (green summary stays green).
EDGES = [
    # M1 warm p50: green <= 400 ms, amber above, never red on its own
    ("m1.warm_p50_s3v", 0.4, "green", "green"),
    ("m1.warm_p50_s3v", 0.401, "amber", "amber"),
    ("m1.warm_p50_s3v", 5.0, "amber", "amber"),
    # M1 warm p95: green <= 1.2 s, amber to 2 s, red above
    ("m1.warm_p95_e2e", 1.2, "green", "green"),
    ("m1.warm_p95_e2e", 1.201, "amber", "amber"),
    ("m1.warm_p95_e2e", 2.0, "amber", "amber"),
    ("m1.warm_p95_e2e", 2.001, "red", "red"),
    # M1 cold p95: green <= 2 s; amber above (red needs two probes over 3 s)
    ("m1.cold_p95_e2e", 2.0, "green", "green"),
    ("m1.cold_p95_e2e", 2.01, "amber", "amber"),
    ("m1.cold_p95_e2e", 3.5, "amber", "amber"),  # no probe count: can't prove two
    # M1 top-K 1,000: green <= 1.5 s, amber above, never red
    ("m1.topk1000_p95", 1.5, "green", "green"),
    ("m1.topk1000_p95", 1.501, "amber", "amber"),
    ("m1.topk1000_p95", 9.0, "amber", "amber"),
    # M2
    ("m2.precision", 0.999, "red", "red"),
    ("m2.selective_recall", 0.99, "red", "red"),
    ("m2.restrictive_recall", 0.99, "-", "red"),
    ("m2.text_filter_recall", 0.95, "green", "green"),
    ("m2.text_filter_recall", 0.949, "amber", "amber"),
    ("m2.text_filter_recall", 0.85, "amber", "amber"),
    ("m2.text_filter_recall", 0.849, "red", "red"),
    ("m2.limits_ok", False, "amber", "amber"),
    ("m2.person_ok", False, "amber", "amber"),
    # M3 rare words (broad): green >= 90%, amber 75-90%, red < 75%
    ("m3.rare_word", 0.90, "green", "green"),
    ("m3.rare_word", 0.899, "amber", "amber"),
    ("m3.rare_word", 0.75, "amber", "amber"),
    ("m3.rare_word", 0.749, "red", "red"),
    # M3 narrow classes: amber below the mark, never red
    ("m3.phrase", 0.80, "green", "green"),
    ("m3.phrase", 0.799, "amber", "amber"),
    ("m3.codes", 0.85, "green", "green"),
    ("m3.codes", 0.849, "amber", "amber"),
    ("m3.email", 0.85, "green", "green"),
    ("m3.email", 0.849, "amber", "amber"),
    ("m3.stemming", 0.90, "green", "green"),
    ("m3.stemming", 0.899, "amber", "amber"),
    ("m3.non_english", 0.70, "green", "green"),
    ("m3.non_english", 0.699, "amber", "amber"),
    ("m3.non_english", 0.0, "amber", "amber"),
    # M4 keyword-like styles: amber below the mark
    ("m4.styles.keyword", 0.90, "green", "green"),
    ("m4.styles.keyword", 0.899, "amber", "amber"),
    ("m4.styles.codes", 0.85, "green", "green"),
    ("m4.styles.codes", 0.849, "amber", "amber"),
    ("m4.styles.filters", 0.90, "green", "green"),
    ("m4.styles.filters", 0.899, "amber", "amber"),
    ("m4.styles.sender", 0.85, "green", "green"),
    ("m4.styles.sender", 0.849, "amber", "amber"),
    # M4 paraphrase and meaning: red below the mark
    ("m4.styles.paraphrase", 0.70, "green", "green"),
    ("m4.styles.paraphrase", 0.699, "red", "red"),
    ("m4.styles.meaning", 0.70, "green", "green"),
    ("m4.styles.meaning", 0.699, "red", "red"),
    # M4 overall personal: green >= 80%, amber 65-80%, red < 65%
    ("m4.overall", 0.80, "green", "green"),
    ("m4.overall", 0.799, "amber", "amber"),
    ("m4.overall", 0.65, "amber", "amber"),
    ("m4.overall", 0.649, "red", "red"),
    # M4 Enron overall (final only, if run): same bands
    ("m4.enron_overall", 0.80, "-", "green"),
    ("m4.enron_overall", 0.799, "-", "amber"),
    ("m4.enron_overall", 0.65, "-", "amber"),
    ("m4.enron_overall", 0.649, "-", "red"),
    # M4 topics: required for green, never red
    ("m4.topics.hybrid_ndcg", 0.6, "amber", "amber"),  # 0.6 vs best 0.7: > 5% worse
    ("m4.topics.best_single_ndcg", 0.05, "green", "green"),
    # M5 and M7
    ("m5.pass", False, "amber", "amber"),
    ("m7.pass", False, "red", "red"),
    # M8 loading (final only): green <= 4 h and <= $5, amber to 24 h / $15, red above
    ("m8.load_hours_500k", 4.0, "-", "green"),
    ("m8.load_hours_500k", 4.01, "-", "amber"),
    ("m8.load_hours_500k", 24.0, "-", "amber"),
    ("m8.load_hours_500k", 24.01, "-", "red"),
    ("m8.load_usd_500k", 5.0, "-", "green"),
    ("m8.load_usd_500k", 5.01, "-", "amber"),
    ("m8.load_usd_500k", 15.0, "-", "amber"),
    ("m8.load_usd_500k", 15.01, "-", "red"),
]


@pytest.mark.parametrize("path,value,stage1,final", EDGES)
def test_band_edges(path, value, stage1, final):
    s1 = with_(path, value, stage1_summary()) if not path.startswith(("m8", "m4.enron")) else None
    if path == "m2.restrictive_recall":
        s1 = None
    if s1 is not None:
        v = stage1_verdict(s1)
        assert v.colour == stage1, (v.reasons, v.checks)
    v = final_verdict(with_(path, value))
    assert v.colour == final, v.reasons


def test_stage1_ignores_final_only_marks():
    s = stage1_summary()
    s["m2"]["restrictive_recall"] = 0.5
    s["m4"]["enron_overall"] = 0.1
    s["m8"] = {"load_hours_500k": 100, "load_usd_500k": 100}
    assert stage1_verdict(s).colour == "green"


@pytest.mark.parametrize("hybrid,best,colour", [(0.6, 0.63, "green"), (0.61, 0.65, "amber")])
def test_topics_within_five_percent_of_best(hybrid, best, colour):
    s = with_("m4.topics.best_single_ndcg", best, with_("m4.topics.hybrid_ndcg", hybrid))
    assert final_verdict(s).colour == colour


@pytest.mark.parametrize("hybrid,colour", [(0.6, "green"), (0.599, "amber")])
def test_topics_absolute_mark(hybrid, colour):
    s = with_("m4.topics.best_single_ndcg", hybrid, with_("m4.topics.hybrid_ndcg", hybrid))
    assert final_verdict(s).colour == colour


def test_topics_never_red():
    s = with_("m4.topics.best_single_ndcg", 0.9, with_("m4.topics.hybrid_ndcg", 0.01))
    assert stage1_verdict(s).colour == "amber"
    assert final_verdict(s).colour == "amber"


def test_topics_required_for_green_unless_cut_or_indicative():
    assert final_verdict(with_("m4.topics", DELETE)).colour == "amber"
    s = with_("m4.topics", {"cut": True})
    assert final_verdict(s).colour == "green"
    s = with_("m4.topics", {"hybrid_ndcg": 0.1, "best_single_ndcg": 0.9, "indicative_only": True})
    assert stage1_verdict(s).colour == "green"


@pytest.mark.parametrize("over,colour", [(0, "amber"), (1, "amber"), (2, "red"), (3, "red")])
def test_cold_red_needs_two_probes_over_3s(over, colour):
    s = with_("m1.cold_over_3s", over, with_("m1.cold_p95_e2e", 3.4))
    assert stage1_verdict(s).colour == colour
    assert final_verdict(s).colour == colour


def test_missing_measure_is_not_green():
    for path in ("m5", "m7", "m1.cold_p95_e2e", "m2.person_ok", "m8", "m4.enron_overall"):
        v = final_verdict(with_(path, DELETE))
        assert v.colour == "amber", path
        assert any("Re-measure" in f for f in v.followups)


# Every amber reason has its follow-up.
FOLLOWUPS = [
    ("m3.codes", 0.5, "design (but don't build) E"),
    ("m4.styles.codes", 0.5, "design (but don't build) E"),
    ("m3.rare_word", 0.8, "own fusion"),
    ("m4.styles.keyword", 0.8, "own fusion"),
    ("m4.styles.sender", 0.8, "own fusion"),
    ("m4.styles.filters", 0.8, "own fusion"),
    ("m4.overall", 0.7, "own fusion"),
    ("m4.enron_overall", 0.7, "own fusion"),
    ("m4.topics.hybrid_ndcg", 0.3, "owner judge"),
    ("m1.warm_p95_e2e", 1.5, "Latency headroom"),
    ("m1.warm_p50_s3v", 0.5, "Latency headroom"),
    ("m1.cold_p95_e2e", 2.5, "Latency headroom"),
    ("m1.topk1000_p95", 2.0, "Latency headroom"),
    ("m1.topk1000_p95", 3.01, "top 100"),
    ("m8.load_hours_500k", 10, "Loading headroom"),
    ("m8.load_usd_500k", 10, "Loading headroom"),
    ("m5.pass", False, "highlighter"),
    ("m2.text_filter_recall", 0.9, "over-fetch"),
    ("m2.limits_ok", False, "split"),
    ("m2.person_ok", False, "split"),
]


@pytest.mark.parametrize("path,value,text", FOLLOWUPS)
def test_amber_reason_has_followup(path, value, text):
    v = final_verdict(with_(path, value))
    assert v.colour == "amber", v.reasons
    assert any(text in f for f in v.followups), v.followups


def test_top_k_limit_only_over_3s():
    v = final_verdict(with_("m1.topk1000_p95", 2.0))
    assert not any("top 100" in f for f in v.followups)


def test_red_lists_every_red_reason():
    s = with_("m7.pass", False, with_("m2.precision", 0.9))
    v = final_verdict(s)
    assert v.colour == "red" and len(v.reasons) == 2


def test_m5_fail_with_independent_red_is_red():
    assert final_verdict(with_("m5.pass", False, with_("m7.pass", False))).colour == "red"


def test_final_takes_m5_from_stage1_when_step_lacks_it():
    s2 = with_("m5", DELETE)
    assert final_verdict(s2, stage1=stage1_summary()).colour == "green"
    assert final_verdict(s2, stage1=with_("m5.pass", False, stage1_summary())).colour == "amber"
    assert final_verdict(s2).colour == "amber"  # not measured anywhere


def test_loading_marks_live_in_one_config_place(monkeypatch):
    s = with_("m8.load_hours_500k", 6.0)
    assert final_verdict(s).colour == "amber"
    monkeypatch.setitem(config.LOADING_MARKS, "green_hours", 8)
    assert final_verdict(s).colour == "green"


def test_no_external_baseline_in_checks():
    labels = " ".join(c.label for c in final_verdict(green_summary()).checks)
    assert "FTS" not in labels and "SQLite" not in labels


# --- near-miss top-ups ---


def test_topup_styles_within_five_points():
    styles = {"keyword": 0.93, "codes": 0.95, "paraphrase": 0.66, "meaning": 0.5}
    assert topup_styles(styles) == ["keyword", "paraphrase"]


def test_topup_m3_classes():
    classes = {
        "rare_word": 0.78,  # within 5 of 75%
        "phrase": 0.84,  # within 5 of 80%
        "codes": 0.95,  # 10 over
        "email": 0.80,  # exactly 5 under 85%
        "stemming": 0.84,  # 6 under
        "non_english": 0.70,
    }
    assert topup_m3_classes(classes) == ["rare_word", "phrase", "email", "non_english"]
    assert topup_m3_classes({"rare_word": 0.85}) == ["rare_word"]  # within 5 of 90%
    assert topup_m3_classes({"rare_word": 0.83}) == []


@pytest.mark.parametrize(
    "value,top_up",
    [
        (0.99, False),
        (0.98, True),
        (0.95, True),
        (0.92, True),
        (0.91, False),
        (0.88, True),
        (0.82, True),
        (0.81, False),
        (None, False),
    ],
)
def test_topup_text_filter(value, top_up):
    assert topup_text_filter(value) is top_up


# --- stage 2 step A ---


def test_adverse_trends_none_when_unchanged():
    s1 = green_summary()
    assert adverse_trends(s1, copy.deepcopy(s1)) == []


def test_adverse_trend_per_shape_warm_p95():
    s1 = green_summary()
    assert adverse_trends(s1, with_("m1.shapes.1-text.e2e_p95", 0.75)) == []  # +50% exactly
    assert any("1-text" in t for t in adverse_trends(s1, with_("m1.shapes.1-text.e2e_p95", 0.76)))


def test_adverse_trend_top_k():
    s1 = green_summary()
    assert adverse_trends(s1, with_("m1.topk1000_p95", 1.5)) == []
    assert any("top-K" in t for t in adverse_trends(s1, with_("m1.topk1000_p95", 1.51)))


def test_adverse_trend_m3_and_m4():
    s1 = green_summary()
    assert adverse_trends(s1, with_("m3.phrase", 0.80)) == []  # 5 points exactly
    assert adverse_trends(s1, with_("m3.phrase", 0.799))
    assert adverse_trends(s1, with_("m4.overall", 0.83)) == []
    assert adverse_trends(s1, with_("m4.overall", 0.829))
    assert adverse_trends(s1, with_("m4.styles.sender", 0.80)) == []
    assert adverse_trends(s1, with_("m4.styles.sender", 0.799))


def test_adverse_trend_synthetic_ignores_semantic_drop():
    s1 = green_summary()
    s2 = with_("m4.styles.paraphrase", 0.5)
    s2["m4"]["overall"] = 0.8
    assert adverse_trends(s1, s2, synthetic=False)
    assert adverse_trends(s1, s2, synthetic=True) == []


def synthetic_step(**styles):
    s = green_summary()
    s["vectors"] = "synthetic"
    s["m4"]["styles"].update(styles)
    return sync_modes(s)


S1 = stage1_summary()
STEP_A = [
    ("green, no trend", green_summary(), False, "stop"),
    ("green, trend", with_("m1.shapes.3-hybrid.e2e_p95", 1.21), False, "run-step-b"),
    ("red", with_("m7.pass", False), False, "decide-now"),
    ("amber latency", with_("m1.warm_p95_e2e", 1.5), False, "run-step-b"),
    ("amber loading", with_("m8.load_hours_500k", 6), False, "run-step-b"),
    ("amber narrow class", with_("m3.codes", 0.5), False, "run-step-b"),
    ("amber highlighting only", with_("m5.pass", False), False, "decide-now"),
    ("amber limits only", with_("m2.limits_ok", False), False, "decide-now"),
    (
        "amber limits and a trend",
        with_("m2.limits_ok", False, with_("m1.shapes.3-hybrid.e2e_p95", 1.21)),
        False,
        "run-step-b",
    ),
    ("synthetic ranking drop", synthetic_step(keyword=0.8), True, "confirm-real"),
    (
        "synthetic red outside ranking",
        with_("m7.pass", False, synthetic_step()),
        True,
        "decide-now",
    ),
]


@pytest.mark.parametrize("name,s2a,synthetic,want", STEP_A, ids=[r[0] for r in STEP_A])
def test_stage2a_decision(name, s2a, synthetic, want):
    assert stage2a_decision(S1, s2a, synthetic=synthetic) == want


# --- synthetic vectors can't decide quality on their own ---


def test_combine_synthetic_takes_semantic_styles_and_topics_from_stage1():
    s1 = stage1_summary()
    s1["m4"]["topics"]["hybrid_ndcg"] = 0.66
    s2 = synthetic_step(paraphrase=0.2, meaning=0.1, keyword=0.92)
    s2["m4"]["topics"]["hybrid_ndcg"] = 0.1
    c = combine_synthetic(s1, s2)
    st = c["m4"]["styles"]
    assert st["paraphrase"] == 0.8 and st["meaning"] == 0.8
    assert st["keyword"] == 0.92
    assert c["m4"]["overall"] == pytest.approx(sum(st.values()) / 6)
    assert c["m4"]["synthetic_recorded"]["paraphrase"] == 0.2
    assert c["m4"]["topics"]["hybrid_ndcg"] == 0.66
    assert c["m4"]["synthetic_recorded"]["topics"]["hybrid_ndcg"] == 0.1
    assert s2["m4"]["styles"]["paraphrase"] == 0.2  # input untouched


KEYWORD_LIKE = ("keyword", "codes", "filters", "sender")
SEMANTIC = ("paraphrase", "meaning")


def per_mode(s, hybrid, fusion):
    """Per-mode style scores, with per-style figures the better of the two."""
    s["m4"]["styles_by_mode"] = {"hybrid": dict(hybrid), "fusion": dict(fusion)}
    s["m4"]["styles"].update({k: max(hybrid[k], fusion[k]) for k in hybrid})
    return s


def test_combine_synthetic_never_mixes_modes_per_style():
    # Hybrid answers keyword and codes plus stage 1's meaning; fusion answers
    # filters and sender plus stage 1's paraphrase. Either mode alone is 60%;
    # the per-style best would be 90%, a false green.
    s1 = per_mode(
        stage1_summary(),
        {"paraphrase": 0.5, "meaning": 0.7},
        {"paraphrase": 0.7, "meaning": 0.5},
    )
    s2 = per_mode(
        synthetic_step(),
        {"keyword": 1.0, "codes": 1.0, "filters": 0.2, "sender": 0.2},
        {"keyword": 0.2, "codes": 0.2, "filters": 1.0, "sender": 1.0},
    )
    c = combine_synthetic(s1, s2)
    assert c["m4"]["overall"] == pytest.approx(0.6)
    assert c["m4"]["styles"]["keyword"] == 1.0  # per-style marks keep the best
    assert c["m4"]["styles"]["paraphrase"] == 0.7
    assert final_verdict(s2, stage1=s1).colour != "green"


def test_combine_synthetic_without_per_mode_scores_is_unmeasured():
    # An older checkpoint has only the per-style best: overall can't be told
    # without mixing modes, so it is not measured, never inflated.
    s1 = stage1_summary()
    del s1["m4"]["styles_by_mode"]
    c = combine_synthetic(s1, synthetic_step())
    assert c["m4"]["overall"] is None
    assert any("overall" in w for w in c["warnings"])
    s2 = synthetic_step()
    del s2["m4"]["styles_by_mode"]
    assert combine_synthetic(stage1_summary(), s2)["m4"]["overall"] is None


scores = st.floats(min_value=0.0, max_value=1.0)


@given(
    s1_modes=st.lists(st.lists(scores, min_size=2, max_size=2), min_size=2, max_size=2),
    s2_modes=st.lists(st.lists(scores, min_size=4, max_size=4), min_size=2, max_size=2),
)
def test_combined_overall_never_exceeds_the_best_single_mode(s1_modes, s2_modes):
    s1 = per_mode(stage1_summary(), *[dict(zip(SEMANTIC, m, strict=True)) for m in s1_modes])
    s2 = per_mode(synthetic_step(), *[dict(zip(KEYWORD_LIKE, m, strict=True)) for m in s2_modes])
    c = combine_synthetic(s1, s2)
    overalls = [(sum(a) + sum(b)) / 6 for a, b in zip(s2_modes, s1_modes, strict=True)]
    assert c["m4"]["overall"] <= max(overalls) + 1e-9
    assert c["m4"]["overall"] == pytest.approx(max(overalls))


def test_synthetic_semantic_drop_alone_stays_green():
    v = final_verdict(synthetic_step(paraphrase=0.2, meaning=0.1), stage1=stage1_summary())
    assert v.colour == "green", v.reasons


def test_synthetic_checks_record_vector_mode():
    v = final_verdict(synthetic_step(), stage1=stage1_summary())
    by_label = {c.label: c.vectors for c in v.checks}
    assert by_label["M4 paraphrase (hybrid success@10)"].startswith("real")
    assert "stage1" in by_label["M4 paraphrase (hybrid success@10)"]
    assert by_label["M4 keyword (hybrid success@10)"].startswith("synthetic")
    assert by_label["M3 rare word"].startswith("synthetic")


def test_real_checks_record_vector_mode_and_index():
    v = final_verdict(green_summary())
    assert all(c.vectors == "real, spike-main, stage2a" for c in v.checks if c.label != "M5 pass")


def test_synthetic_ranking_drop_needs_real_confirmation():
    v = final_verdict(synthetic_step(keyword=0.80), stage1=stage1_summary())
    assert v.colour == "pending"
    assert any("make spike-confirm STEP=a" in f for f in v.followups)


def test_synthetic_step_b_confirmation_names_step_b():
    s2 = synthetic_step(keyword=0.80)
    s2["stage"] = "stage2b"
    v = final_verdict(s2, stage1=stage1_summary())
    assert any("STEP=b" in f for f in v.followups)


def test_synthetic_ranking_red_needs_real_confirmation():
    s2 = synthetic_step(keyword=0.3, codes=0.3, filters=0.3, sender=0.3)
    assert final_verdict(s2, stage1=stage1_summary()).colour == "pending"


def test_synthetic_no_confirmation_when_stage1_already_in_that_band():
    s1 = with_("m4.styles.keyword", 0.85, stage1_summary())
    v = final_verdict(synthetic_step(keyword=0.84), stage1=s1)
    assert v.colour == "amber", v.reasons


def test_synthetic_non_ranking_red_still_red():
    s2 = with_("m2.precision", 0.9, synthetic_step(keyword=0.5))
    assert final_verdict(s2, stage1=stage1_summary()).colour == "red"


def test_synthetic_enron_failure_needs_real_confirmation():
    # Text-only Enron scoring at a synthetic step stands in for hybrid: a
    # failure there needs the real-embedding confirmation, never red at once.
    s2 = with_("m4.enron_overall", 0.6, synthetic_step())
    v = final_verdict(s2, stage1=stage1_summary())
    assert v.colour == "pending", v.reasons
    assert any("make spike-confirm STEP=a" in f for f in v.followups)


def _low_keyword_like(value):
    return {f"m4.styles.{k}": value for k in ("keyword", "codes", "filters", "sender")}


# Every ranking mark: (name, failing values, colour on a real step).
# A synthetic step's failure on a mark it measures with synthetic vectors is
# pending; on a mark it takes from real stage 1 it is recorded only (green).
RANKING_MARKS = [
    ("keyword", {"m4.styles.keyword": 0.8}, "amber", "pending"),
    ("codes", {"m4.styles.codes": 0.8}, "amber", "pending"),
    ("filters", {"m4.styles.filters": 0.8}, "amber", "pending"),
    ("sender", {"m4.styles.sender": 0.8}, "amber", "pending"),
    ("overall amber", {"m4.overall": 0.7, **_low_keyword_like(0.75)}, "amber", "pending"),
    ("overall red", {"m4.overall": 0.6, **_low_keyword_like(0.5)}, "red", "pending"),
    ("enron amber", {"m4.enron_overall": 0.7}, "amber", "pending"),
    ("enron red", {"m4.enron_overall": 0.6}, "red", "pending"),
    ("paraphrase", {"m4.styles.paraphrase": 0.6}, "red", "green"),
    ("meaning", {"m4.styles.meaning": 0.6}, "red", "green"),
    ("topics mean", {"m4.topics.hybrid_ndcg": 0.5}, "amber", "green"),
    ("topics vs best", {"m4.topics.best_single_ndcg": 0.8}, "amber", "green"),
]


@pytest.mark.parametrize(
    "name,values,real,synthetic", RANKING_MARKS, ids=[r[0] for r in RANKING_MARKS]
)
def test_every_ranking_mark_real_bands_and_synthetic_confirmation(name, values, real, synthetic):
    s = green_summary()
    for path, value in values.items():
        s = with_(path, value, s)
    sync_modes(s)
    assert final_verdict(s).colour == real
    s["vectors"] = "synthetic"
    v = final_verdict(s, stage1=stage1_summary())
    assert v.colour == synthetic, v.reasons
    if synthetic == "pending":
        assert any("make spike-confirm" in f for f in v.followups)


@pytest.mark.parametrize(
    "vd,colour",
    [
        ({"warm_p95_e2e": 0.95}, "green"),  # under 80% of 1.2 s
        ({"warm_p95_e2e": 0.97}, "pending"),  # within 20% of 1.2 s
        ({"warm_p95_e2e": 2.3}, "pending"),  # within 20% of 2 s
        ({"warm_p95_e2e": 3.0}, "red"),  # far over: decides
        ({"cold_p95_e2e": 1.61}, "pending"),
        ({"warm_p50_s3v": 0.33}, "pending"),
        ({"topk1000_p95": 1.3}, "pending"),
    ],
)
def test_synthetic_vector_latency_near_threshold_needs_confirmation(vd, colour):
    s2 = synthetic_step()
    base = {"warm_p50_s3v": 0.2, "warm_p95_e2e": 0.8, "cold_p95_e2e": 1.5, "topk1000_p95": 1.0}
    s2["m1"]["vector_dependent"] = dict(base, **vd)
    s2["m1"].update({k: max(s2["m1"][k], v) for k, v in vd.items()})
    if vd.get("warm_p95_e2e", 0) > 2:
        s2["m1"]["cold_over_3s"] = 0
    assert final_verdict(s2, stage1=stage1_summary()).colour == colour


def test_synthetic_text_only_latency_decides_as_measured():
    s2 = synthetic_step()
    s2["m1"]["warm_p95_e2e"] = 1.0  # a text shape near 1.2 s
    s2["m1"]["vector_dependent"] = {"warm_p95_e2e": 0.5}
    assert final_verdict(s2, stage1=stage1_summary()).colour == "green"


def _lat(stat, shape, value, vd):
    return {"stat": stat, "shape": shape, "value": value, "vector_dependent": vd}


def latency_step(measurements, cold_over=0):
    """A synthetic step whose M1 aggregates are the maxima of per-shape measurements."""
    s = synthetic_step()
    m1 = s["m1"]
    m1["measurements"] = measurements
    for stat in ("warm_p50_s3v", "warm_p95_e2e", "cold_p95_e2e", "topk1000_p95"):
        vals = [m["value"] for m in measurements if m["stat"] == stat]
        if vals:
            m1[stat] = max(vals)
    m1["cold_over_3s"] = cold_over
    return s


TEXT_P95 = "warm_p95_e2e", "1-text"
HYB_P95 = "warm_p95_e2e", "3-hybrid"
HYB_P50 = "warm_p50_s3v", "3-hybrid"
COLD = "cold_p95_e2e", "cold"

# Only a failing measurement that depends on vectors (and ran with synthetic
# ones) can defer to the confirmation; a text-only red decides as measured.
LATENCY_MIXES = [
    (
        "text red, vector p50 near",
        [_lat(*TEXT_P95, 3.0, False), _lat(*HYB_P50, 0.35, True)],
        0,
        "red",
    ),
    (
        "text red, vector p95 near",
        [_lat(*TEXT_P95, 3.0, False), _lat(*HYB_P95, 2.3, True)],
        0,
        "red",
    ),
    ("text red, vector green", [_lat(*TEXT_P95, 3.0, False), _lat(*HYB_P95, 0.5, True)], 0, "red"),
    (
        "vector red near, text green",
        [_lat(*TEXT_P95, 0.5, False), _lat(*HYB_P95, 2.3, True)],
        0,
        "pending",
    ),
    (
        "vector red far, text green",
        [_lat(*TEXT_P95, 0.5, False), _lat(*HYB_P95, 3.0, True)],
        0,
        "red",
    ),
    (
        "vector red near, other vector red far",
        [_lat(*HYB_P95, 2.3, True), _lat("warm_p95_e2e", "4-hybrid-date-person", 3.0, True)],
        0,
        "red",
    ),
    ("text near miss only", [_lat(*TEXT_P95, 1.0, False), _lat(*HYB_P95, 0.5, True)], 0, "green"),
    (
        "text amber, vector green",
        [_lat(*TEXT_P95, 1.5, False), _lat(*HYB_P95, 0.5, True)],
        0,
        "amber",
    ),
    (
        "text amber, vector p50 near",
        [_lat(*TEXT_P95, 1.5, False), _lat(*HYB_P50, 0.35, True)],
        0,
        "pending",
    ),
    (
        "vector p95 near green",
        [_lat(*TEXT_P95, 0.5, False), _lat(*HYB_P95, 1.0, True)],
        0,
        "pending",
    ),
    (
        "cold red near, text green",
        [_lat(*TEXT_P95, 0.5, False), _lat(*COLD, 3.2, True)],
        2,
        "pending",
    ),
    ("cold red far", [_lat(*TEXT_P95, 0.5, False), _lat(*COLD, 4.0, True)], 2, "red"),
    ("cold red near, text red", [_lat(*TEXT_P95, 2.5, False), _lat(*COLD, 3.2, True)], 2, "red"),
    (
        "text restrictive red, cold near",
        [_lat("warm_p95_e2e", "8-text-restrictive", 2.6, False), _lat(*COLD, 1.7, True)],
        0,
        "red",
    ),
]


@pytest.mark.parametrize(
    "name,measurements,cold_over,colour", LATENCY_MIXES, ids=[r[0] for r in LATENCY_MIXES]
)
def test_synthetic_latency_defers_only_vector_dependent_failures(
    name, measurements, cold_over, colour
):
    v = final_verdict(latency_step(measurements, cold_over), stage1=stage1_summary())
    assert v.colour == colour, v.reasons


def test_synthetic_text_only_red_names_the_text_shape():
    s2 = latency_step([_lat(*TEXT_P95, 3.0, False), _lat(*HYB_P50, 0.35, True)])
    v = final_verdict(s2, stage1=stage1_summary())
    assert v.colour == "red"
    assert any("1-text" in r for r in v.reasons), v.reasons


def test_synthetic_near_reason_names_the_vector_shape():
    s2 = latency_step([_lat(*TEXT_P95, 0.5, False), _lat(*HYB_P95, 2.3, True)])
    v = final_verdict(s2, stage1=stage1_summary())
    assert any("3-hybrid" in r for r in v.reasons), v.reasons


def test_real_step_latency_never_pending():
    s = latency_step([_lat(*TEXT_P95, 0.5, False), _lat(*HYB_P95, 2.3, True)])
    s["vectors"] = "real"
    assert final_verdict(s).colour == "red"


def test_synthetic_without_stage1_is_an_error():
    with pytest.raises(ValueError):
        final_verdict(synthetic_step())


# --- report rendering ---


def test_render_report_has_verdict_marks_and_vectors():
    s = with_("m3.codes", 0.7, stage1_summary())
    md = render_report("stage1", s, stage1_verdict(s))
    assert "# Search spike results: stage1" in md
    assert "**Verdict: AMBER**" in md
    assert "| M3 codes | ≥ 85% | 70.0% | no | real, spike-main, stage1 |" in md
    assert "Follow-ups" in md


def test_render_report_shows_chunks_and_collapse_rates():
    s = stage1_summary()
    s["scheme"] = "chunks1-slice-4000-2-fixed-subj"
    s["m8"] = dict(s.get("m8") or {})
    s["m8"].update(
        chunks_per_message={"mean": 2.5, "p50": 2, "p95": 6, "max": 40},
        tokens_per_message={"mean": 2100.0, "p50": 900, "p95": 7000, "max": 90000},
        vectors_per_message=3.5,
        vectors_500k=1_750_000,
    )
    s["m1"] = dict(s["m1"])
    s["m1"]["collapse"] = {"searches": 100, "requeried_rate": 0.04, "short_rate": 0.0}
    s["m1"]["collapse_topk1000"] = {"searches": 50, "short_rate": 0.9}
    s["m1"]["collapse_topk100"] = {"searches": 50, "short_rate": 0.1}
    s["m1"]["topk1000_messages_p50"] = 410
    md = render_report("stage1", s, stage1_verdict(s))
    assert "Chunk settings: chunks1-slice-4000-2-fixed-subj." in md
    assert "mean 2.50, p50 2, p95 6, max 40" in md
    assert "about 1,750,000 vectors" in md
    assert "queried again to fill 10 messages: 4.0%; still short: 0.0%" in md
    assert "short of 1,000 messages: 90.0% (median 410 messages)" in md
    assert "short of 100 messages: 10.0%" in md


def test_render_report_without_chunk_figures_has_no_chunk_section():
    s = stage1_summary()
    assert "## Chunked vectors" not in render_report("stage1", s, stage1_verdict(s))


def test_render_report_missing_measure_is_shown_not_hidden():
    s = with_("m5", DELETE, stage1_summary())
    v = stage1_verdict(s)
    assert v.colour == "amber"
    assert "not measured" in render_report("stage1", s, v)


def test_render_report_gives_import_planning_figure():
    s = green_summary()
    s["m8"]["planning"] = {"hours": 42.0, "usd": 20.0, "tokens_per_message": 1500}
    md = render_report("stage2a", s, final_verdict(s))
    assert "Import-planning figure" in md and "42.0 h" in md


# --- M8: loading judged, embedding reported ---


def test_project_500k_splits_loading_and_embedding():
    p = project_500k(
        loaded=100_000,
        load_seconds=3600,
        load_usd=0.25,
        tokens_per_message=500,
        embed_tokens_per_min=280_000,
    )
    assert p["load_hours"] == pytest.approx(5.0)
    assert p["load_usd"] == pytest.approx(1.25)
    assert p["embed_hours"] == pytest.approx(500 * 500_000 / 280_000 / 60)
    assert p["usd"] == pytest.approx(1.25 + 500 * 500_000 / 1e6 * 0.026)
    assert p["hours"] == pytest.approx(p["load_hours"] + p["embed_hours"])


def test_project_500k_caps_embedding_rate_at_quota():
    p = project_500k(
        loaded=1000, load_seconds=1, load_usd=0, tokens_per_message=600, embed_tokens_per_min=9e5
    )
    assert p["embed_tokens_per_min"] == 300_000


STAGE1_M8 = {
    "loaded": 17_700,
    "load_seconds": 600,
    "load_usd": 0.05,
    "embed_tokens": 25_000_000,
    "embed_chars": 100_000_000,
    "embed_seconds": 6000,
    "added_messages": 16_700,
    "added_chars": 100_000_000,
}


def test_import_projection_real_step_uses_personal_tokens_per_message():
    step = {
        "loaded": 100_000,
        "load_seconds": 3600,
        "load_usd": 0.25,
        "embed_tokens": 50_000_000,
        "embed_chars": 200_000_000,
        "embed_seconds": 12_000,
        "added_messages": 100_000,
        "added_chars": 200_000_000,
    }
    p = import_projection(STAGE1_M8, step, synthetic=False)
    assert p["load_hours_500k"] == pytest.approx(5.0)
    assert p["load_usd_500k"] == pytest.approx(1.25)
    s1_tpm = 25_000_000 / 16_700
    assert p["planning"]["tokens_per_message"] == pytest.approx(s1_tpm)
    assert p["planning"]["embed_tokens_per_min"] == pytest.approx(250_000)  # the step's rate
    assert p["planning_step_tokens"]["tokens_per_message"] == pytest.approx(500)


def test_import_projection_synthetic_step():
    step = {
        "loaded": 100_000,
        "load_seconds": 7200,
        "load_usd": 0.25,
        "embed_tokens": 0,
        "embed_chars": 200_000_000,
        "embed_seconds": 10,
        "added_messages": 100_000,
        "added_chars": 200_000_000,
    }
    p = import_projection(STAGE1_M8, step, synthetic=True)
    assert p["load_hours_500k"] == pytest.approx(10.0)  # measured loading decides
    assert p["planning"]["embed_tokens_per_min"] == pytest.approx(250_000)  # stage 1's
    assert p["planning"]["hours"] > 40
    # added messages counted locally: 2,000 chars a message at 0.25 tokens a char
    assert p["planning_step_tokens"]["tokens_per_message"] == pytest.approx(500)


def test_render_report_shows_strict_beside_cluster_accepted():
    s = green_summary()
    s["m4"]["strict"] = {"styles": {"keyword": 0.9}, "overall": 0.8}
    md = render_report("stage2a", s, final_verdict(s))
    assert "strict beside cluster-accepted" in md
    assert "| keyword | 90.0% | 95.0% |" in md


def test_missing_enron_mark_is_listed_not_dropped():
    v = final_verdict(with_("m4.enron_overall", DELETE))
    enron = [c for c in v.checks if c.path == "m4.enron_overall"]
    assert enron and enron[0].met is None


def test_report_warns_loudly_about_unmeasured_marks():
    s = with_("m4.enron_overall", DELETE)
    s["warnings"] = ["Enron known-item queries are missing"]
    md = render_report("confirm-b", s, final_verdict(s))
    head = md.split("| Measure |")[0]
    assert "WARNING" in head
    assert "Enron known-item queries are missing" in head
    assert "M4 Enron known-item overall" in head
    assert "WARNING" not in render_report(
        "stage2a", green_summary(), final_verdict(green_summary())
    )
