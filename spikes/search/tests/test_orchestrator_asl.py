"""The orchestrator's state machine, as data: infra/orchestrator.asl.json,
rendered as Terraform's templatefile would and run in tests/asl.py against
a fake CodeBuild. No AWS."""

import json
import re

import pytest

from tests import asl
from tests.test_infra_llm import INFRA, MAIN

TEMPLATE = (INFRA / "orchestrator.asl.json").read_text()
SYNC = "arn:aws:states:::codebuild:startBuild.sync"
PROJECT = "jmail-spike-search"
VARS = {"partition": "aws", "project": PROJECT, "max_iterations": 60, "max_stalls": 2}
RUN = {
    "step": "stage1",
    "stage": "stage1",
    "vectors": "real",
    "llm": "haiku-4-5",
    "fresh": "1",
    "index": "spike-chunks",
    "unit": "slice",
    "chars": "4000",
    "overlap": "2",
    "elide": "fixed",
    "subject": "1",
}


def render(values=VARS):
    def sub(m):
        return str(values[m.group(1)])

    text = re.sub(r"\$\{(\w+)\}", sub, TEMPLATE)
    assert "${" not in text and "%{" not in text
    return json.loads(text)


DEFINITION = render()


START_REFUSED = (
    "Cannot have more than 1 builds in queue for the account"
    " (Service: AWSCodeBuild; Status Code: 400; Error Code: AccountLimitExceededException)"
)


class FakeCodeBuild:
    """startBuild.sync: each build ends as the next outcome says. An outcome is
    a SPIKE_NEXT value for a build that succeeded, or ("TIMED_OUT" | "FAILED" |
    "FAULT" | "STOPPED") for one that didn't; ("ERROR", name[, cause]) for a
    call that failed before a build started (cause None: Step Functions gave
    none)."""

    def __init__(self, *outcomes, wrapped=True):
        self.outcomes = list(outcomes)
        self.wrapped = wrapped
        self.n = 0

    def __call__(self, params):
        self.n += 1
        build_id = f"{PROJECT}:build-{self.n:03d}"
        outcome = self.outcomes.pop(0) if self.outcomes else "continue"
        if isinstance(outcome, tuple) and outcome[0] == "ERROR":
            cause = outcome[2] if len(outcome) > 2 else START_REFUSED
            raise asl.TaskFailed(outcome[1], cause)
        if isinstance(outcome, tuple):
            build = {"Id": build_id, "BuildStatus": outcome[0]}
            cause = {"Build": build} if self.wrapped else build
            raise asl.TaskFailed("States.TaskFailed", json.dumps(cause))
        exported = [{"Name": "SPIKE_NEXT", "Value": outcome}]
        return {
            "Build": {
                "Id": build_id,
                "BuildStatus": "SUCCEEDED",
                "ExportedEnvironmentVariables": exported,
            }
        }


def execute(*outcomes, definition=DEFINITION, wrapped=True, run=None):
    cb = FakeCodeBuild(*outcomes, wrapped=wrapped)
    ex = asl.run(definition, {**RUN, **(run or {})}, {SYNC: cb}, name="stage1-20261223-101500")
    return ex, cb


def overrides(params):
    return {o["Name"]: o["Value"] for o in params["EnvironmentVariablesOverride"]}


# --- the template ---


def test_terraform_passes_exactly_the_templates_variables():
    (call,) = re.findall(
        r'templatefile\("\$\{path.module\}/orchestrator.asl.json",\s*\{(.*?)\}\)', MAIN, re.S
    )
    given = set(re.findall(r"^\s*(\w+)\s*=", call, re.M))
    assert given == set(re.findall(r"\$\{(\w+)\}", TEMPLATE)) == set(VARS)


def test_it_is_a_standard_state_machine_on_the_jsonpath_language():
    assert re.search(r'type\s*=\s*"STANDARD"', MAIN)
    assert DEFINITION.get("QueryLanguage", "JSONPath") == "JSONPath"


