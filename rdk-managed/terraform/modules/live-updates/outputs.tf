output "url" {
  value       = "wss://${aws_appsync_api.this.dns["REALTIME"]}/event/realtime"
  description = "Where a page connects, over a WebSocket."
}

output "host" {
  value       = aws_appsync_api.this.dns["HTTP"]
  description = "The host that a page names when it connects, and to which functions send."
}

# From a variable, and not from the namespace: that depends on the function, which can send too.
output "channels" {
  value       = "/${var.name}"
  description = "How each channel's name starts."
}

# AWS holds a sender to a namespace, and to nothing smaller. Its ARN is made here for the same
# reason as above.
output "policy" {
  value = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Effect   = "Allow"
      Action   = "appsync:EventPublish"
      Resource = "${aws_appsync_api.this.api_arn}/channelNamespace/${var.name}"
    }]
  })
  description = "An IAM policy, as JSON, that allows to send to these live updates and to no others."
}

# From variables only, as the function gets it, and this module depends on the function.
output "for_function" {
  value       = { namespace = var.name, issuer = var.issuer, scope = var.scope }
  description = "What the function's code has to know: how the channels start, whose login tokens to take, and the scope that they need."
}

# What belongs on the project's dashboard (DD-62): the alarm.
output "dashboard" {
  value = {
    alarms = [aws_cloudwatch_metric_alarm.errors.arn]
  }
  description = "What the project's dashboard shows of these live updates: the ARN of the alarm."
}
