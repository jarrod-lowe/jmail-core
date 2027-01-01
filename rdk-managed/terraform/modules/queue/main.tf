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
  # The function's timeout is known in a plan, and its ARN may not be, so this is what says
  # whether there is a function.
  has_function = var.function_timeout_seconds != null

  # SQS takes only letters, digits, spaces and + - = . _ : / @ in a tag's value, and up to 256
  # characters. A description that it takes is the tag as it is. In any other, what it does not
  # take is a space, and the end is cut. If that leaves nothing, the tag is the queue's name.
  # The count is in a pattern because substr counts some letters together.
  purpose = can(regex("^[\\p{L}\\p{Z}\\p{N}_.:/=+@-]{0,256}$", var.description)) ? var.description : coalesce(
    trimspace(regex("^.{0,256}", trimspace(replace(var.description, "/[^\\p{L}\\p{N}_.:/=+@-]+/", " ")))),
    var.name,
  )

  # SQS cannot protect a queue from being deleted. The apply role does: it may delete only a
  # queue with this tag. The provider puts the project's own tags beside it.
  tags = merge({ Purpose = local.purpose }, var.deletion_protection ? {} : { "rdk:deletable" = "true" })

  # The longest that SQS keeps a message for.
  fourteen_days = 14 * 24 * 60 * 60

  events = "arn:${data.aws_partition.current.partition}:events:${data.aws_region.current.region}:${data.aws_caller_identity.current.account_id}:rule/"
  roles  = "arn:${data.aws_partition.current.partition}:iam::${data.aws_caller_identity.current.account_id}:role/"

  # EventBridge leaves the name of the default bus out of a rule's ARN.
  rules        = [for s in values(var.senders) : join("", [local.events, contains(["default", ""], coalesce(s.bus, "default")) ? "" : "${s.bus}/", s.rule]) if s.rule != null]
  role_senders = [for s in values(var.senders) : "${local.roles}${s.role}" if s.role != null]
}

resource "aws_sqs_queue" "this" {
  name                      = var.name
  message_retention_seconds = local.fourteen_days
  sqs_managed_sse_enabled   = true

  # Only for new messages: a change of it does not count for those that are in the queue already.
  delay_seconds = var.delay.delay_seconds

  # How long a message is hidden after the function got it, if the function does not say
  # otherwise. 6 times the function's timeout is what AWS recommends. The function sets the
  # wait after a failed try itself, so this counts only when it crashed or ran out of time.
  visibility_timeout_seconds = local.has_function ? 6 * var.function_timeout_seconds : null

  tags = local.tags
}

# Messages whose last try failed. SQS counts the 14 days from when a message was first sent.
resource "aws_sqs_queue" "set_aside" {
  count                     = local.has_function ? 1 : 0
  name                      = var.set_aside_name
  message_retention_seconds = local.fourteen_days
  sqs_managed_sse_enabled   = true
  tags                      = local.tags
}

resource "aws_sqs_queue_redrive_allow_policy" "set_aside" {
  count     = local.has_function ? 1 : 0
  queue_url = aws_sqs_queue.set_aside[0].id

  redrive_allow_policy = jsonencode({
    redrivePermission = "byQueue"
    sourceQueueArns   = [aws_sqs_queue.this.arn]
  })
}

# Not an argument of the queue: to leave that out would not take the policy away again when the
# function goes, and the queue would refer to one that is gone.
resource "aws_sqs_queue_redrive_policy" "this" {
  count     = local.has_function ? 1 : 0
  queue_url = aws_sqs_queue.this.id

  # The first try, and one after each wait.
  redrive_policy = jsonencode({
    deadLetterTargetArn = aws_sqs_queue.set_aside[0].arn
    maxReceiveCount     = length(var.retry.waits_seconds) + 1
  })

  # SQS refuses a queue that the other one does not allow.
  depends_on = [aws_sqs_queue_redrive_allow_policy.set_aside]
}

