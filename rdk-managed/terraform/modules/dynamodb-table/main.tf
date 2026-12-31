terraform {
  required_providers {
    aws = {
      source = "hashicorp/aws"
    }
  }
}

locals {
  # DynamoDB takes only letters, digits, spaces and + - = . _ : / in a tag's value, and up
  # to 256 characters. A description that it takes is the tag as it is. In any other, what
  # it does not take is a space, and the end is cut. If that leaves nothing, the tag is the
  # table's name. The count is in a pattern because substr counts some letters together.
  purpose = can(regex("^[\\p{L}\\p{Z}\\p{N}_.:/=+-]{0,256}$", var.description)) ? var.description : coalesce(
    trimspace(regex("^.{0,256}", trimspace(replace(var.description, "/[^\\p{L}\\p{N}_.:/=+-]+/", " ")))),
    var.name,
  )

  on_demand = var.capacity.mode == "on-demand"
  backups   = var.backup.days != "none"
}

# With no server_side_encryption, the key is one that AWS owns, which is free.
resource "aws_dynamodb_table" "this" {
  name                        = var.name
  hash_key                    = var.partition_key
  range_key                   = var.sort_key
  deletion_protection_enabled = var.deletion_protection

  billing_mode   = local.on_demand ? "PAY_PER_REQUEST" : "PROVISIONED"
  read_capacity  = local.on_demand ? null : var.capacity.read_units
  write_capacity = local.on_demand ? null : var.capacity.write_units

  # -1 takes a ceiling away. Leaving the block out does not: AWS would refuse the change,
  # as it says nothing.
  dynamic "on_demand_throughput" {
    for_each = local.on_demand ? [true] : []
    content {
      max_read_request_units  = var.capacity.max_read_units == "unlimited" ? -1 : tonumber(var.capacity.max_read_units)
      max_write_request_units = var.capacity.max_write_units == "unlimited" ? -1 : tonumber(var.capacity.max_write_units)
    }
  }

  attribute {
    name = var.partition_key
    type = "S"
  }

  attribute {
    name = var.sort_key
    type = "S"
  }

  # Both copies of each row that changes, for the relay. To turn the stream on or off does not
  # replace the table.
  stream_enabled   = local.sends == 1
  stream_view_type = local.sends == 1 ? "NEW_AND_OLD_IMAGES" : null

  ttl {
    attribute_name = var.expiry
    enabled        = true
  }

  point_in_time_recovery {
    enabled                 = local.backups
    recovery_period_in_days = local.backups ? tonumber(var.backup.days) : null
  }

  tags = {
    Purpose = local.purpose
  }
}
