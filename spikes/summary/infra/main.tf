# One private bucket for the summary model spike's working files, which are
# personal mail and summaries of it. Terraform's state is a local, git-ignored file;
# `make teardown` finds the bucket by name and tag, so it works without the state.

terraform {
  required_version = ">= 1.10"
  required_providers {
    aws = {
      source  = "hashicorp/aws"
      version = "~> 6.20"
    }
  }
}

provider "aws" {
  region = "ap-southeast-2"
  default_tags {
    tags = {
      Application = "jmail-spike"
    }
  }
}

data "aws_caller_identity" "current" {}

locals {
  bucket = "jmail-spike-summary-${data.aws_caller_identity.current.account_id}"
}

resource "aws_s3_bucket" "spike" {
  bucket = local.bucket
  tags = {
    Name = local.bucket
  }
}

resource "aws_s3_bucket_public_access_block" "spike" {
  bucket                  = aws_s3_bucket.spike.id
  block_public_acls       = true
  block_public_policy     = true
  ignore_public_acls      = true
  restrict_public_buckets = true
}

resource "aws_s3_bucket_ownership_controls" "spike" {
  bucket = aws_s3_bucket.spike.id
  rule {
    object_ownership = "BucketOwnerEnforced"
  }
}

resource "aws_s3_bucket_server_side_encryption_configuration" "spike" {
  bucket = aws_s3_bucket.spike.id
  rule {
    apply_server_side_encryption_by_default {
      sse_algorithm = "AES256"
    }
  }
}

# The safety net behind teardown.
resource "aws_s3_bucket_lifecycle_configuration" "spike" {
  bucket = aws_s3_bucket.spike.id
  rule {
    id     = "backstop"
    status = "Enabled"
    filter {}
    expiration {
      days = 30
    }
    abort_incomplete_multipart_upload {
      days_after_initiation = 1
    }
  }
}

resource "aws_s3_bucket_policy" "spike" {
  bucket     = aws_s3_bucket.spike.id
  depends_on = [aws_s3_bucket_public_access_block.spike]
  policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Sid       = "DenyInsecureTransport"
      Effect    = "Deny"
      Principal = "*"
      Action    = "s3:*"
      Resource  = [aws_s3_bucket.spike.arn, "${aws_s3_bucket.spike.arn}/*"]
      Condition = { Bool = { "aws:SecureTransport" = "false" } }
    }]
  })
}
