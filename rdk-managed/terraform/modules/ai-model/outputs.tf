output "arn" {
  value       = aws_bedrock_inference_profile.this.arn
  description = "The inference profile's ARN, which is given to Bedrock as the model's ID."
}

output "region" {
  value       = local.region
  description = "The Region to call the model in."
}

output "policy" {
  value       = jsonencode(local.policy)
  description = "An IAM policy, as JSON, that allows the use of this model and no other."
}
