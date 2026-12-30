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
    lines = {
      table_used = [
        merge(local.shown, { metric = "ConsumedReadCapacityUnits", part = "reads" }),
        merge(local.shown, { metric = "ConsumedWriteCapacityUnits", part = "writes" }),
      ]
      table_refused = [
        merge(local.shown, { metric = "ReadThrottleEvents", part = "reads" }),
        merge(local.shown, { metric = "WriteThrottleEvents", part = "writes" }),
      ]
    }
  }
  description = "What the project's dashboard shows of this table: ARNs of alarms, and lines for graphs."
}
