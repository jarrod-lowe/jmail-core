# What sends the table's events to buses (DD-64): one function, the relay, whatever the number of events,
# and its two queues. All of it is only there while a definition connects the table to a bus.

data "aws_partition" "current" {
  count = local.sends
}

data "aws_caller_identity" "current" {
  count = local.sends
}

locals {
  sends = var.relay == null ? 0 : 1

  # The longest that SQS keeps a message for, in seconds.
  fourteen_days = 14 * 24 * 60 * 60

  # The relay's own default, in minutes. Only others are in its settings, which have little room.
  day         = 24 * 60
  keep_trying = local.sends == 0 ? {} : { for e in var.relay.events : e => try(var.retries[e].keep_trying_minutes, local.day) }

  relay_timeout = 60 # seconds

  # Whoever takes the table's last event away takes the queues away too, so the apply role has to be let
  # delete them. It may delete only a queue with this tag.
  relay_tags = { Purpose = "Events of the table ${var.name} that no bus has taken", "rdk:deletable" = "true" }
}

resource "aws_cloudwatch_log_group" "relay" {
  count             = local.sends
  name              = var.relay_names.log_group
  retention_in_days = 30
}

data "aws_iam_policy_document" "relay_assume_role" {
  count = local.sends
  statement {
    actions = ["sts:AssumeRole"]
    principals {
      type        = "Service"
      identifiers = ["lambda.amazonaws.com"]
    }
  }
}

resource "aws_iam_role" "relay" {
  count                = local.sends
  name                 = var.relay_names.role
  path                 = var.role_path
  permissions_boundary = "arn:${data.aws_partition.current[0].partition}:iam::${data.aws_caller_identity.current[0].account_id}:policy/${var.role_boundary_name}"
  assume_role_policy   = data.aws_iam_policy_document.relay_assume_role[0].json
}

# All that the relay may do. It cannot read or write the table itself.
data "aws_iam_policy_document" "relay" {
  count = local.sends

  statement {
    sid       = "ReadTheStream"
    actions   = ["dynamodb:DescribeStream", "dynamodb:GetRecords", "dynamodb:GetShardIterator"]
    resources = [aws_dynamodb_table.this.stream_arn]
  }

  # AWS has no way to hold this to one table. It shows only the names of streams.
  statement {
    sid       = "FindTheStream"
    actions   = ["dynamodb:ListStreams"]
    resources = ["*"]
  }

  statement {
    sid       = "SendToTheBuses"
    actions   = ["events:PutRawEvents"]
    resources = sort(values(var.buses))
  }

  statement {
    sid       = "ReadWhatWaits"
    actions   = ["sqs:ChangeMessageVisibility", "sqs:DeleteMessage", "sqs:GetQueueAttributes", "sqs:ReceiveMessage"]
    resources = [aws_sqs_queue.waiting[0].arn]
  }

  statement {
    sid       = "KeepWhatNoBusTook"
    actions   = ["sqs:SendMessage"]
    resources = [aws_sqs_queue.unsent[0].arn, aws_sqs_queue.waiting[0].arn]
  }

  statement {
    sid       = "Log"
    actions   = ["logs:CreateLogStream", "logs:PutLogEvents"]
    resources = ["${aws_cloudwatch_log_group.relay[0].arn}:*"]
  }
}

resource "aws_iam_role_policy" "relay" {
  count  = local.sends
  name   = "relay"
  role   = aws_iam_role.relay[0].name
  policy = data.aws_iam_policy_document.relay[0].json
}

# Events that a bus did not take, until the relay tries them again. The relay sets each wait but the
# first. The queue's own is for when the relay crashed: 6 times its timeout, as AWS recommends.
resource "aws_sqs_queue" "waiting" {
  count                      = local.sends
  name                       = var.relay_names.waiting
  message_retention_seconds  = local.fourteen_days
  max_message_size           = 1024 * 1024
  delay_seconds              = 60
  visibility_timeout_seconds = 6 * local.relay_timeout
  sqs_managed_sse_enabled    = true
  tags                       = local.relay_tags
}

# Events that no bus took for as long as the policy says, and notes of what could not be sent at all.
resource "aws_sqs_queue" "unsent" {
  count                     = local.sends
  name                      = var.relay_names.unsent
  message_retention_seconds = local.fourteen_days
  max_message_size          = 1024 * 1024
  sqs_managed_sse_enabled   = true
  tags                      = local.relay_tags
}

resource "aws_sqs_queue_redrive_allow_policy" "unsent" {
  count     = local.sends
  queue_url = aws_sqs_queue.unsent[0].id

  redrive_allow_policy = jsonencode({
    redrivePermission = "byQueue"
    sourceQueueArns   = [aws_sqs_queue.waiting[0].arn]
  })
}

