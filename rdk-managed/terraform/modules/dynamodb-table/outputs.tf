output "arn" {
  value       = aws_dynamodb_table.this.arn
  description = "Table ARN."
}

output "name" {
  value       = aws_dynamodb_table.this.name
  description = "Table name."
}
