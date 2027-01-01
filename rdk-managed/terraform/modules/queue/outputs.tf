output "arn" {
  value       = aws_sqs_queue.this.arn
  description = "Queue ARN."
}

output "name" {
  value       = aws_sqs_queue.this.name
  description = "Queue name."
}

output "url" {
  value       = aws_sqs_queue.this.url
  description = "Queue address, for code that sends."
}

# From variables only, as the function gets it, and this module depends on the function.
output "for_function" {
  value       = { name = var.name, waits_seconds = var.retry.waits_seconds }
  description = "What the function's code has to know of the queue: its name, and the wait after each failed try."
}

# For subscriber/, which the root module calls for each. They come after the role's policy, so that the first event can be
# delivered.
output "subscriptions" {
  value = { for key, e in var.events : key => {
    name                = var.event_names[key]
    bus                 = e.bus
    names               = e.names
    data                = e.data
    queue               = aws_sqs_queue.this.arn
    undelivered         = aws_sqs_queue.undelivered[0].arn
    role                = aws_iam_role.delivery[0].arn
    keep_trying_minutes = try(var.retries[key].keep_trying_minutes, 1440)
  } }
  description = "What each subscriber has to be, for each key of events."

  depends_on = [aws_iam_role_policy.delivery]
}

locals {
  shown = {
    namespace  = "AWS/SQS"
    dimensions = { QueueName = aws_sqs_queue.this.name }
    region     = aws_sqs_queue.this.region
  }
}

# What belongs on the project's dashboard (DD-62): the alarms, and the lines for each of its graphs.
# The graphs are in the module of the kind dashboard.
output "dashboard" {
  value = {
    alarms = concat(aws_cloudwatch_metric_alarm.set_aside[*].arn, aws_cloudwatch_metric_alarm.waiting[*].arn, aws_cloudwatch_metric_alarm.stopped[*].arn, aws_cloudwatch_metric_alarm.undelivered[*].arn, aws_cloudwatch_metric_alarm.unrecorded[*].arn)
    lines = {
      # SQS leaves the messages that are delayed out of the first number.
      queue_waiting = concat(
        [merge(local.shown, { metric = "ApproximateNumberOfMessagesVisible" })],
        var.delay.delay_seconds > 0 ? [merge(local.shown, { metric = "ApproximateNumberOfMessagesDelayed", part = "delayed" })] : [],
      )
      queue_oldest    = [merge(local.shown, { metric = "ApproximateAgeOfOldestMessage" })]
      queue_set_aside = concat(
        [for q in aws_sqs_queue.set_aside : merge(local.shown, { metric = "ApproximateNumberOfMessagesVisible", dimensions = { QueueName = q.name } })],
        [for q in aws_sqs_queue.undelivered : merge(local.shown, { metric = "ApproximateNumberOfMessagesVisible", dimensions = { QueueName = q.name }, part = "undelivered" })],
      )
    }
  }
  description = "What the project's dashboard shows of this queue: ARNs of alarms, and lines for graphs."
}
