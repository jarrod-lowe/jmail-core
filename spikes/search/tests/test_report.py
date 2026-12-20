"""Decision rule (SEARCH-SPIKE.md section 6) and report rendering."""

import copy

import pytest

from searchspike.report import (
    adverse_trends,
    combine_synthetic,
    final_verdict,
    render_report,
    stage1_verdict,
    stage2a_decision,
    topup_styles,
)


def green_summary():
    return {
        "m1": {"warm_p50_s3v": 0.2, "warm_p95_e2e": 0.8, "cold_p95_e2e": 1.5, "topk1000_p95": 1.0},
        "m2": {
            "precision": 1.0,
            "selective_recall": 1.0,
            "restrictive_recall": 1.0,
            "text_filter_recall": 0.98,
            "limits_ok": True,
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
            "fts_styles": {
                "keyword": 0.95,
                "codes": 0.9,
                "filters": 0.95,
                "sender": 0.9,
                "paraphrase": 0.4,
                "meaning": 0.3,
            },
            "overall": 0.88,
            "fts_overall": 0.75,
            "topics": {
                "hybrid_ndcg": 0.7,
                "fts_ndcg": 0.65,
                "best_single_ndcg": 0.7,
                "indicative_only": False,
            },
            "enron_overall": 0.85,
            "fts_corpus_count": 17685,
            "fts_ok": True,
        },
        "corpus_count": 17685,
        "m5": {"pass": True},
        "m7": {"pass": True},
        "m8": {"hours_500k": 15, "usd_500k": 10},
    }


def with_(path, value, base=None):
    s = copy.deepcopy(base or green_summary())
    node = s
    *head, last = path.split(".")
    for p in head:
        node = node[p]
    node[last] = value
    return s


def test_all_green():
    assert stage1_verdict(green_summary()).colour == "green"
    assert final_verdict(green_summary()).colour == "green"


@pytest.mark.parametrize(
    "path,value",
    [
        ("m2.precision", 0.99),
        ("m2.selective_recall", 0.95),
        ("m3.rare_word", 0.74),
        ("m4.overall", 0.64),
        ("m4.fts_overall", 0.88 + 0.16),
        ("m7.pass", False),
        ("m1.warm_p95_e2e", 2.01),
        ("m1.cold_p95_e2e", 3.01),
    ],
)
def test_stage1_red(path, value):
    v = stage1_verdict(with_(path, value))
    assert v.colour == "red", v.reasons


@pytest.mark.parametrize(
    "path,value",
    [("m2.restrictive_recall", 0.99), ("m8.hours_500k", 73), ("m8.usd_500k", 31)],
)
def test_final_red_extra(path, value):
    assert final_verdict(with_(path, value)).colour == "red"


@pytest.mark.parametrize("warm,cold", [(1.21, 1.5), (2.0, 1.5), (0.8, 2.01), (0.8, 3.0)])
def test_latency_headroom_band_is_amber(warm, cold):
    s = with_("m1.cold_p95_e2e", cold, with_("m1.warm_p95_e2e", warm))
    for fn in (stage1_verdict, final_verdict):
        v = fn(s)
        assert v.colour == "amber", v.reasons
        assert any("headroom" in f.lower() for f in v.followups)


@pytest.mark.parametrize("hours,usd", [(24, 10), (72, 10), (15, 15), (15, 30)])
def test_ingestion_headroom_band_is_amber(hours, usd):
    s = with_("m8.usd_500k", usd, with_("m8.hours_500k", hours))
    v = final_verdict(s)
    assert v.colour == "amber", v.reasons
    assert any("multi-day" in f for f in v.followups)


def test_narrow_class_is_amber_with_design_followup():
    v = final_verdict(with_("m3.codes", 0.7))
    assert v.colour == "amber"
    assert any("design (but don't build) E" in f for f in v.followups)


def test_topics_alone_amber():
    s = with_("m4.topics.hybrid_ndcg", 0.5)
    assert stage1_verdict(s).colour == "amber"


def test_indicative_topics_ignored():
    s = with_(
        "m4.topics",
        {"hybrid_ndcg": 0.1, "fts_ndcg": 0.9, "best_single_ndcg": 0.9, "indicative_only": True},
    )
    assert stage1_verdict(s).colour == "green"


def test_catch_all_anything_not_green_or_red_is_amber():
    # Paraphrase below its mark is not in the amber list explicitly, nor red.
    v = stage1_verdict(with_("m4.styles.paraphrase", 0.6))
    assert v.colour == "amber"
    v = stage1_verdict(with_("m5.pass", False))
    assert v.colour == "amber"
    v = final_verdict(with_("m4.enron_overall", 0.7))
    assert v.colour == "amber"


def test_fts_gap_on_keyword_style_blocks_green():
    s = with_("m4.fts_styles.codes", 0.96)
    assert stage1_verdict(s).colour == "amber"


def test_topup_styles_within_five_points():
    styles = {"keyword": 0.93, "codes": 0.95, "paraphrase": 0.66, "meaning": 0.5}
    assert topup_styles(styles) == ["keyword", "paraphrase"]


