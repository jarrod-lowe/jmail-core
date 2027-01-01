output "arn" {
  value       = aws_eventbridgev2_event_bus.this.arn
  description = "ARN of the bus."
}

output "name" {
  value       = aws_eventbridgev2_event_bus.this.name
  description = "Name of the bus."
}
