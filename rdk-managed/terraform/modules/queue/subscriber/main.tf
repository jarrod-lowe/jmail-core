# One subscriber: what takes events from a bus to a queue (DD-64). AWS makes and deletes only one of a bus at a time, so
# the root module calls this once for each, with the one before it in after.

terraform {
  required_providers {
    aws = {
      source = "hashicorp/aws"
    }
  }
}

# The provider adds its tags to its own resources, and not to what the Cloud Control API makes. The deploy roles can only
# touch a subscriber that has them.
data "aws_default_tags" "this" {}

# The provider has no resource of its own for this. Without a transformer, a message is the event as it was sent.
resource "aws_cloudcontrolapi_resource" "subscriber" {
  type_name = "AWS::EventsV2::Subscriber"

  desired_state = jsonencode({
    Name             = var.subscription.name
    EventBusArn      = var.subscription.bus
    Type             = "UNORDERED"
    StartingPosition = "LATEST"

    # Of what is beside the event, which has its name, and of the event itself.
    FilterConfiguration = { Filters = concat(
      [{ Scope = "METADATA", Pattern = var.subscription.names }],
      var.subscription.data == null ? [] : [{ Scope = "DATA", Pattern = var.subscription.data }],
    ) }

    InvokeConfiguration = {
      TargetArn = var.subscription.queue
      RoleArn   = var.subscription.role
      SqsParameters = { MessageAttributes = {
        for name in ["change", "event", "id", "time"] : name => { DataType = "String", StringValue = "{% $events.Metadata.${name} %}" }
      } }
    }

    # So many tries that only the time ends them.
    RetryPolicy            = { MaxEventAgeInSeconds = 60 * var.subscription.keep_trying_minutes, MaxRetryAttempts = 185 }
    OnFailureConfiguration = { Arn = var.subscription.undelivered }

    Tags = [for key, value in data.aws_default_tags.this.tags : { Key = key, Value = value }]
  })

  lifecycle {
    precondition {
      condition     = length(data.aws_default_tags.this.tags) > 0
      error_message = "The AWS provider has no default tags, so nobody could tell whose subscriber this is. This is an rdk bug: report it."
    }
  }

  # Only for the order.
  depends_on = [var.after]
}
