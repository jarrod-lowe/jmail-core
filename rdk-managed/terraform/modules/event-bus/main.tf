terraform {
  required_providers {
    aws = {
      source = "hashicorp/aws"
    }
  }
}

locals {
  # EventBridge takes up to 512 characters, and no control characters or line breaks. In any other
  # description each run of those is a space, and the end is cut. If that leaves nothing, it is the name of
  # the bus. The count is in a pattern because substr counts some letters together.
  description = coalesce(
    trimspace(regex("^.{0,512}", trimspace(replace(var.description, "/[\\p{Cc}\\p{Zl}\\p{Zp}]+/", " ")))),
    var.name,
  )
}

# With no encryption_configuration, the key is one that AWS owns, which is free.
resource "aws_eventbridgev2_event_bus" "this" {
  name        = var.name
  description = local.description

  storage_configuration = {
    retention_period_in_days = var.retention.days
  }

  # EventBridge cannot protect a bus from being deleted. The apply role does: it may delete only a
  # bus with this tag. The provider puts the project's own tags beside it.
  tags = var.deletion_protection ? {} : { "rdk:deletable" = "true" }
}
