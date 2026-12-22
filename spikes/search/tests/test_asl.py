"""tests/asl.py's error matching: Step Functions' rules for a Catch."""

import pytest

from tests import asl


@pytest.mark.parametrize(
    ("error", "names", "matches"),
    [
        ("States.TaskFailed", ["States.ALL"], True),
        ("States.Timeout", ["States.ALL"], True),
        ("CodeBuild.AccountLimitExceededException", ["States.ALL"], True),
        ("States.TaskFailed", ["States.TaskFailed"], True),
        ("CodeBuild.AccountLimitExceededException", ["States.TaskFailed"], True),
        ("States.Permissions", ["States.TaskFailed"], True),
        ("States.Timeout", ["States.TaskFailed"], False),
        ("States.Timeout", ["States.Timeout"], True),
        ("CodeBuild.X", ["CodeBuild.X"], True),
        ("CodeBuild.X", ["CodeBuild.Y"], False),
        ("CodeBuild.X", ["CodeBuild.Y", "CodeBuild.X"], True),
        ("States.TaskFailed", ["CodeBuild.X"], False),
        ("States.Timeout", ["CodeBuild.X", "States.TaskFailed"], False),
    ],
)
def test_error_matches(error, names, matches):
    assert asl.error_matches(error, names) is matches


def test_states_all_must_be_alone():
    with pytest.raises(asl.RuntimeFailure):
        asl.error_matches("X", ["X", "States.ALL"])


CATCHERS = [
    {"ErrorEquals": ["States.Timeout"], "Next": "A"},
    {"ErrorEquals": ["CodeBuild.X"], "Next": "B"},
    {"ErrorEquals": ["States.TaskFailed"], "Next": "C"},
    {"ErrorEquals": ["CodeBuild.Y"], "Next": "D"},
    {"ErrorEquals": ["States.ALL"], "Next": "E"},
]


@pytest.mark.parametrize(
    ("error", "where"),
    [
        ("States.Timeout", "A"),
        ("CodeBuild.X", "B"),
        ("States.TaskFailed", "C"),
        ("CodeBuild.Y", "C"),  # TaskFailed comes first, and matches it
    ],
)
def test_the_first_matching_catcher_wins(error, where):
    assert asl.catcher_for(error, CATCHERS)["Next"] == where


def test_no_catcher_matches():
    assert asl.catcher_for("States.Timeout", CATCHERS[1:3]) is None


def test_states_all_must_be_the_last_catcher():
    with pytest.raises(asl.RuntimeFailure):
        asl.catcher_for("X", list(reversed(CATCHERS)))


def test_a_caught_error_keeps_its_name_and_cause_and_drops_a_missing_cause():
    def fail(cause):
        def task(params):
            raise asl.TaskFailed("CodeBuild.X", cause)

        return task

    definition = {
        "StartAt": "T",
        "States": {
            "T": {
                "Type": "Task",
                "Resource": "r",
                "Catch": [{"ErrorEquals": ["States.TaskFailed"], "ResultPath": "$.e", "Next": "S"}],
                "End": True,
            },
            "S": {"Type": "Succeed"},
        },
    }
    assert asl.run(definition, {}, {"r": fail("why")}).output == {
        "e": {"Error": "CodeBuild.X", "Cause": "why"}
    }
    assert asl.run(definition, {}, {"r": fail(None)}).output == {"e": {"Error": "CodeBuild.X"}}
