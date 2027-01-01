output "arn" {
  value       = aws_s3vectors_vector_bucket.this.vector_bucket_arn
  description = "Vector bucket ARN."
}

output "name" {
  value       = aws_s3vectors_vector_bucket.this.vector_bucket_name
  description = "Vector bucket name."
}
