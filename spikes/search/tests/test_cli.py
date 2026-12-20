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
