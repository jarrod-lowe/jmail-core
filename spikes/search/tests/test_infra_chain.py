"""The CodeBuild role may read its own build and start the next one in its
chain, on this project only (searchspike/chain.py). Reads the Terraform as
text, like test_infra_llm.py."""

import re

from tests.test_infra_llm import MAIN, policy_statements
from tests.test_infra_tags import attr, blocks


def codebuild_statements():
    return [s for s in policy_statements() if "codebuild:" in s]


def test_the_role_may_start_and_read_builds_of_its_own_project_only():
    (stmt,) = codebuild_statements()
    assert sorted(re.findall(r'"(codebuild:\w+)"', attr(stmt, "actions"))) == [
        "codebuild:BatchGetBuilds",
        "codebuild:StartBuild",
    ]
    assert attr(stmt, "resources") == "[local.project_arn]"
    assert "effect" not in stmt  # Allow


def test_the_project_arn_is_this_project():
    (_, locals_body), *_ = blocks(MAIN, r"^locals\s*\{()")
    arn = attr(locals_body, "project_arn")
    assert arn == (
        '"arn:${local.partition}:codebuild:${var.region}:${local.account}:project/${local.name}"'
    )
    assert "*" not in arn


def test_no_other_statement_grants_codebuild():
    assert len(codebuild_statements()) == 1
