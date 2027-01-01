output "arn" {
  value       = aws_cloudcontrolapi_resource.subscriber.id
  description = "Subscriber ARN. It ends in the name and an id that AWS makes."
}
