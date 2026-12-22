"""`make spike-status` and `make spike-stop` against the state machine. No
AWS: fake Step Functions and CodeBuild clients."""

import json

from searchspike import orchestrator

PROJECT = "jmail-spike-search"
ARN = "arn:aws:states:ap-southeast-2:000000000000:stateMachine:jmail-spike-search"
RUN = "stage1-20261223T101500Z"
EXEC = f"arn:aws:states:ap-southeast-2:000000000000:execution:jmail-spike-search:{RUN}"


class FakeSfn:
    def __init__(self, executions=None, state="Build"):
        self.executions = executions if executions is not None else [self.execution()]
        self.state = state
        self.stopped = []

    @staticmethod
    def execution(name=RUN, status="RUNNING", **extra):
        arn = EXEC.replace(RUN, name)
        run = {"step": "stage1", "stage": "stage1", "llm": "haiku-4-5", "vectors": "real"}
        return {
            "executionArn": arn,
            "name": name,
            "status": status,
            "startDate": "2026-12-23T10:15:00Z",
            "input": json.dumps({**run, "fresh": "0"}),
            **extra,
        }

    def list_executions(self, stateMachineArn, maxResults=None, statusFilter=None):
        assert stateMachineArn == ARN
        found = [e for e in self.executions if statusFilter in (None, e["status"])]
        return {"executions": found[:maxResults] if maxResults else found}

    def get_paginator(self, name):
        assert name == "list_executions"
        sfn = self

        class Pages:
            def paginate(self, **kw):
                yield sfn.list_executions(**kw)

        return Pages()

    def describe_execution(self, executionArn):
        return next(e for e in self.executions if e["executionArn"] == executionArn)

    def get_execution_history(self, executionArn, reverseOrder, maxResults):
        assert reverseOrder
        return {
            "events": [
                {"type": "TaskSubmitted"},
                {"type": "TaskStateEntered", "stateEnteredEventDetails": {"name": self.state}},
                {"type": "PassStateEntered", "stateEnteredEventDetails": {"name": "Older"}},
            ]
        }

    def stop_execution(self, executionArn, error, cause):
        self.stopped.append((executionArn, cause))
        self.describe_execution(executionArn)["status"] = "ABORTED"


class FakeCodeBuild:
    def __init__(self, builds=()):
        self.builds = list(builds)  # newest first
        self.stopped = []

    @staticmethod
    def build(n, status="IN_PROGRESS", run=RUN, iteration="3"):
        env = [
            {"name": "SPIKE_CHAIN_ID", "value": run},
            {"name": "SPIKE_ITERATION", "value": iteration},
        ]
        return {
            "id": f"{PROJECT}:b-{n}",
            "buildStatus": status,
            "currentPhase": "BUILD",
            "environment": {"environmentVariables": env},
        }

    def list_builds_for_project(self, projectName, sortOrder):
        return {"ids": [b["id"] for b in self.builds]}

    def batch_get_builds(self, ids):
        return {"builds": [b for b in self.builds if b["id"] in ids]}

    def stop_build(self, id):
        self.stopped.append(id)


def test_the_state_machine_arn_is_this_accounts():
    assert orchestrator.state_machine_arn("ap-southeast-2", "000000000000") == ARN


def test_status_shows_the_run_its_state_and_its_current_build():
    cb = FakeCodeBuild([FakeCodeBuild.build(3), FakeCodeBuild.build(2, "TIMED_OUT")])
    text = "\n".join(orchestrator.status(FakeSfn(), cb, ARN, PROJECT))
    assert f"run: {RUN} (RUNNING)" in text
    assert "step: stage1 stage: stage1 llm: haiku-4-5" in text
    assert "state: Build" in text
    assert f"build: {PROJECT}:b-3, iteration 3: IN_PROGRESS (phase BUILD)" in text


def test_status_says_when_the_run_waits_out_a_cold_probes_idle():
    cb = FakeCodeBuild([FakeCodeBuild.build(3, "SUCCEEDED")])
    text = "\n".join(orchestrator.status(FakeSfn(state="Idle"), cb, ARN, PROJECT))
    assert "state: Idle (waiting out a cold probe's idle)" in text


def test_status_shows_why_a_run_failed():
    ex = FakeSfn.execution(status="FAILED", error="Stalled", cause="Build b-9 made no progress")
    text = "\n".join(orchestrator.status(FakeSfn([ex]), FakeCodeBuild(), ARN, PROJECT))
    assert "ended: Stalled: Build b-9 made no progress" in text
    assert "build: none yet for this run" in text


def test_status_ignores_a_build_from_another_run():
    cb = FakeCodeBuild([FakeCodeBuild.build(1, "SUCCEEDED", run="stage1-older")])
    text = "\n".join(orchestrator.status(FakeSfn(), cb, ARN, PROJECT))
    assert "build: none yet for this run" in text


def test_status_with_no_runs():
    assert "no runs" in orchestrator.status(FakeSfn([]), FakeCodeBuild(), ARN, PROJECT)[0]


def test_stop_stops_the_running_execution_then_its_build():
    old = FakeSfn.execution("stage1-older", status="SUCCEEDED")
    sfn = FakeSfn([FakeSfn.execution(), old])
    cb = FakeCodeBuild([FakeCodeBuild.build(3), FakeCodeBuild.build(2, "SUCCEEDED")])
    said = []
    assert orchestrator.stop(sfn, cb, ARN, PROJECT, echo=said.append) == 2
    assert sfn.stopped == [(EXEC, "make spike-stop")]
    assert cb.stopped == [f"{PROJECT}:b-3"]
    assert said == [f"stopped run {RUN}", f"stopped build {PROJECT}:b-3"]


def test_stop_carries_on_when_the_build_is_already_stopping():
    class Stopping(FakeCodeBuild):
        def stop_build(self, id):
            raise RuntimeError("InvalidInputException: build already stopping")

    said = []
    n = orchestrator.stop(FakeSfn(), Stopping([FakeCodeBuild.build(3)]), ARN, PROJECT, said.append)
    assert n == 1 and "already stopping" in said[-1]


def test_stop_with_nothing_running():
    said = []
    sfn = FakeSfn([FakeSfn.execution(status="SUCCEEDED")])
    assert orchestrator.stop(sfn, FakeCodeBuild(), ARN, PROJECT, echo=said.append) == 0
    assert said == ["nothing was running"]
