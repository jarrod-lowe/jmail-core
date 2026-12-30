# Neither waits for the calls or the stage: a function that answers this API's calls may also
# make some, and would otherwise wait for itself.

output "execution_arn" {
  value       = aws_apigatewayv2_api.this.execution_arn
  description = "How the ARN of each call starts, for a policy that allows execute-api:Invoke."
}

output "url" {
  value       = aws_apigatewayv2_api.this.api_endpoint
  description = "The API's address, with no slash at the end."
}

locals {
  shown = {
    namespace  = "AWS/ApiGateway"
    dimensions = { ApiId = aws_apigatewayv2_api.this.id }
    region     = aws_apigatewayv2_api.this.region
  }
}

# What belongs on the project's dashboard (DD-62): the alarms, and the lines for each of its graphs.
# The graphs are in the module of the kind dashboard.
output "dashboard" {
  value = {
    alarms = [aws_cloudwatch_metric_alarm.errors.arn]
    lines = {
      api_calls  = [merge(local.shown, { metric = "Count" })]
      api_errors = [merge(local.shown, { metric = "5xx" })]
      api_time   = [merge(local.shown, { metric = "Latency" })]
    }
  }
  description = "What the project's dashboard shows of this API: ARNs of alarms, and lines for graphs."
}
