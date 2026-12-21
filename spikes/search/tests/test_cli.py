import pytest

from searchspike.cli import STAGES


@pytest.mark.parametrize("stage", sorted(STAGES))
def test_every_reporting_chain_judges_topics_after_benchmarks(stage):
    # Topic results are per stage: a report whose chain skips judge has no topic
    # marks and can never be green.
    chain = STAGES[stage]
    assert "report" in chain
    assert "judge" in chain
    assert chain.index("bench") < chain.index("judge") < chain.index("report")


@pytest.mark.parametrize("stage", sorted(STAGES))
def test_every_chain_generates_missing_queries_before_benchmarks(stage):
    # A later step (confirm B without confirm A, say) must not run without the
    # query sets its marks need: gen-queries fills in whatever is absent.
    chain = STAGES[stage]
    assert chain.index("gen-queries") < chain.index("bench")


def test_m9_runs_as_a_short_extra_build_when_stage_2_stops_at_step_a(monkeypatch):
    from searchspike import cli, evaluate, paths
    from tests.test_evaluate import _ctx

    monkeypatch.setattr(evaluate, "m9_backfill", lambda ctx, stage: {"field": "from"})
    ctx = _ctx("synthetic")
    cli.run_step(ctx, "m9", "stage2a")
    assert ctx.store.get_json(paths.results_key("synthetic", "stage2a", "m9.json")) == {
        "field": "from"
    }
    with pytest.raises(SystemExit):
        cli.run_step(ctx, "m9", "stage1")
