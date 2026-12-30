terraform {
  required_providers {
    aws = {
      source = "hashicorp/aws"
    }
  }
}

data "aws_region" "current" {}
data "aws_partition" "current" {}
data "aws_caller_identity" "current" {}

locals {
  # The ADOT collector layer is published per region by AWS (account
  # 901920570463). Version 0-156-0, layer revision 4, was confirmed against the
  # sandbox account; bump both here, in one place.
  #
  # Stated limit: the layer account publishes in commercial regions only, so
  # the default layer ARN keeps the literal "aws" partition. The managed policy
  # ARNs below do follow the partition.
  adot_layer_arn = coalesce(
    var.adot_layer_arn,
    "arn:aws:lambda:${data.aws_region.current.region}:901920570463:layer:aws-otel-collector-arm64-ver-0-156-0:4",
  )

  callers = length(var.callers) > 0 ? { RDK_CALLERS = jsonencode(var.callers) } : {}
}

resource "aws_cloudwatch_log_group" "this" {
  name              = var.log_group_name
  retention_in_days = var.log_retention_days
}

# A policy document rather than an encoded literal: the data source checks the
# policy's shape at plan time and normalises the JSON, so it never shows a
# spurious diff.
data "aws_iam_policy_document" "assume_role" {
  statement {
    effect  = "Allow"
    actions = ["sts:AssumeRole"]
    principals {
      type        = "Service"
      identifiers = ["lambda.amazonaws.com"]
    }
  }
}

# The apply role may create a role only in this path and with this boundary. The
# boundary is the most the role may do, whatever is attached to it: a new kind of
# access needs adding there (the roles stack) as well as here.
resource "aws_iam_role" "this" {
  name                 = var.role_name
  path                 = var.role_path
  permissions_boundary = "arn:${data.aws_partition.current.partition}:iam::${data.aws_caller_identity.current.account_id}:policy/${var.role_boundary_name}"
  assume_role_policy   = data.aws_iam_policy_document.assume_role.json
}

# This policy also allows logs:CreateLogGroup, on every group. The boundary does
# not, so the function cannot create its log group again after it is destroyed.
resource "aws_iam_role_policy_attachment" "basic_execution" {
  role       = aws_iam_role.this.name
  policy_arn = "arn:${data.aws_partition.current.partition}:iam::aws:policy/service-role/AWSLambdaBasicExecutionRole"
}

resource "aws_iam_role_policy_attachment" "xray" {
  role       = aws_iam_role.this.name
  policy_arn = "arn:${data.aws_partition.current.partition}:iam::aws:policy/AWSXRayDaemonWriteAccess"
}

# Access granted by connections to other resources. Built with a policy
# document for the same reason as assume_role, and created only when there is
# something to grant, because an IAM policy cannot have no statements.
data "aws_iam_policy_document" "connections" {
  dynamic "statement" {
    for_each = var.policy_statements
    content {
      effect    = statement.value.effect
      actions   = statement.value.actions
      resources = statement.value.resources

      dynamic "condition" {
        for_each = statement.value.conditions
        content {
          test     = condition.value.test
          variable = condition.value.variable
          values   = condition.value.values
        }
      }
    }
  }
}

# Stated limit: IAM is eventually consistent, so for a few seconds after this
# policy is created the function may still see AccessDenied, even though
# depends_on makes the function wait for the policy resource. Callers that
# invoke straight after the first apply should retry.
resource "aws_iam_role_policy" "connections" {
  count  = length(var.policy_statements) > 0 ? 1 : 0
  name   = "connections"
  role   = aws_iam_role.this.name
  policy = data.aws_iam_policy_document.connections.json
}

# What modules of the user's let the function do, by the name of the module: whole
# policies, written by rdk. The boundary allows only what an administrator approved.
resource "aws_iam_role_policy" "access" {
  for_each = var.access_policies
  name     = "access-${each.key}"
  role     = aws_iam_role.this.name
  policy   = each.value
}

resource "aws_lambda_function" "this" {
  function_name = var.name
  description   = var.description
  role          = aws_iam_role.this.arn

  runtime       = "provided.al2023"
  architectures = ["arm64"]
  handler       = "bootstrap"

  filename         = var.zip_path
  source_code_hash = filebase64sha256(var.zip_path)

  memory_size = var.memory_mb
  timeout     = var.timeout_seconds
  layers      = [local.adot_layer_arn]

  # Declares the link to the explicit log group; depends_on only orders creation.
  logging_config {
    log_group = aws_cloudwatch_log_group.this.name
    # Required alongside log_group. JSON because the bootstrap logs with slog's
    # JSON handler, so Lambda passes those lines through as structured logs.
    log_format = "JSON"
  }

  tracing_config {
    mode = "Active"
  }

  # Never empty, and never left out, as rdk's own two are always there. The provider hides
  # a change from no variables to some if any of them is not known until the apply, as when
  # what a connection leads to is new. The first variables were then not set, though the
  # apply succeeded, or it failed if anything else about the function changed. From one
  # variable to others there is no such trouble. No name is in two of these: rdk refuses that.
  environment {
    variables = merge(var.variables, var.connection_values, { RDK_ENVIRONMENT = var.environment.name, RDK_ENVIRONMENT_TYPE = var.environment.type }, local.callers)
  }

  # The log group must exist first, or Lambda creates its own unmanaged one
  # (without our retention) on first invocation.
  depends_on = [
    aws_cloudwatch_log_group.this,
    aws_iam_role_policy_attachment.basic_execution,
    aws_iam_role_policy_attachment.xray,
    # So the first invocation already has the access its connections grant.
    aws_iam_role_policy.connections,
    aws_iam_role_policy.access,
  ]
}

# What AWS counts as an error: the function crashed, ran out of time or returned an error to AWS.
# An error of the user's code behind an API or a queue is none, as rdk's code answers it. The
# API's alarm, or the queue's, is about that.
resource "aws_cloudwatch_metric_alarm" "errors" {
  alarm_name = var.errors_alarm_name
  alarm_description = join(" ", [
    "The function ${var.name} crashed, ran out of time or returned an error to AWS${var.alarm.errors == 1 ? "" : ", ${var.alarm.errors} times or more"} in 5 minutes.",
    "See its log, ${var.log_group_name}.",
  ])

  namespace   = "AWS/Lambda"
  metric_name = "Errors"
  dimensions  = { FunctionName = aws_lambda_function.this.function_name }
  statistic   = "Sum"
  period      = 300

  comparison_operator = "GreaterThanOrEqualToThreshold"
  threshold           = var.alarm.errors
  evaluation_periods  = 1
  treat_missing_data  = "notBreaching"

  actions_enabled = var.alarm.send
  alarm_actions   = var.alarm_topic == "" ? [] : [var.alarm_topic]
  ok_actions      = var.alarm_topic == "" ? [] : [var.alarm_topic]
}