def test_every_state_is_reachable_and_every_next_exists():
    states = DEFINITION["States"]
    targets = {DEFINITION["StartAt"]}
    for s in states.values():
        targets |= {s.get("Next"), s.get("Default")} - {None}
        targets |= {c["Next"] for c in s.get("Choices", []) + s.get("Catch", [])}
    assert targets == set(states)


def test_the_only_task_is_the_projects_sync_build():
    tasks = [s for s in DEFINITION["States"].values() if s["Type"] == "Task"]
    assert [t["Resource"] for t in tasks] == [SYNC]
    assert '"arn:${partition}:states:::codebuild:startBuild.sync"' in TEMPLATE
    assert tasks[0]["Parameters"]["ProjectName"] == PROJECT


# --- a build's overrides ---


def test_each_build_gets_the_runs_settings_its_execution_and_iteration():
    ex, _ = execute("continue", "done")
    assert ex.status == "SUCCEEDED"
    first, second = (overrides(p) for p in ex.tasks)
    assert first == {
        "SPIKE_STEP": "stage1",
        "SPIKE_STAGE": "stage1",
        "VECTORS": "real",
        "SPIKE_LLM": "haiku-4-5",
        "SPIKE_FRESH": "1",
        "SPIKE_INDEX": "spike-chunks",
        "CHUNK_UNIT": "slice",
        "CHUNK_CHARS": "4000",
        "CHUNK_OVERLAP": "2",
        "CHUNK_ELIDE": "fixed",
        "SUBJECT_VECTOR": "1",
        "SPIKE_CHAIN_ID": "stage1-20261223-101500",
        "SPIKE_ITERATION": "1",
    }
    assert second["SPIKE_ITERATION"] == "2"
    assert {o["Type"] for p in ex.tasks for o in p["EnvironmentVariablesOverride"]} == {"PLAINTEXT"}


# --- what the build reported ---


def test_done_succeeds():
    ex, cb = execute("done")
    assert (ex.status, cb.n) == ("SUCCEEDED", 1)


def test_continue_starts_another_build():
    ex, cb = execute("continue", "continue", "done")
    assert (ex.status, cb.n) == ("SUCCEEDED", 3)
    assert ex.waits == []


def test_wait_waits_that_long_then_starts_another_build():
    ex, cb = execute("wait:2100", "continue", "wait:17", "done")
    assert (ex.status, cb.n) == ("SUCCEEDED", 4)
    assert ex.waits == [2100, 17]
    assert ex.path.count("Idle") == 2


def test_stalled_fails_at_once_naming_the_build():
    ex, cb = execute("continue", "stalled")
    assert (ex.status, ex.error, cb.n) == ("FAILED", "Stalled", 2)
    assert f"{PROJECT}:build-002" in ex.cause
    assert "no progress" in ex.cause


def test_a_build_that_reported_nothing_counts_as_a_timeout():
    # The buildspec's default, kept when the runner never wrote a result.
    ex, cb = execute("none", "done")
    assert (ex.status, cb.n) == ("SUCCEEDED", 2)
    ex, cb = execute("none", "none")
    assert (ex.status, ex.error, cb.n) == ("FAILED", "NoProgress", 2)


# --- builds that failed ---


@pytest.mark.parametrize("wrapped", [True, False])
def test_a_timed_out_build_is_another_iteration(wrapped):
    ex, cb = execute(("TIMED_OUT",), "continue", ("TIMED_OUT",), "done", wrapped=wrapped)
    assert (ex.status, cb.n) == ("SUCCEEDED", 4)


def test_two_timeouts_in_a_row_stop_the_run():
    ex, cb = execute("continue", ("TIMED_OUT",), ("TIMED_OUT",), "done")
    assert (ex.status, ex.error, cb.n) == ("FAILED", "NoProgress", 3)
    assert "2 builds in a row" in ex.cause


def test_progress_resets_the_stall_count():
    ex, cb = execute(("TIMED_OUT",), "continue", ("TIMED_OUT",), "wait:5", ("TIMED_OUT",), "done")
    assert (ex.status, cb.n) == ("SUCCEEDED", 6)


