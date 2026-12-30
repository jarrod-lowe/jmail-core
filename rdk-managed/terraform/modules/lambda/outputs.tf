output "function_arn" {
  value       = aws_lambda_function.this.arn
  description = "Function ARN."
}

output "function_name" {
  value       = aws_lambda_function.this.function_name
  description = "Function name."
}

# Who the function is, for a policy inside a module of the user's. Both are ready
# before the role has any policy, so they can be used for the very thing that the
# function gets access to.
output "role_arn" {
  value       = aws_iam_role.this.arn
  description = "ARN of the function's IAM role."
}

output "role_name" {
  value       = aws_iam_role.this.name
  description = "Name of the function's IAM role, for a policy that a module attaches to it."
}

# Known before the function is there, so what only needs the timeout does not wait for it.
output "timeout_seconds" {
  value       = var.timeout_seconds
  description = "Longest a single invocation may run, in seconds."
}

# From the group itself, so that what reads the log is made after the group, and goes before it.
output "log_group_name" {
  value       = aws_cloudwatch_log_group.this.name
  description = "Name of the function's log group."
}

locals {
  shown = {
    namespace  = "AWS/Lambda"
    dimensions = { FunctionName = aws_lambda_function.this.function_name }
    region     = aws_lambda_function.this.region
  }
}

# What belongs on the project's dashboard (DD-62): the alarms, and the lines for each of its graphs.
# The graphs are in the module of the kind dashboard.
output "dashboard" {
  value = {
    alarms = [aws_cloudwatch_metric_alarm.errors.arn]
    lines = {
      function_runs     = [merge(local.shown, { metric = "Invocations" })]
      function_failures = [merge(local.shown, { metric = "Errors" })]
      function_refused  = [merge(local.shown, { metric = "Throttles" })]
      function_time     = [merge(local.shown, { metric = "Duration" })]
    }
  }
  description = "What the project's dashboard shows of this function: ARNs of alarms, and lines for graphs."
}