def test_adverse_trends():
    s1 = green_summary()
    assert adverse_trends(s1, copy.deepcopy(s1)) == []
    s2 = with_("m1.warm_p95_e2e", 0.8 * 1.51)
    assert any("warm p95" in t for t in adverse_trends(s1, s2))
    s2 = with_("m3.phrase", 0.79)
    assert any("phrase" in t for t in adverse_trends(s1, s2))
    s2 = with_("m4.styles.paraphrase", 0.69)
    assert adverse_trends(s1, s2, synthetic=False)
    assert adverse_trends(s1, s2, synthetic=True) == []


def test_stage2a_decision():
    s1 = green_summary()
    assert stage2a_decision(s1, copy.deepcopy(s1)) == "stop"
    s2 = with_("m1.warm_p95_e2e", 1.15)  # +44% on 0.8, within marks: no trend
    assert stage2a_decision(s1, s2) == "stop"
    s1_fast = with_("m1.warm_p95_e2e", 0.7)
    assert stage2a_decision(s1_fast, with_("m1.warm_p95_e2e", 1.19)) == "run-step-b"
    assert stage2a_decision(s1, with_("m3.rare_word", 0.5)) == "decide-now"


def test_render_report_has_verdict_and_marks():
    s = with_("m3.codes", 0.7)
    md = render_report("stage1", s, stage1_verdict(s))
    assert "# Search spike results: stage1" in md
    assert "**Verdict: AMBER**" in md
    assert "| M3 codes | ≥ 85% | 70.0% | no |" in md
    assert "Follow-ups" in md


def test_render_report_missing_measure_is_shown_not_hidden():
    s = green_summary()
    del s["m5"]
    v = stage1_verdict(s)
    assert v.colour == "amber"
    assert "not measured" in render_report("stage1", s, v)


# --- FTS5 on exactly the corpus S3 Vectors holds (plan, M4 FTS5 baseline) ---


@pytest.mark.parametrize(
    "path,value",
    [("m4.fts_ok", False), ("m4.fts_corpus_count", 17685 - 1), ("m4.fts_corpus_count", None)],
)
def test_fts_relative_marks_void_and_verdict_waits(path, value):
    s = with_(path, value)
    for fn in (stage1_verdict, final_verdict):
        v = fn(s)
        assert v.colour == "pending", v.reasons
        assert any("FTS5" in r for r in v.reasons)
        gaps = [c for c in v.checks if "FTS5" in c.label]
        assert gaps and all(c.met is None and c.value == "void" for c in gaps)
    assert "**Verdict: PENDING**" in render_report("stage1", s, stage1_verdict(s))


def test_void_fts_does_not_hide_an_independent_red():
    s = with_("m4.fts_ok", False, with_("m2.precision", 0.9))
    assert stage1_verdict(s).colour == "red"


def test_void_fts_ignores_the_fts_red_rule():
    s = with_("m4.fts_ok", False, with_("m4.fts_overall", 1.0))
    assert stage1_verdict(s).colour == "pending"


# --- Synthetic vectors can't decide quality on their own (plan, section 6) ---


def synthetic_step(**styles):
    s = green_summary()
    s["vectors"] = "synthetic"
    s["m4"]["styles"].update(styles)
    return s


def test_combine_synthetic_takes_semantic_styles_from_stage1():
    s1 = green_summary()
    s2 = synthetic_step(paraphrase=0.2, meaning=0.1, keyword=0.92)
    c = combine_synthetic(s1, s2)
    st = c["m4"]["styles"]
    assert st["paraphrase"] == 0.8 and st["meaning"] == 0.8
    assert st["keyword"] == 0.92
    assert c["m4"]["overall"] == pytest.approx(sum(st.values()) / 6)
    assert c["m4"]["synthetic_recorded"] == {"paraphrase": 0.2, "meaning": 0.1}
    assert s2["m4"]["styles"]["paraphrase"] == 0.2  # input untouched


def test_synthetic_semantic_drop_alone_stays_green():
    v = final_verdict(synthetic_step(paraphrase=0.2, meaning=0.1), stage1=green_summary())
    assert v.colour == "green", v.reasons


def test_synthetic_ranking_failure_needs_real_rerun():
    v = final_verdict(synthetic_step(keyword=0.80), stage1=green_summary())
    assert v.colour == "pending"
    assert any("embed step A for real" in f for f in v.followups)


def test_synthetic_ranking_red_also_needs_real_rerun():
    s2 = with_("m4.fts_overall", 1.0, synthetic_step(keyword=0.5, codes=0.5, filters=0.5))
    v = final_verdict(s2, stage1=green_summary())
    assert v.colour == "pending"


def test_synthetic_non_ranking_red_still_red():
    s2 = with_("m2.precision", 0.9, synthetic_step())
    assert final_verdict(s2, stage1=green_summary()).colour == "red"


@pytest.mark.parametrize("warm,cold", [(0.97, 1.0), (0.5, 1.61)])
def test_synthetic_latency_near_threshold_needs_real_rerun(warm, cold):
    s2 = synthetic_step()
    s2["m1"]["warm_p95_e2e"], s2["m1"]["cold_p95_e2e"] = warm, cold
    v = final_verdict(s2, stage1=green_summary())
    assert v.colour == "pending"
    assert any("embed step A for real" in f for f in v.followups)


def test_synthetic_without_stage1_is_an_error():
    with pytest.raises(ValueError):
        final_verdict(synthetic_step())
