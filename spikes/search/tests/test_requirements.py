"""The required-measurements table: no mark goes green on a measurement that is
missing, empty, too small or None, and the follow-up names what's missing."""

import copy

import pytest

from searchspike import requirements
from searchspike.queries import STYLES
from searchspike.report import (
    M3_MARKS,
    M4_MARKS,
    final_verdict,
    render_report,
    stage1_verdict,
    stage2a_decision,
)
from searchspike.requirements import required_measurements
from tests.test_report import green_summary, stage1_summary

# Each context: (final rule?, vector mode).
CONTEXTS = {
    "stage1": (False, "real"),
    "final-real": (True, "real"),
    "final-synthetic": (True, "synthetic"),
}


def summaries(context):
    """The all-green summary a context judges, and the stage 1 it leans on."""
    final, vectors = CONTEXTS[context]
    if not final:
        return stage1_summary(), None
    step = green_summary()
    step["vectors"] = vectors
    return step, stage1_summary()


def verdict(context, step, stage1):
    return stage1_verdict(step) if stage1 is None else final_verdict(step, stage1=stage1)


def _set(s, path, value):
    if path.startswith("n."):  # sample sizes are keyed by dotted names
        head, last = ["n"], path[2:]
    else:
        *head, last = path.split(".")
    node = s
    for p in head:
        node = node.get(p)
        if not isinstance(node, dict):
            return
    if value is DELETE:
        node.pop(last, None)
    else:
        node[last] = value


DELETE = object()


def breakages(req):
    """The ways a requirement can go unmet, each as (name, summary path, value)."""
    out = []
    if req.value is not None:
        out += [("value deleted", req.value, DELETE), ("value None", req.value, None)]
    if req.sample is not None:
        n = f"n.{req.sample}"
        out += [("n deleted", n, DELETE), ("n=0", n, 0)]
        if req.min_n > 1:
            out.append(("n below minimum", n, req.min_n - 1))
    return out


CASES = [
    pytest.param(ctx, req, how, path, value, id=f"{ctx}: {req.name}: {how}")
    for ctx, (final, vectors) in CONTEXTS.items()
    for req in required_measurements(final, vectors)
    for how, path, value in breakages(req)
    # A synthetic step recomputes overall from each mode's styles (rows of their own).
    if not (vectors == "synthetic" and req.value == "m4.overall")
]


def test_every_context_starts_green():
    for ctx in CONTEXTS:
        v = verdict(ctx, *summaries(ctx))
        assert v.colour == "green", (ctx, v.reasons)


@pytest.mark.parametrize("ctx,req,how,path,value", CASES)
def test_each_missing_measurement_blocks_green_and_is_named(ctx, req, how, path, value):
    step, stage1 = summaries(ctx)
    # A synthetic step takes some figures from stage 1: break both.
    for s in (step, stage1):
        if s is not None:
            _set(s, path, value)
    v = verdict(ctx, step, stage1)
    assert v.colour != "green", v.reasons
    assert any(req.name in f for f in v.followups), v.followups
    head = render_report("x", step, v).split("| Measure |")[0]
    assert "WARNING" in head and req.name in head


@pytest.mark.parametrize("ctx", CONTEXTS)
def test_table_covers_every_mark_the_verdict_evaluates(ctx):
    final, vectors = CONTEXTS[ctx]
    keys = {c.key for c in verdict(ctx, *summaries(ctx)).checks}
    covered = {m for r in required_measurements(final, vectors) for m in r.marks}
    assert keys - covered == set(), "marks with no requirements"
    assert covered - keys == set(), "requirements for marks the verdict never judges"


def test_table_names_are_unique():
    for final, vectors in CONTEXTS.values():
        names = [r.name for r in required_measurements(final, vectors)]
        assert len(names) == len(set(names))


def test_table_lists_every_class_style_and_shape():
    assert set(requirements.M3_COUNTS) == set(M3_MARKS)
    assert set(requirements.M4_STYLES) == set(M4_MARKS) == set(STYLES)
    assert len(requirements.M1_SHAPES + requirements.M1_RESTRICTIVE_SHAPES) == 8


# --- the review finding: M1 shapes 7 and 8 with no eligible filter ---


@pytest.mark.parametrize("shape", requirements.M1_RESTRICTIVE_SHAPES)
def test_stage2_without_a_restrictive_shape_is_not_green(shape):
    s = green_summary()
    del s["m1"]["shapes"][shape]
    del s["n"][f"m1.shapes.{shape}"]
    v = final_verdict(s)
    assert v.colour == "amber", v.reasons
    assert any(f"M1 shape {shape}" in f for f in v.followups), v.followups
    warm = {c.key: c for c in v.checks}["m1.warm_p95_e2e"]
    assert warm.met is None and any(shape in m for m in warm.missing)
    # Step A must not stop green without measuring the required workload.
    assert stage2a_decision(stage1_summary(), s) != "stop"


def test_stage1_needs_no_restrictive_shapes():
    assert stage1_verdict(stage1_summary()).colour == "green"


def test_incomplete_maximum_that_is_already_red_stays_red():
    s = green_summary()
    del s["m1"]["shapes"]["7-hybrid-restrictive"]
    s["m1"]["shapes"]["3-hybrid"]["e2e_p95"] = 3.0
    s["m1"]["warm_p95_e2e"] = 3.0  # more shapes can only raise a maximum
    assert final_verdict(s).colour == "red"


def test_incomplete_mean_is_not_measured_rather_than_red():
    s = green_summary()
    del s["m4"]["styles_by_mode"]["fusion"]["meaning"]
    s["m4"]["overall"] = 0.5  # a mean over fewer styles proves nothing
    v = final_verdict(s)
    assert v.colour == "amber", v.reasons
    assert {c.key: c for c in v.checks}["m4.overall"].met is None


def test_unmeasured_ranking_mark_at_a_synthetic_step_asks_to_re_measure():
    step, stage1 = summaries("final-synthetic")
    step["n"]["m4.styles.keyword"] = 10
    v = final_verdict(step, stage1=stage1)
    assert any("M4 keyword style" in f for f in v.followups), v.followups


def test_gap_reasons():
    req = requirements.Requirement("X", ("m",), "a.b", "a", 5)
    assert requirements.gap({"a": {"b": 1}, "n": {"a": 5}}, req) is None
    assert "not measured" in requirements.gap({"n": {"a": 5}}, req)
    assert "not recorded" in requirements.gap({"a": {"b": 1}}, req)
    assert "n=0" in requirements.gap({"a": {"b": 1}, "n": {"a": 0}}, req)
    assert "n=4" in requirements.gap({"a": {"b": 1}, "n": {"a": 4}}, req)


def test_input_summaries_untouched():
    step, stage1 = summaries("final-synthetic")
    before = copy.deepcopy((step, stage1))
    final_verdict(step, stage1=stage1)
    assert (step, stage1) == before
