"""The CodeBuild role may call both model presets' au. profiles, and nothing
that isn't au.; the model is chosen per build, not baked into the project.

Reads the Terraform as text (no AWS, no provider download), like
test_infra_tags.py."""

import re
from pathlib import Path

from searchspike.config import LLM_PRESETS
from tests.test_infra_tags import attr, blocks

INFRA = Path(__file__).resolve().parents[1] / "infra"
MAIN = (INFRA / "main.tf").read_text()
VARS = (INFRA / "variables.tf").read_text()


def variable(name):
    (_, body), *_ = blocks(VARS, rf'^variable\s+"({name})"\s*\{{')
    return body


def policy_statements():
    (_, doc), *_ = blocks(MAIN, r'^data\s+"aws_iam_policy_document"\s+"(build)"\s*\{')
    return [b for _, b in blocks(doc, r"^\s*(?:dynamic\s+\")?statement\"?\s*\{()")]


def test_llm_profiles_default_is_exactly_the_presets():
    body = variable("llm_profiles")
    pairs = re.findall(
        r'"([\w-]+)"\s*=\s*\{\s*profile_id\s*=\s*"([^"]+)"\s*model_id\s*=\s*"([^"]+)"\s*\}', body
    )
    assert {n: (p, m) for n, p, m in pairs} == {
        n: (p.profile_id, p.foundation_model_id) for n, p in LLM_PRESETS.items()
    }


def test_llm_profiles_validation_allows_only_au_profiles():
    body = variable("llm_profiles")
    (_, validation), *_ = blocks(body, r"^\s*validation\s*\{()")
    assert 'startswith(p.profile_id, "au.")' in validation
    assert "alltrue" in validation


def test_old_single_model_variables_are_gone():
    for gone in ("llm_profile_id", "llm_model_id", "llm_price_in", "llm_price_out"):
        assert f'variable "{gone}"' not in VARS
        assert f"var.{gone}" not in MAIN


def test_model_statements_cover_every_profile_and_only_via_its_profile():
    invoke = [s for s in policy_statements() if "bedrock:InvokeModel" in s]
    resources = sorted(
        attr(s, "resources") or re.search(r"resources\s*=\s*(.+)", s)[1] for s in invoke
    )
    # Titan, every au. profile, and the foundation models only through a profile.
    assert resources == sorted(
        ["[local.embed_arn]", "values(local.profile_arns)", "local.llm_model_arns[statement.key]"]
    )
    (via,) = [s for s in invoke if "llm_model_arns" in s]
    assert 'variable = "bedrock:InferenceProfileArn"' in via
    assert "values   = [local.profile_arns[statement.key]]" in via
    assert "for_each = var.llm_profiles" in MAIN


def test_profile_and_model_arns_come_from_llm_profiles():
    assert re.search(
        r"profile_arns\s*=\s*\{\s*for name, p in var.llm_profiles :\s*name => "
        r'"arn:\$\{local.partition\}:bedrock:\$\{var.region\}:\$\{local.account\}:'
        r'inference-profile/\$\{p.profile_id\}"',
        MAIN,
    )
    assert re.search(r"foundation-model/\$\{p.model_id\}", MAIN)


def test_no_model_outside_au_is_named_anywhere_in_infra():
    text = MAIN + VARS
    assert not re.search(r'"(?:global|us|eu|apac|jp)\.anthropic', text)
    for profile in re.findall(r'profile_id\s*=\s*"([^"]+)"', VARS):
        assert profile.startswith("au.")


def test_model_is_not_baked_into_the_project():
    (_, project), *_ = blocks(MAIN, r'^resource\s+"aws_codebuild_project"\s+"(spike)"\s*\{')
    for name in ("LLM_MODEL_ID", "LLM_PRICE_IN", "LLM_PRICE_OUT", "SPIKE_LLM"):
        assert f'"{name}"' not in project


def test_budget_is_usual_spend_plus_40():
    (_, budget), *_ = blocks(MAIN, r'^resource\s+"aws_budgets_budget"\s+"(spike)"\s*\{')
    assert "var.usual_monthly_spend_usd + 40" in budget
    assert '["FORECASTED", 40]' in budget
