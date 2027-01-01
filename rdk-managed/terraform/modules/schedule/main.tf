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
  # AWS takes only these characters in a tag's value, and up to 256 of them. A description that it
  # takes is the tag as it is. In any other, what it does not take is a space, and the end is cut.
  # If that leaves nothing, the tag is the name.
  purpose = can(regex("^[a-zA-Z0-9 _.:/=+@-]{0,256}$", var.description)) ? var.description : coalesce(
    trimspace(regex("^.{0,256}", trimspace(replace(var.description, "/[^a-zA-Z0-9_.:/=+@-]+/", " ")))),
    var.name,
  )

  targets = merge(var.function_arns, var.queue_arns)
}

# Only a group can have tags, and AWS counts what its schedules do for the group. So each definition has one.
resource "aws_scheduler_schedule_group" "this" {
  name = var.name

  tags = {
    Purpose = local.purpose
  }
}

# AWS wants the ARN of the group here, and not that of a schedule. So nobody else's schedule can use the role.
data "aws_iam_policy_document" "assume_role" {
  statement {
    effect  = "Allow"
    actions = ["sts:AssumeRole"]
    principals {
      type        = "Service"
      identifiers = ["scheduler.amazonaws.com"]
    }
    condition {
      test     = "StringEquals"
      variable = "aws:SourceAccount"
      values   = [data.aws_caller_identity.current.account_id]
    }
    condition {
      test     = "StringEquals"
      variable = "aws:SourceArn"
      values   = [aws_scheduler_schedule_group.this.arn]
    }
  }
}

resource "aws_iam_role" "this" {
  name                 = var.role_name
  path                 = var.role_path
  permissions_boundary = "arn:${data.aws_partition.current.partition}:iam::${data.aws_caller_identity.current.account_id}:policy/${var.role_boundary_name}"
  assume_role_policy   = data.aws_iam_policy_document.assume_role.json
}

data "aws_iam_policy_document" "start" {
  dynamic "statement" {
    for_each = length(var.function_arns) > 0 ? [1] : []
    content {
      actions   = ["lambda:InvokeFunction"]
      resources = values(var.function_arns)
    }
  }

  dynamic "statement" {
    for_each = length(var.queue_arns) > 0 ? [1] : []
    content {
      actions   = ["sqs:SendMessage"]
      resources = values(var.queue_arns)
    }
  }
}

resource "aws_iam_role_policy" "start" {
  name   = "start-${var.name}"
  role   = aws_iam_role.this.name
  policy = data.aws_iam_policy_document.start.json
}

# One for each connection, so that one which fails does not hold up the others.
resource "aws_scheduler_schedule" "this" {
  for_each = local.targets

  name       = var.schedule_names[each.key]
  group_name = aws_scheduler_schedule_group.this.name
  # The provider takes up to 512 bytes here. 680 is 510 of them in base64: Terraform counts only characters.
  description = length(base64encode(var.description)) <= 680 ? var.description : local.purpose
  state       = var.enabled ? "ENABLED" : "DISABLED"

  schedule_expression          = var.expression
  schedule_expression_timezone = var.time_zone

  flexible_time_window {
    mode = "OFF"
  }

  target {
    arn      = each.value
    role_arn = aws_iam_role.this.arn
    input    = var.inputs[each.key]

    # The most that AWS has: it keeps trying for 24 hours, if it takes the failure for one that can pass. It
    # drops a run at once if the role may not start the target (measured).
    retry_policy {
      maximum_event_age_in_seconds = 86400
      maximum_retry_attempts       = 185
    }
  }

  depends_on = [aws_iam_role_policy.start]
}

# AWS counts each try that fails. What the function or the queue then does with it
# has alarms of its own.
resource "aws_cloudwatch_metric_alarm" "errors" {
  alarm_name = var.errors_alarm_name
  alarm_description = join(" ", [
    "Within 5 minutes, AWS failed ${var.alarm.errors == 1 ? "" : "${var.alarm.errors} times or more "}to start what the schedule ${var.name} starts.",
    "If the reason can pass, such as a limit, AWS keeps trying for 24 hours. If the role may not start it, that run is lost.",
    "See whether each function or queue that the schedule connects to is there, and whether the role ${var.role_name} may use it. A deployment puts both right.",
  ])

  namespace   = "AWS/Scheduler"
  metric_name = "TargetErrorCount"
  dimensions  = { ScheduleGroup = aws_scheduler_schedule_group.this.name }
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
