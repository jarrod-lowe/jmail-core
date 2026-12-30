# Each output waits for access by tag to be on (main.tf says why). Another module
# may change the bucket with these, by adding a notification say. Without the wait,
# that was refused when the bucket was replaced: Terraform turned access by tag off
# on the old bucket before it had removed the notification, and running it again
# did not help. They wait for the public access block too, so that nothing outside
# is added to a bucket that is not closed yet, and for the bucket policy and versions:
# whatever writes to the bucket is made after them, and removed before they are.
output "arn" {
  value       = local.arn
  description = "Bucket ARN."
  depends_on  = [aws_s3_bucket_abac.this, aws_s3_bucket_public_access_block.this, aws_s3_bucket_policy.this, aws_s3_bucket_versioning.this]
}

output "id" {
  value       = aws_s3_bucket.this.id
  description = "Bucket name/id."
  depends_on  = [aws_s3_bucket_abac.this, aws_s3_bucket_public_access_block.this, aws_s3_bucket_policy.this, aws_s3_bucket_versioning.this]
}

output "name" {
  value       = aws_s3_bucket.this.bucket
  description = "Bucket name."
  depends_on  = [aws_s3_bucket_abac.this, aws_s3_bucket_public_access_block.this, aws_s3_bucket_policy.this, aws_s3_bucket_versioning.this]
}
