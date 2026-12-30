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
  # AWS takes only these characters in a tag's value, and up to 256 of them. A description that it
  # takes is the tag as it is. In any other, what it does not take is a space, and the end is cut.
  # If that leaves nothing, the tag is the name.
  purpose = can(regex("^[a-zA-Z0-9 _.:/=+@-]{0,256}$", var.description)) ? var.description : coalesce(
    trimspace(regex("^.{0,256}", trimspace(replace(var.description, "/[^a-zA-Z0-9_.:/=+@-]+/", " ")))),
    var.name,
  )
}

# People connect and listen with a login token, and only AWS roles send. There is no API key.
# AppSync's own log is off: it could have login tokens in it.
resource "aws_appsync_api" "this" {
  name = var.name

  event_config {
    auth_provider {
      auth_type = "AMAZON_COGNITO_USER_POOLS"

      cognito_config {
        user_pool_id = var.pool_id
        aws_region   = data.aws_region.current.region
      }
    }

    auth_provider {
      auth_type = "AWS_IAM"
    }

    connection_auth_mode {
      auth_type = "AMAZON_COGNITO_USER_POOLS"
    }

    default_subscribe_auth_mode {
      auth_type = "AMAZON_COGNITO_USER_POOLS"
    }

    default_publish_auth_mode {
      auth_type = "AWS_IAM"
    }
  }

  tags = {
    Purpose = local.purpose
  }

  # Checked here, before there is an API, as well as by rdk apply: a fault in rdk stops the
  # deployment and does not let more people listen. The function needs both to tell who may. These
  # are not conditions on the variables, as Terraform checks those when it destroys, too.
  lifecycle {
    precondition {
      condition     = startswith(var.issuer, "https://") && can(regex("^\\S+$", var.scope))
      error_message = "The check of who may listen needs the user pool that issues the login tokens, and one scope. This is a fault in rdk, so please report it."
    }
  }
}

data "aws_iam_policy_document" "assume_role" {
  statement {
    effect  = "Allow"
    actions = ["sts:AssumeRole"]
    principals {
      type        = "Service"
      identifiers = ["appsync.amazonaws.com"]
    }
  }
}

resource "aws_iam_role" "this" {
  name                 = var.role_name
  path                 = var.role_path
  permissions_boundary = "arn:${data.aws_partition.current.partition}:iam::${data.aws_caller_identity.current.account_id}:policy/${var.role_boundary_name}"
  assume_role_policy   = data.aws_iam_policy_document.assume_role.json
}

data "aws_iam_policy_document" "call" {
  statement {
    actions   = ["lambda:InvokeFunction"]
    resources = [var.function_arn]
  }
}

resource "aws_iam_role_policy" "call" {
  name   = "call-${var.name}"
  role   = aws_iam_role.this.name
  policy = data.aws_iam_policy_document.call.json
}

# How AppSync calls the function. AWS takes no dashes in its name.
resource "aws_appsync_datasource" "this" {
  api_id           = aws_appsync_api.this.api_id
  name             = replace(var.name, "-", "_")
  type             = "AWS_LAMBDA"
  service_role_arn = aws_iam_role.this.arn

  lambda_config {
    function_arn = var.function_arn
  }

  depends_on = [aws_iam_role_policy.call]
}

# Every channel starts with this. It is made together with the check: AppSync asks the function
# before anyone may listen, and refuses if that does not say yes. So there is no moment, and no
# setting, in which one is there without the other.
resource "aws_appsync_channel_namespace" "this" {
  api_id = aws_appsync_api.this.api_id
  name   = var.name

  handler_configs {
    on_subscribe {
      behavior = "DIRECT"

      integration {
        data_source_name = aws_appsync_datasource.this.name

        lambda_config {
          invoke_type = "REQUEST_RESPONSE"
        }
      }
    }
  }

  tags = {
    Purpose = local.purpose
  }
}

# AppSync counts its own errors among the answers to requests to send. rdk's code sends again.
resource "aws_cloudwatch_metric_alarm" "errors" {
  alarm_name = var.errors_alarm_name
  alarm_description = join(" ", [
    "AWS answered ${var.alarm.errors == 1 ? "a request" : "${var.alarm.errors} requests or more"} to send to the live updates ${var.name} with an error of its own, in 5 minutes.",
    "Messages may not have arrived. The log of each function that sends says which did not, if its code logs that. If it goes on, see AWS's health page.",
  ])

  namespace   = "AWS/AppSync"
  metric_name = "5XXError"
  dimensions  = { EventAPIId = aws_appsync_api.this.api_id }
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
