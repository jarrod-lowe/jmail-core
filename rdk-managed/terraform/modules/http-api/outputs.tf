# These two wait for neither the calls, the stage nor the name: a function that answers this API's
# calls may also make some, and would otherwise wait for itself.

output "execution_arn" {
  value       = aws_apigatewayv2_api.this.execution_arn
  description = "How the ARN of each call starts, for a policy that allows execute-api:Invoke."
}

output "aws_url" {
  value       = aws_apigatewayv2_api.this.api_endpoint
  description = "AWS's own address of the API, with no slash at the end, which works also while its name is made, changed or removed. It is for functions."
}

# No function may use this one, as it waits for the name.
output "url" {
  value       = var.domain_name == "" ? aws_apigatewayv2_api.this.api_endpoint : "https://${var.domain_name}"
  description = "The address of the API to give to others, with no slash at the end: its own name, or AWS's address without one."
  depends_on  = [aws_apigatewayv2_api_mapping.this]
}

# The zone's module makes these two records. The first must not wait for the name, which waits for it.
output "domain_proof" {
  value = one([for c in aws_acm_certificate.name : {
    name  = one(c.domain_validation_options).resource_record_name
    type  = one(c.domain_validation_options).resource_record_type
    value = one(c.domain_validation_options).resource_record_value
  }])
  description = "The record that proves the certificate for the API's own name, or null without one."
}

output "domain_address" {
  value       = one([for d in aws_apigatewayv2_domain_name.this : { target = one(d.domain_name_configuration).target_domain_name, zone_id = one(d.domain_name_configuration).hosted_zone_id }])
  description = "What the API's own name leads to, a host name of AWS's and that host's own zone, or null without one."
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