def test_a_timeout_then_a_build_reporting_nothing_is_two_stalls():
    ex, _ = execute(("TIMED_OUT",), "none")
    assert (ex.status, ex.error) == ("FAILED", "NoProgress")


@pytest.mark.parametrize("status", ["FAILED", "FAULT", "STOPPED"])
@pytest.mark.parametrize("wrapped", [True, False])
def test_any_other_failed_build_stops_the_run_naming_the_build(status, wrapped):
    ex, cb = execute("continue", (status,), wrapped=wrapped)
    assert (ex.status, ex.error, cb.n) == ("FAILED", "BuildFailed", 2)
    assert f"{PROJECT}:build-002" in ex.cause and status in ex.cause


@pytest.mark.parametrize(
    "error",
    [
        "CodeBuild.AccountLimitExceededException",
        "CodeBuild.AWSCodeBuildException",
        "States.TaskFailed",
    ],
)
@pytest.mark.parametrize(
    "cause",
    [
        START_REFUSED,
        "{not json",
        "{",
        json.dumps({"message": "Rate exceeded"}),
        json.dumps({"Build": {"Id": "no status"}}),
        json.dumps({"BuildStatus": "FAILED"}),
        "",
        None,
    ],
)
def test_a_build_that_could_not_start_stops_the_run_with_the_error(error, cause):
    # States.TaskFailed in a Catch matches these too: the cause tells them apart.
    ex, cb = execute("continue", ("ERROR", error, cause))
    assert (ex.status, ex.error, cb.n) == ("FAILED", "CouldNotStartBuild", 2)
    assert ex.cause == f"{error}: {cause or ''}"


def test_a_wait_that_step_functions_cut_short_stops_the_run():
    # States.Timeout: TaskFailed doesn't match it, and the build may still run.
    for cause in [
        "Task timed out",
        json.dumps({"Build": {"Id": "b", "BuildStatus": "FAILED"}}),
        None,
    ]:
        ex, cb = execute("continue", ("ERROR", "States.Timeout", cause))
        assert (ex.status, ex.error, cb.n) == ("FAILED", "BuildWaitTimedOut", 2)
        assert f"States.Timeout: {cause or ''}" in ex.cause
        assert "make spike-stop" in ex.cause


def test_every_task_error_goes_to_one_catcher_that_reads_the_cause():
    (catch,) = DEFINITION["States"]["Build"]["Catch"]
    assert catch["ErrorEquals"] == ["States.ALL"] and catch["Next"] == "HasCause"


# --- the caps ---


def test_the_iteration_cap_stops_a_run_that_never_finishes():
    ex, cb = execute(*["continue"] * 100)
    assert (ex.status, ex.error, cb.n) == ("FAILED", "TooManyIterations", 60)
    assert "60" in ex.cause


def test_the_iteration_cap_counts_waits_and_timeouts_too():
    outcomes = ["wait:1", ("TIMED_OUT",), "continue"] * 40
    ex, cb = execute(*outcomes)
    assert (ex.error, cb.n) == ("TooManyIterations", 60)


def test_the_caps_come_from_terraform():
    small = render(dict(VARS, max_iterations=3, max_stalls=1))
    ex, cb = execute(*["continue"] * 10, definition=small)
    assert (ex.error, cb.n) == ("TooManyIterations", 3)
    ex, cb = execute(("TIMED_OUT",), definition=small)
    assert (ex.error, cb.n) == ("NoProgress", 1)
    assert re.search(r"max_iterations\s*=\s*60\b", MAIN)
    assert re.search(r"max_stalls\s*=\s*2\b", MAIN)


def test_the_run_input_is_what_make_sends():
    from tests.test_make import INPUT_AS_ENV

    assert set(re.findall(r'"\$\.run\.(\w+)"', TEMPLATE)) == set(RUN) == set(INPUT_AS_ENV)
    build = DEFINITION["States"]["Build"]["Parameters"]["EnvironmentVariablesOverride"]
    by_name = {o["Name"]: o.get("Value.$") for o in build}
    assert {by_name[env] for env in INPUT_AS_ENV.values()} == {f"$.run.{k}" for k in RUN}
