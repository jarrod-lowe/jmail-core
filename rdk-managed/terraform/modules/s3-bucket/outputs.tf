# Each output waits for access by tag to be on (main.tf says why). Another module
# may change the bucket with these, by adding a notification say. Without the wait,
# that was refused when the bucket was replaced: Terraform turned access by tag off
# on the old bucket before it had removed the notification, and running it again
# did not help. They wait for the public access block too, so that nothing outside
# is added to a bucket that is not closed yet, and for the bucket policy, versions and the lock:
# whatever writes to the bucket is made after them, and removed before they are.
output "arn" {
  value       = local.arn
  description = "Bucket ARN."
  depends_on  = [aws_s3_bucket_abac.this, aws_s3_bucket_public_access_block.this, aws_s3_bucket_policy.this, aws_s3_bucket_versioning.this, aws_s3_bucket_object_lock_configuration.this]
}

output "id" {
  value       = aws_s3_bucket.this.id
  description = "Bucket name/id."
  depends_on  = [aws_s3_bucket_abac.this, aws_s3_bucket_public_access_block.this, aws_s3_bucket_policy.this, aws_s3_bucket_versioning.this, aws_s3_bucket_object_lock_configuration.this]
}

output "name" {
  value       = aws_s3_bucket.this.bucket
  description = "Bucket name."
  depends_on  = [aws_s3_bucket_abac.this, aws_s3_bucket_public_access_block.this, aws_s3_bucket_policy.this, aws_s3_bucket_versioning.this, aws_s3_bucket_object_lock_configuration.this]
}

# For the CDN that serves the bucket only. The bucket's policy names that CDN, so this is the one
# output that cannot wait for the policy.
output "regional_domain_name" {
  value       = aws_s3_bucket.this.bucket_regional_domain_name
  description = "The bucket's domain name in its Region."
  depends_on  = [aws_s3_bucket_abac.this, aws_s3_bucket_public_access_block.this]
}
