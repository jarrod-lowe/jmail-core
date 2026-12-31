output "arn" {
  value       = aws_dynamodb_table.this.arn
  description = "Table ARN."
}

output "name" {
  value       = aws_dynamodb_table.this.name
  description = "Table name."
}

locals {
  shown = {
    namespace  = "AWS/DynamoDB"
    dimensions = { TableName = aws_dynamodb_table.this.name }
    region     = aws_dynamodb_table.this.region
  }
}

# What belongs on the project's dashboard (DD-62): the alarms, and the lines for each of its graphs.
# The graphs are in the module of the kind dashboard.
output "dashboard" {
  value = {
    alarms = concat(
      aws_cloudwatch_metric_alarm.unsent[*].arn,
      aws_cloudwatch_metric_alarm.waiting[*].arn,
      aws_cloudwatch_metric_alarm.behind[*].arn,
      aws_cloudwatch_metric_alarm.relay_errors[*].arn,
    )
    lines = {
      table_used = [
        merge(local.shown, { metric = "ConsumedReadCapacityUnits", part = "reads" }),
        merge(local.shown, { metric = "ConsumedWriteCapacityUnits", part = "writes" }),
      ]
      table_refused = [
        merge(local.shown, { metric = "ReadThrottleEvents", part = "reads" }),
        merge(local.shown, { metric = "WriteThrottleEvents", part = "writes" }),
      ]
      # The relay is a function like others, and its queues are queues.
      function_runs     = [for f in aws_lambda_function.relay : merge(local.shown, { namespace = "AWS/Lambda", metric = "Invocations", dimensions = { FunctionName = f.function_name } })]
      function_failures = [for f in aws_lambda_function.relay : merge(local.shown, { namespace = "AWS/Lambda", metric = "Errors", dimensions = { FunctionName = f.function_name } })]
      function_time     = [for f in aws_lambda_function.relay : merge(local.shown, { namespace = "AWS/Lambda", metric = "Duration", dimensions = { FunctionName = f.function_name } })]
      queue_set_aside   = [for q in aws_sqs_queue.unsent : merge(local.shown, { namespace = "AWS/SQS", metric = "ApproximateNumberOfMessagesVisible", dimensions = { QueueName = q.name } })]
    }
  }
  description = "What the project's dashboard shows of this table: ARNs of alarms, and lines for graphs."
}
