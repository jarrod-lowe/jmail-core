terraform {
  required_providers {
    aws = {
      source                = "hashicorp/aws"
      configuration_aliases = [aws.untagged]
    }
  }
}

resource "aws_apigatewayv2_api" "this" {
  name          = var.name
  description   = var.description
  protocol_type = "HTTP"

  # Checked here, before there is an API, as well as by rdk apply: a fault in rdk stops the
  # deployment and does not open a call to everybody. These are not conditions on the
  # variables, as Terraform checks those when it destroys, too.
  lifecycle {
    precondition {
      condition     = alltrue([for r in var.routes : r.authorization == "AWS_IAM"])
      error_message = "Every call needs a check of who makes it, and one has none that rdk knows. This is a fault in rdk, so please report it."
    }

    precondition {
      condition     = var.requests_per_second >= 1 && var.burst >= 1
      error_message = "The limits on requests must be at least 1."
    }
  }
}

# One for each function, however many calls go to it.
resource "aws_apigatewayv2_integration" "this" {
  for_each = var.functions

  api_id                 = aws_apigatewayv2_api.this.id
  integration_type       = "AWS_PROXY"
  integration_uri        = each.value
  payload_format_version = "2.0"

  # AWS refuses to delete one that a route still goes to. So when a function is taken out, its
  # routes change first.
  lifecycle {
    create_before_destroy = true
  }
}

resource "aws_apigatewayv2_route" "this" {
  for_each = var.routes

  api_id             = aws_apigatewayv2_api.this.id
  route_key          = each.key
  target             = "integrations/${aws_apigatewayv2_integration.this[each.value.function].id}"
  authorization_type = each.value.authorization
}

# This API may call the function, and no other may. It covers every call of the API: which
# function a call goes to is the routes' to say.
resource "aws_lambda_permission" "this" {
  for_each = var.functions

  # The provider makes the id different each time, so that a new permission can be there
  # before the one that it replaces goes.
  statement_id_prefix = "rdk-api-"
  action              = "lambda:InvokeFunction"
  function_name       = each.value
  principal           = "apigateway.amazonaws.com"
  source_arn          = "${aws_apigatewayv2_api.this.execution_arn}/*"

  lifecycle {
    create_before_destroy = true
  }
}

resource "aws_cloudwatch_log_group" "this" {
  name              = var.log_group_name
  retention_in_days = var.log_retention_days
}

# AWS lets its delivery service write here for any API of the account, by the first statement,
# and puts that back if it is not there. So another project's API could be set to log here, with
# lines of its choosing. The denial leaves this API's streams, which AWS names by the API's id
# and the stage, and the one that AWS tries when a stage is set (all measured).
resource "aws_cloudwatch_log_resource_policy" "this" {
  resource_arn = aws_cloudwatch_log_group.this.arn
  policy_document = jsonencode({
    Version = "2012-10-17"
    Statement = [
      {
        Sid       = "AWSLogDeliveryWrite1"
        Effect    = "Allow"
        Principal = { Service = "delivery.logs.amazonaws.com" }
        Action    = ["logs:CreateLogStream", "logs:PutLogEvents"]
        Resource  = "${aws_cloudwatch_log_group.this.arn}:log-stream:*"
        Condition = {
          StringEquals = { "aws:SourceAccount" = split(":", aws_cloudwatch_log_group.this.arn)[4] }
          ArnLike      = { "aws:SourceArn" = "${join(":", slice(split(":", aws_cloudwatch_log_group.this.arn), 0, 5))}:*" }
        }
      },
      {
        Sid       = "OnlyThisApi"
        Effect    = "Deny"
        Principal = { Service = "delivery.logs.amazonaws.com" }
        Action    = ["logs:CreateLogStream", "logs:PutLogEvents"]
        NotResource = [
          "${aws_cloudwatch_log_group.this.arn}:log-stream:${aws_apigatewayv2_api.this.id}_*",
          "${aws_cloudwatch_log_group.this.arn}:log-stream:log_stream_created_by_aws_to_validate_log_delivery_subscriptions",
        ]
      },
    ]
  })
}

# It has no tags, and so another provider. AWS judges what may be done to a stage that has
# tags by those alone, and one without by its API's.
resource "aws_apigatewayv2_stage" "this" {
  provider = aws.untagged

  api_id      = aws_apigatewayv2_api.this.id
  name        = "$default"
  auto_deploy = true

  default_route_settings {
    throttling_rate_limit  = var.requests_per_second
    throttling_burst_limit = var.burst
  }

  # Nothing here holds the path, the query or a header as they were sent, nor the text of an
  # error, which can have the path in it: they may be personal or secret. routeKey is the call
  # as the OpenAPI document writes it, such as GET /threads/{id}.
  access_log_settings {
    destination_arn = aws_cloudwatch_log_group.this.arn
    format = jsonencode({
      time            = "$context.requestTime"
      requestId       = "$context.requestId"
      method          = "$context.httpMethod"
      route           = "$context.routeKey"
      status          = "$context.status"
      responseLatency = "$context.responseLatency"
      caller          = "$context.identity.userArn"
      sourceIp        = "$context.identity.sourceIp"
    })
  }

  # So the API answers nothing until every call is there and may reach its function.
  depends_on = [aws_apigatewayv2_route.this, aws_lambda_permission.this, aws_cloudwatch_log_resource_policy.this]
}
