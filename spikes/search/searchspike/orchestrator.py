"""The operator's side of the state machine that runs builds in turn
(infra/orchestrator.asl.json): `make spike-status` and `make spike-stop`.
`make spike-stage1` and the like start an execution with the AWS CLI."""

from __future__ import annotations

import json
from collections.abc import Callable
from typing import Any

PROJECT = "jmail-spike-search"
STATE_MACHINE = PROJECT


def state_machine_arn(region: str, account: str, partition: str = "aws") -> str:
    return f"arn:{partition}:states:{region}:{account}:stateMachine:{STATE_MACHINE}"


def _env_of(build: dict[str, Any]) -> dict[str, str]:
    env = (build.get("environment") or {}).get("environmentVariables") or []
    return {v["name"]: v.get("value", "") for v in env}


def latest_execution(sfn: Any, arn: str) -> dict[str, Any] | None:
    found = sfn.list_executions(stateMachineArn=arn, maxResults=1).get("executions", [])
    return sfn.describe_execution(executionArn=found[0]["executionArn"]) if found else None


def current_state(sfn: Any, execution_arn: str) -> str | None:
    """The state the execution last entered (Build, Idle, ...)."""
    events = sfn.get_execution_history(
        executionArn=execution_arn, reverseOrder=True, maxResults=20
    ).get("events", [])
    for e in events:
        details = e.get("stateEnteredEventDetails")
        if details:
            return details.get("name")
    return None


def latest_build(codebuild: Any, project: str) -> dict[str, Any] | None:
    ids = codebuild.list_builds_for_project(projectName=project, sortOrder="DESCENDING").get(
        "ids", []
    )
    return codebuild.batch_get_builds(ids=ids[:1])["builds"][0] if ids else None


def status(sfn: Any, codebuild: Any, arn: str, project: str) -> list[str]:
    """The latest execution: its status and settings, the state it is in, and
    its latest build with that build's iteration."""
    ex = latest_execution(sfn, arn)
    if ex is None:
        return ["no runs: start one with make spike-stage1 (or spike-run)"]
    name = ex["name"]
    run = json.loads(ex.get("input") or "{}")
    lines = [
        f"run: {name} ({ex['status']})",
        f"started: {ex.get('startDate')}  stopped: {ex.get('stopDate') or '-'}",
        f"step: {run.get('step')} stage: {run.get('stage')} llm: {run.get('llm')} "
        f"vectors: {run.get('vectors')} fresh: {run.get('fresh')}",
    ]
    if ex["status"] == "RUNNING":
        state = current_state(sfn, ex["executionArn"])
        what = {"Idle": " (waiting out a cold probe's idle)"}.get(state or "", "")
        lines.append(f"state: {state or '-'}{what}")
    elif ex.get("error") or ex.get("cause"):
        lines.append(f"ended: {ex.get('error') or '-'}: {ex.get('cause') or '-'}")
    b = latest_build(codebuild, project)
    env = _env_of(b) if b else {}
    if b and env.get("SPIKE_CHAIN_ID") == name:
        lines.append(
            f"build: {b['id']}, iteration {env.get('SPIKE_ITERATION') or '-'}: "
            f"{b.get('buildStatus')} (phase {b.get('currentPhase')})"
        )
    else:
        lines.append("build: none yet for this run")
    return lines


def running_executions(sfn: Any, arn: str) -> list[str]:
    found = []
    for page in sfn.get_paginator("list_executions").paginate(
        stateMachineArn=arn, statusFilter="RUNNING"
    ):
        found += [e["executionArn"] for e in page.get("executions", [])]
    return found


def running_builds(codebuild: Any, project: str, look: int = 20) -> list[str]:
    ids = codebuild.list_builds_for_project(projectName=project, sortOrder="DESCENDING").get(
        "ids", []
    )[:look]
    if not ids:
        return []
    builds = codebuild.batch_get_builds(ids=ids)["builds"]
    # A queued build is IN_PROGRESS, in its QUEUED phase.
    return [b["id"] for b in builds if b.get("buildStatus") == "IN_PROGRESS"]


def stop(
    sfn: Any, codebuild: Any, arn: str, project: str, echo: Callable[[str], None] = print
) -> int:
    """Stop every running execution first, so no build starts after this; then
    every running or queued build. (Stopping an execution also asks CodeBuild
    to stop its build, but only on a best-effort basis.) Returns how many
    executions and builds were stopped. A stopped build loses only the unit
    in hand: every checkpoint is a single atomic write."""
    n = 0
    for ex in running_executions(sfn, arn):
        sfn.stop_execution(executionArn=ex, error="Stopped", cause="make spike-stop")
        echo(f"stopped run {ex.rsplit(':', 1)[-1]}")
        n += 1
    for build_id in running_builds(codebuild, project):
        try:
            codebuild.stop_build(id=build_id)
        except Exception as exc:  # already stopping, as the execution asked: say so
            echo(f"build {build_id}: {type(exc).__name__}: {exc}")
            continue
        echo(f"stopped build {build_id}")
        n += 1
    if not n:
        echo("nothing was running")
    return n