data "aws_iam_policy_document" "handle" {
  count = local.has_function ? 1 : 0

  statement {
    actions   = ["sqs:ChangeMessageVisibility", "sqs:DeleteMessage", "sqs:GetQueueAttributes", "sqs:ReceiveMessage"]
    resources = [aws_sqs_queue.this.arn]
  }
}

# Lambda reads the queue with the function's own role.
resource "aws_iam_role_policy" "handle" {
  count  = local.has_function ? 1 : 0
  name   = "queue-${var.name}"
  role   = var.function_role_name
  policy = data.aws_iam_policy_document.handle[0].json
}

resource "aws_lambda_event_source_mapping" "this" {
  count            = local.has_function ? 1 : 0
  event_source_arn = aws_sqs_queue.this.arn
  function_name    = var.function_arn
  batch_size       = var.messages_per_call
  enabled          = true

  # The function says which messages failed, and SQS deletes the others.
  function_response_types = ["ReportBatchItemFailures"]

  scaling_config {
    maximum_concurrency = var.max_concurrent
  }

  # AWS refuses the mapping if the role cannot read the queue. And without the redrive policy a
  # message would be tried for 14 days, and then deleted.
  depends_on = [aws_iam_role_policy.handle, aws_sqs_queue_redrive_policy.this]

  # An administrator stops the queue with AWS's own switch on this trigger, and a deployment
  # leaves that as it is (DD-73).
  lifecycle {
    ignore_changes = [enabled]
  }
}

data "aws_iam_policy_document" "senders" {
  count = length(var.senders) > 0 ? 1 : 0

  dynamic "statement" {
    for_each = length(local.rules) > 0 ? [local.rules] : []
    content {
      sid       = "Rules"
      actions   = ["sqs:SendMessage"]
      resources = [aws_sqs_queue.this.arn]
      principals {
        type        = "Service"
        identifiers = ["events.amazonaws.com"]
      }
      condition {
        test     = "ArnEquals"
        variable = "aws:SourceArn"
        values   = statement.value
      }
    }
  }

  dynamic "statement" {
    for_each = length(local.role_senders) > 0 ? [local.role_senders] : []
    content {
      sid       = "Roles"
      actions   = ["sqs:SendMessage"]
      resources = [aws_sqs_queue.this.arn]
      principals {
        type        = "AWS"
        identifiers = statement.value
      }
    }
  }
}

resource "aws_sqs_queue_policy" "senders" {
  count     = length(var.senders) > 0 ? 1 : 0
  queue_url = aws_sqs_queue.this.id
  policy    = data.aws_iam_policy_document.senders[0].json
}

locals {
  # SQS gives a number each minute. An alarm goes off at the first bad minute, and is over after
  # five good ones: a look at the set-aside queue hides its messages for a moment, and would
  # else end the alarm and set it off again.
  alarm_minutes = 5

  # While every copy of the function is busy, Lambda may not ask for messages until one is done.
  stopped_minutes = local.has_function ? max(10, ceil(var.function_timeout_seconds / 60) + 5) : null
}

# The first alarm lasts until the queue is empty again, so a later message sends nothing new. SQS
# gives no numbers for a queue that nothing touches, and the messages are still there then. So
# with none, the alarm stays as it is. What empties the queue also makes SQS give numbers again.
resource "aws_cloudwatch_metric_alarm" "set_aside" {
  count      = local.has_function ? 1 : 0
  alarm_name = var.set_aside_alarm_name
  alarm_description = join(" ", [
    "The queue ${var.name} has set aside ${var.alarm.set_aside == 1 ? "a message" : "${var.alarm.set_aside} messages or more"}, whose last try failed.",
    "The log of the function that handles the queue says why.",
    "Once that is fixed, send the messages back from ${var.set_aside_name}, as rdk-managed/README.md says.",
  ])

  namespace   = "AWS/SQS"
  metric_name = "ApproximateNumberOfMessagesVisible"
  dimensions  = { QueueName = aws_sqs_queue.set_aside[0].name }
  statistic   = "Maximum"
  period      = 60

  comparison_operator = "GreaterThanOrEqualToThreshold"
  threshold           = var.alarm.set_aside
  evaluation_periods  = local.alarm_minutes
  datapoints_to_alarm = 1
  treat_missing_data  = "ignore"

  actions_enabled = var.alarm.send
  alarm_actions   = var.alarm_topic == "" ? [] : [var.alarm_topic]
  ok_actions      = var.alarm_topic == "" ? [] : [var.alarm_topic]
}

