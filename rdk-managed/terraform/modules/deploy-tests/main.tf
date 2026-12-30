terraform {
  required_providers {
    aws = {
      source = "hashicorp/aws"
    }
  }
}

data "aws_partition" "current" {}
data "aws_caller_identity" "current" {}

locals {
  github = "token.actions.githubusercontent.com"

  # The subject of the token that GitHub gives to a job. It has the ids of the owner and the
  # repository, as the deploy roles' do, so another repository that gets the name one day is
  # not trusted. The GitHub environment is the tests' own: a job for them cannot be the one
  # that deploys, and the other way round.
  subject = "repo:${var.repository.owner}@${var.repository.owner_id}/${var.repository.name}@${var.repository.id}:environment:rdk-tests-${var.environment}"
}

# Only a job of this repository, on main, for the tests of this environment. The subject does
# not say the branch, as it names an environment, and GitHub makes an environment that does
# not exist for any branch that names it. So the branch is asked for here.
data "aws_iam_policy_document" "assume_role" {
  statement {
    effect  = "Allow"
    actions = ["sts:AssumeRoleWithWebIdentity"]
    principals {
      type        = "Federated"
      identifiers = ["arn:${data.aws_partition.current.partition}:iam::${data.aws_caller_identity.current.account_id}:oidc-provider/${local.github}"]
    }
    condition {
      test     = "StringEquals"
      variable = "${local.github}:aud"
      values   = ["sts.amazonaws.com"]
    }
    condition {
      test     = "StringEquals"
      variable = "${local.github}:sub"
      values   = [local.subject]
    }
    condition {
      test     = "StringEquals"
      variable = "${local.github}:ref"
      values   = ["refs/heads/main"]
    }
    condition {
      test     = "StringEquals"
      variable = "${local.github}:repository_id"
      values   = [var.repository.id]
    }
  }
}

# The apply role may create a role only in this path and with this boundary.
resource "aws_iam_role" "this" {
  name                 = var.role_name
  path                 = var.role_path
  permissions_boundary = "arn:${data.aws_partition.current.partition}:iam::${data.aws_caller_identity.current.account_id}:policy/${var.role_boundary_name}"
  assume_role_policy   = data.aws_iam_policy_document.assume_role.json
  max_session_duration = 3600
}

# The calls that the definition names, as a function gets them.
data "aws_iam_policy_document" "connections" {
  dynamic "statement" {
    for_each = var.policy_statements
    content {
      effect    = statement.value.effect
      actions   = statement.value.actions
      resources = statement.value.resources
    }
  }
}

# Tests that make only calls which are open to anyone need no leave, and AWS takes no empty policy.
resource "aws_iam_role_policy" "connections" {
  count  = length(var.policy_statements) > 0 ? 1 : 0
  name   = "connections"
  role   = aws_iam_role.this.name
  policy = data.aws_iam_policy_document.connections.json
}
