"""Least privilege around the orchestrator: the state machine's role holds
exactly what codebuild:startBuild.sync needs, on this project only, and the
build's role can no longer start or read builds. Reads the Terraform as
text, like test_infra_llm.py."""

import re

from tests.test_infra_llm import MAIN, policy_statements
from tests.test_infra_tags import attr, blocks


def statements(doc):
    (_, body), *_ = blocks(MAIN, rf'^data\s+"aws_iam_policy_document"\s+"({doc})"\s*\{{')
    return [b for _, b in blocks(body, r"^\s*statement\s*\{()")]


def actions(stmt):
    return sorted(re.findall(r'"([\w-]+:\w+)"', attr(stmt, "actions")))


def resource(kind, name):
    (_, body), *_ = blocks(MAIN, rf'^resource\s+"({kind})"\s+"{name}"\s*\{{')
    return body


def local(name):
    (_, body), *_ = blocks(MAIN, r"^locals\s*\{()")
    return attr(body, name)


def test_the_orchestrator_may_run_and_stop_this_projects_builds_only():
    build, events = statements("orchestrator")
    assert actions(build) == [
        "codebuild:BatchGetBuilds",
        "codebuild:StartBuild",
        "codebuild:StopBuild",
    ]
    assert attr(build, "resources") == "[local.project_arn]"
    assert actions(events) == ["events:DescribeRule", "events:PutRule", "events:PutTargets"]
    assert attr(events, "resources") == "[local.build_events_rule_arn]"
    assert all("effect" not in s for s in (build, events))  # Allow


def test_the_events_rule_is_the_aws_managed_one_for_codebuild():
    arn = local("build_events_rule_arn")
    assert arn == (
        '"arn:${local.partition}:events:${var.region}:${local.account}:rule/'
        'StepFunctionsGetEventForCodeBuildStartBuildRule"'
    )


def test_the_project_arn_is_this_project():
    arn = local("project_arn")
    assert arn == (
        '"arn:${local.partition}:codebuild:${var.region}:${local.account}:project/${local.name}"'
    )
    assert "*" not in arn


def test_only_step_functions_in_this_account_assumes_the_orchestrator_role():
    (doc,) = statements("orchestrator_assume")
    assert '"states.amazonaws.com"' in doc
    assert re.search(r'variable\s*=\s*"aws:SourceAccount"', doc)
    role = resource("aws_iam_role", "orchestrator")
    assert attr(role, "assume_role_policy") == (
        "data.aws_iam_policy_document.orchestrator_assume.json"
    )
    assert attr(role, "path") == '"/jmail-spike/"'  # found by teardown's inventory
    policy = resource("aws_iam_role_policy", "orchestrator")
    assert attr(policy, "policy") == "data.aws_iam_policy_document.orchestrator.json"


def test_the_state_machine_runs_as_the_orchestrator_role():
    sm = resource("aws_sfn_state_machine", "spike")
    assert attr(sm, "role_arn") == "aws_iam_role.orchestrator.arn"
    assert attr(sm, "name") == "local.name"


def test_builds_can_no_longer_start_or_read_builds():
    assert not [s for s in policy_statements() if "codebuild:" in s]


def test_no_other_policy_grants_codebuild_or_events():
    granted = re.findall(r'"((?:codebuild|events):\w+)"', MAIN)
    assert sorted(set(granted)) == [
        "codebuild:BatchGetBuilds",
        "codebuild:StartBuild",
        "codebuild:StopBuild",
        "events:DescribeRule",
        "events:PutRule",
        "events:PutTargets",
    ]
    assert len(granted) == 6  # once each, in the orchestrator's policy


def test_one_build_at_a_time():
    limit = int(
        attr(resource("aws_codebuild_project", "spike"), "concurrent_build_limit").split()[0]
    )
    assert limit == 1