# AWS counts the time from when a message was sent, until the function has had it three times.
# rdk apply checks that an ordinary message is through its third try by then. The function's
# trigger looks at this queue all the time, so there are always numbers while it can.
resource "aws_cloudwatch_metric_alarm" "waiting" {
  count      = local.has_function ? 1 : 0
  alarm_name = var.waiting_alarm_name
  alarm_description = join(" ", [
    "A message has waited ${var.alarm.oldest_minutes} ${var.alarm.oldest_minutes == 1 ? "minute" : "minutes"} or more in the queue ${var.name}, and is not handled.",
    "See whether the function that handles the queue runs, and whether it keeps up: its errors, its log, and max_concurrent, which is the most copies of it.",
    "The queue may also be stopped, and then another alarm says so.",
  ])

  namespace   = "AWS/SQS"
  metric_name = "ApproximateAgeOfOldestMessage"
  dimensions  = { QueueName = aws_sqs_queue.this.name }
  statistic   = "Maximum"
  period      = 60

  comparison_operator = "GreaterThanOrEqualToThreshold"
  threshold           = 60 * var.alarm.oldest_minutes
  evaluation_periods  = local.alarm_minutes
  datapoints_to_alarm = 1
  treat_missing_data  = "notBreaching"

  actions_enabled = var.alarm.send
  alarm_actions   = var.alarm_topic == "" ? [] : [var.alarm_topic]
  ok_actions      = var.alarm_topic == "" ? [] : [var.alarm_topic]
}

# A trigger that works asks for messages in every minute, also when the queue is empty. SQS gives a 0
# for a minute in which nothing asked. It has no numbers yet for a new queue, and may stop giving them
# for one that has been quiet for long. The alarm then stays as it is.
resource "aws_cloudwatch_metric_alarm" "stopped" {
  count      = local.has_function ? 1 : 0
  alarm_name = var.stopped_alarm_name
  alarm_description = join(" ", [
    "The queue ${var.name} is stopped: nothing has asked for its messages for ${local.stopped_minutes} minutes.",
    "If nobody stopped it on purpose, look at the trigger of the function that handles the queue.",
    "Messages wait, and SQS deletes each one 14 days after it was sent.",
    "To start the queue, do as rdk-managed/README.md says.",
  ])

  metric_query {
    id          = "asked"
    label       = "Times that something asked for messages"
    expression  = "empty + received"
    return_data = true
  }

  dynamic "metric_query" {
    for_each = { empty = "NumberOfEmptyReceives", received = "NumberOfMessagesReceived" }
    content {
      id = metric_query.key
      metric {
        namespace   = "AWS/SQS"
        metric_name = metric_query.value
        dimensions  = { QueueName = aws_sqs_queue.this.name }
        stat        = "Sum"
        period      = 60
      }
    }
  }

  comparison_operator = "LessThanOrEqualToThreshold"
  threshold           = 0
  evaluation_periods  = local.stopped_minutes
  datapoints_to_alarm = local.stopped_minutes
  treat_missing_data  = "ignore"

  actions_enabled = var.alarm.send
  alarm_actions   = var.alarm_topic == "" ? [] : [var.alarm_topic]
  ok_actions      = var.alarm_topic == "" ? [] : [var.alarm_topic]
}