# The relay moves an event itself once its time is over, after 27 tries at most. This is for when it
# crashes on one each time. It also makes SQS's own redrive work.
resource "aws_sqs_queue_redrive_policy" "waiting" {
  count     = local.sends
  queue_url = aws_sqs_queue.waiting[0].id

  redrive_policy = jsonencode({
    deadLetterTargetArn = aws_sqs_queue.unsent[0].arn
    maxReceiveCount     = 100
  })

  # SQS refuses a queue that the other one does not allow.
  depends_on = [aws_sqs_queue_redrive_allow_policy.unsent]
}

resource "aws_lambda_function" "relay" {
  count         = local.sends
  function_name = var.relay_names.function
  description   = "rdk's own: sends the events of the table ${var.name} to event buses"
  role          = aws_iam_role.relay[0].arn

  runtime       = "provided.al2023"
  architectures = ["arm64"]
  handler       = "bootstrap"

  filename         = var.relay.zip_path
  source_code_hash = filebase64sha256(var.relay.zip_path)

  memory_size = 256
  timeout     = local.relay_timeout

  logging_config {
    log_group  = aws_cloudwatch_log_group.relay[0].name
    log_format = "JSON"
  }

  environment {
    variables = {
      BUSES         = jsonencode(var.buses)
      KEEP_TRYING   = jsonencode({ for e, minutes in local.keep_trying : e => minutes if minutes != local.day })
      WAITING_QUEUE = aws_sqs_queue.waiting[0].url
      UNSENT_QUEUE  = aws_sqs_queue.unsent[0].url
    }
  }

  # So that the first call already has its access, and the queues that ask for its events get the first one.
  depends_on = [aws_iam_role_policy.relay, var.listeners]
}

resource "aws_lambda_event_source_mapping" "stream" {
  count             = local.sends
  event_source_arn  = aws_dynamodb_table.this.stream_arn
  function_name     = aws_lambda_function.relay[0].arn
  starting_position = "TRIM_HORIZON" # all that the stream has, so that no change is lost while this is made

  # A short wait makes the calls fewer and fuller.
  batch_size                         = 100
  maximum_batching_window_in_seconds = 1

  # The relay says from which record on to try again. With no limit of tries or of age, AWS tries until
  # the record leaves the stream, after 24 hours.
  function_response_types        = ["ReportBatchItemFailures"]
  bisect_batch_on_function_error = true
  maximum_retry_attempts         = -1
  maximum_record_age_in_seconds  = -1

  # They save calls, and decide nothing: the relay does every test again.
  dynamic "filter_criteria" {
    for_each = length(var.relay.filters) > 0 ? [var.relay.filters] : []
    content {
      dynamic "filter" {
        for_each = filter_criteria.value
        content {
          pattern = filter.value
        }
      }
    }
  }

  # AWS refuses the mapping if the role cannot read the stream. An event that a bus refuses at once
  # must have all of the waiting queue behind it.
  depends_on = [aws_iam_role_policy.relay, aws_sqs_queue_redrive_policy.waiting]
}

resource "aws_lambda_event_source_mapping" "waiting" {
  count                              = local.sends
  event_source_arn                   = aws_sqs_queue.waiting[0].arn
  function_name                      = aws_lambda_function.relay[0].arn
  batch_size                         = 100
  maximum_batching_window_in_seconds = 1
  function_response_types            = ["ReportBatchItemFailures"]

  scaling_config {
    maximum_concurrency = 5
  }

  depends_on = [aws_iam_role_policy.relay, aws_sqs_queue_redrive_policy.waiting]
}

locals {
  # An alarm is over after so many good minutes, so that one that comes and goes sends less.
  good_minutes = 5
}

# As the queue's own alarm for set-aside messages does, it stays as it is while SQS gives no numbers,
# which is while nothing touches the queue. The events are still there then.
resource "aws_cloudwatch_metric_alarm" "unsent" {
  count      = local.sends
  alarm_name = var.relay_names.unsent_alarm
  alarm_description = join(" ", [
    "${var.alarm.unsent == 1 ? "An event" : "${var.alarm.unsent} events or more"} of the table ${var.name} did not reach the event bus, and nothing tries again.",
    "The relay's log, ${var.relay_names.log_group}, says why.",
    "Once that is fixed, send the events again from ${var.relay_names.unsent}, as rdk-managed/README.md says.",
  ])

  namespace   = "AWS/SQS"
  metric_name = "ApproximateNumberOfMessagesVisible"
  dimensions  = { QueueName = aws_sqs_queue.unsent[0].name }
  statistic   = "Maximum"
  period      = 60

  comparison_operator = "GreaterThanOrEqualToThreshold"
  threshold           = var.alarm.unsent
  evaluation_periods  = local.good_minutes
  datapoints_to_alarm = 1
  treat_missing_data  = "ignore"

  actions_enabled = var.alarm.send
  alarm_actions   = var.alarm_topic == "" ? [] : [var.alarm_topic]
  ok_actions      = var.alarm_topic == "" ? [] : [var.alarm_topic]
}

