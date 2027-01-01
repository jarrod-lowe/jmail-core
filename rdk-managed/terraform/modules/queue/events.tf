# The events that the queue gets from event buses (DD-64): the role with which EventBridge delivers them, a queue for
# the records of those that it could not deliver, and two alarms. All of it is only there while a definition connects
# the queue to a bus. The subscribers themselves are in subscriber/, and the root module makes them one after another.

locals {
  gets_events = length(var.events) > 0 ? 1 : 0

  subscriber_arns = "arn:${data.aws_partition.current.partition}:events:${data.aws_region.current.region}:${data.aws_caller_identity.current.account_id}:subscriber/"
}

data "aws_iam_policy_document" "delivery_trust" {
  count = local.gets_events
  statement {
    actions = ["sts:AssumeRole"]
    principals {
      type        = "Service"
      identifiers = ["events.amazonaws.com"]
    }
    condition {
      test     = "StringEquals"
      variable = "aws:SourceAccount"
      values   = [data.aws_caller_identity.current.account_id]
    }
    # The end of a subscriber's ARN is an id that AWS makes. The last name is for the one with which an
    # administrator sends events again (rdk-managed/README.md). rdk never makes that one.
    condition {
      test     = "ArnLike"
      variable = "aws:SourceArn"
      values   = [for name in concat([for key in sort(keys(var.events)) : var.event_names[key]], ["${var.name}-replay"]) : "${local.subscriber_arns}${name}/*"]
    }
  }
}

resource "aws_iam_role" "delivery" {
  count                = local.gets_events
  name                 = var.event_names.role
  path                 = var.role_path
  permissions_boundary = "arn:${data.aws_partition.current.partition}:iam::${data.aws_caller_identity.current.account_id}:policy/${var.role_boundary_name}"
  assume_role_policy   = data.aws_iam_policy_document.delivery_trust[0].json
}

data "aws_iam_policy_document" "delivery" {
  count = local.gets_events
  statement {
    actions   = ["sqs:SendMessage"]
    resources = [aws_sqs_queue.this.arn, aws_sqs_queue.undelivered[0].arn]
  }
}

resource "aws_iam_role_policy" "delivery" {
  count  = local.gets_events
  name   = "delivery"
  role   = aws_iam_role.delivery[0].name
  policy = data.aws_iam_policy_document.delivery[0].json
}

# AWS's records of events that did not reach the queue. A record has the event's id, and not what is in the event.
# Whoever takes the queue's last connection away takes this away too, so the apply role has to be let delete it. It
# may delete only a queue with this tag.
resource "aws_sqs_queue" "undelivered" {
  count                     = local.gets_events
  name                      = var.event_names.undelivered
  message_retention_seconds = local.fourteen_days
  sqs_managed_sse_enabled   = true
  tags                      = { Purpose = "Records of events that did not reach the queue ${var.name}", "rdk:deletable" = "true" }
}

# As the alarm for set-aside messages does, it stays as it is while SQS gives no numbers.
resource "aws_cloudwatch_metric_alarm" "undelivered" {
  count      = local.gets_events
  alarm_name = var.event_names.undelivered_alarm
  alarm_description = join(" ", [
    "${var.alarm.undelivered == 1 ? "An event" : "${var.alarm.undelivered} events or more"} did not reach the queue ${var.name}, and AWS does not try again.",
    "The records in ${var.event_names.undelivered} say why, and which events. The bus still has them until its retention ends.",
    "To send them again, see rdk-managed/README.md.",
  ])

  namespace   = "AWS/SQS"
  metric_name = "ApproximateNumberOfMessagesVisible"
  dimensions  = { QueueName = aws_sqs_queue.undelivered[0].name }
  statistic   = "Maximum"
  period      = 60

  comparison_operator = "GreaterThanOrEqualToThreshold"
  threshold           = var.alarm.undelivered
  evaluation_periods  = local.alarm_minutes
  datapoints_to_alarm = 1
  treat_missing_data  = "ignore"

  actions_enabled = var.alarm.send
  alarm_actions   = var.alarm_topic == "" ? [] : [var.alarm_topic]
  ok_actions      = var.alarm_topic == "" ? [] : [var.alarm_topic]
}

locals {
  # Each metric of a bus has the name and the id of the bus and of the subscriber, as their ARNs end:
  # https://docs.aws.amazon.com/eventbridge/latest/userguide/eb-custom-bus-observability.html
  subscriber_dimensions = { for i, key in sort(keys(var.events)) : "s${i}" => {
    EventBus   = join("/", slice(split("/", var.events[key].bus), 1, 3))
    Subscriber = join("/", slice(split("/", var.subscribers[key]), 1, 3))
  } }
}

resource "aws_cloudwatch_metric_alarm" "unrecorded" {
  count      = local.gets_events
  alarm_name = var.event_names.unrecorded_alarm
  alarm_description = join(" ", [
    "${var.alarm.unrecorded == 1 ? "An event" : "${var.alarm.unrecorded} events or more"} in 5 minutes did not reach the queue ${var.name}, and AWS could not put a record in ${var.event_names.undelivered} either.",
    "So nothing says which events they were. The bus still has them until its retention ends.",
    "See that ${var.event_names.undelivered} and the role ${var.event_names.role} are as the last deployment made them.",
  ])

  metric_query {
    id          = "unrecorded"
    expression  = "SUM(METRICS())"
    label       = "Events without a record"
    return_data = true
  }

  dynamic "metric_query" {
    for_each = local.subscriber_dimensions
    content {
      id = metric_query.key
      metric {
        namespace   = "AWS/EventsV2"
        metric_name = "OnFailureDestinationFailed"
        dimensions  = metric_query.value
        stat        = "Sum"
        period      = 300
      }
    }
  }

  comparison_operator = "GreaterThanOrEqualToThreshold"
  threshold           = var.alarm.unrecorded
  evaluation_periods  = 1
  treat_missing_data  = "notBreaching"

  actions_enabled = var.alarm.send
  alarm_actions   = var.alarm_topic == "" ? [] : [var.alarm_topic]
  ok_actions      = var.alarm_topic == "" ? [] : [var.alarm_topic]
}