# Not SQS's age of the oldest message, which leaves out one that was received three times. An event is
# in the first number for a moment, and in the second while it waits for its next try.
resource "aws_cloudwatch_metric_alarm" "waiting" {
  count      = local.sends
  alarm_name = var.relay_names.waiting_alarm
  alarm_description = join(" ", [
    "For ${var.alarm.waiting_minutes} ${var.alarm.waiting_minutes == 1 ? "minute" : "minutes"}, events of the table ${var.name} have waited for the event bus to take them.",
    "The relay tries again by itself, and its log, ${var.relay_names.log_group}, says what the bus answers.",
  ])

  metric_query {
    id          = "waiting"
    expression  = "visible + hidden"
    label       = "Events that wait"
    return_data = true
  }

  dynamic "metric_query" {
    for_each = { visible = "ApproximateNumberOfMessagesVisible", hidden = "ApproximateNumberOfMessagesNotVisible" }
    content {
      id = metric_query.key
      metric {
        namespace   = "AWS/SQS"
        metric_name = metric_query.value
        dimensions  = { QueueName = aws_sqs_queue.waiting[0].name }
        stat        = "Maximum"
        period      = 60
      }
    }
  }

  comparison_operator = "GreaterThanOrEqualToThreshold"
  threshold           = 1
  evaluation_periods  = var.alarm.waiting_minutes
  treat_missing_data  = "notBreaching"

  actions_enabled = var.alarm.send
  alarm_actions   = var.alarm_topic == "" ? [] : [var.alarm_topic]
  ok_actions      = var.alarm_topic == "" ? [] : [var.alarm_topic]
}

resource "aws_cloudwatch_metric_alarm" "behind" {
  count      = local.sends
  alarm_name = var.relay_names.behind_alarm
  alarm_description = join(" ", [
    "The relay of the table ${var.name} is ${var.alarm.behind_minutes} ${var.alarm.behind_minutes == 1 ? "minute" : "minutes"} or more behind the table's changes.",
    "A change that it has not read after 24 hours gives no event, and is lost.",
    "See its log, ${var.relay_names.log_group}. If it only has too much to do, a filter for each event helps most.",
  ])

  namespace   = "AWS/Lambda"
  metric_name = "IteratorAge"
  dimensions  = { FunctionName = aws_lambda_function.relay[0].function_name }
  statistic   = "Maximum"
  period      = 60

  comparison_operator = "GreaterThanOrEqualToThreshold"
  threshold           = var.alarm.behind_minutes * 60 * 1000 # the metric is in milliseconds
  evaluation_periods  = local.good_minutes
  datapoints_to_alarm = 1
  treat_missing_data  = "notBreaching"

  actions_enabled = var.alarm.send
  alarm_actions   = var.alarm_topic == "" ? [] : [var.alarm_topic]
  ok_actions      = var.alarm_topic == "" ? [] : [var.alarm_topic]
}

resource "aws_cloudwatch_metric_alarm" "relay_errors" {
  count      = local.sends
  alarm_name = var.relay_names.errors_alarm
  alarm_description = join(" ", [
    "The relay of the table ${var.name} crashed or ran out of time${var.alarm.relay_errors == 1 ? "" : ", ${var.alarm.relay_errors} times or more"} in 5 minutes.",
    "AWS tries the same changes again, for up to 24 hours. See its log, ${var.relay_names.log_group}.",
  ])

  namespace   = "AWS/Lambda"
  metric_name = "Errors"
  dimensions  = { FunctionName = aws_lambda_function.relay[0].function_name }
  statistic   = "Sum"
  period      = 300

  comparison_operator = "GreaterThanOrEqualToThreshold"
  threshold           = var.alarm.relay_errors
  evaluation_periods  = 1
  treat_missing_data  = "notBreaching"

  actions_enabled = var.alarm.send
  alarm_actions   = var.alarm_topic == "" ? [] : [var.alarm_topic]
  ok_actions      = var.alarm_topic == "" ? [] : [var.alarm_topic]
}
