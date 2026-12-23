# Search spike runner and guard rails. State is in S3, in the
# jmail-spike-tfstate-<account> bucket that `make spike-state-bucket` makes
# outside Terraform; the Makefile gives the backend's settings to every
# `terraform init`. Every resource is tagged jmail:spike=search (teardown and
# inventory key on it) and Application=jmail-spike through default_tags, plus
# its own Name.
# Removed with `make spike-teardown` (terraform destroy is one of its steps).

terraform {
  required_version = ">= 1.10" # the S3 backend's use_lockfile
  # Partial config: bucket, key, region, use_lockfile and encrypt come from
  # the Makefile (TF_BACKEND).
  backend "s3" {}
  required_providers {
    aws = {
      source  = "hashicorp/aws"
      version = "~> 6.20"
    }
    random = {
      source  = "hashicorp/random"
      version = "~> 3.6"
    }
  }
}

provider "aws" {
  region = var.region
  default_tags {
    tags = {
      "jmail:spike" = "search"
      Application   = "jmail-spike"
    }
  }
}

data "aws_caller_identity" "current" {}
data "aws_partition" "current" {}

locals {
  account     = data.aws_caller_identity.current.account_id
  partition   = data.aws_partition.current.partition
  name        = "jmail-spike-search"
  bucket      = "${local.name}-${local.account}"
  role        = "${local.name}-codebuild"
  blob_bucket = "${var.jmap_blob_bucket_prefix}-${local.account}"
  log_group   = "/aws/codebuild/${local.name}"
  project_arn = "arn:${local.partition}:codebuild:${var.region}:${local.account}:project/${local.name}"
  # The AWS-managed rule Step Functions uses to hear that a build ended.
  build_events_rule_arn = "arn:${local.partition}:events:${var.region}:${local.account}:rule/StepFunctionsGetEventForCodeBuildStartBuildRule"
  orchestrator_role     = "${local.name}-orchestrator"
  table_arn             = "arn:${local.partition}:dynamodb:${var.region}:${local.account}:table/${var.jmap_table}"
  embed_arn             = "arn:${local.partition}:bedrock:${var.region}::foundation-model/${var.embed_model_id}"
  # Per model preset: its au. profile, and the foundation model in each Region
  # that profile routes to.
  profile_arns = {
    for name, p in var.llm_profiles : name => "arn:${local.partition}:bedrock:${var.region}:${local.account}:inference-profile/${p.profile_id}"
  }
  llm_model_arns = {
    for name, p in var.llm_profiles : name => [
      for r in var.llm_profile_regions :
      "arn:${local.partition}:bedrock:${r}::foundation-model/${p.model_id}"
    ]
  }
}

# --- Spike bucket: state, checkpoints, results ---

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

resource "aws_s3_bucket_server_side_encryption_configuration" "spike" {
  bucket = aws_s3_bucket.spike.id
  rule {
    apply_server_side_encryption_by_default {
      sse_algorithm = "AES256"
    }
  }
}

resource "aws_s3_bucket_ownership_controls" "spike" {
  bucket = aws_s3_bucket.spike.id
  rule {
    object_ownership = "BucketOwnerEnforced"
  }
}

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
  bucket = aws_s3_bucket.spike.id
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

# --- S3 Vectors bucket (the script creates the ENHANCED index, tagged) ---

resource "random_id" "vector_suffix" {
  byte_length = 4
}

locals {
  vector_bucket = "${local.name}-${random_id.vector_suffix.hex}"
}

resource "aws_s3vectors_vector_bucket" "spike" {
  vector_bucket_name = local.vector_bucket
  force_destroy      = false
  tags = {
    Name = local.vector_bucket
  }
}

# --- Logs, created up front so Terraform owns (and tags) the group ---

resource "aws_cloudwatch_log_group" "build" {
  name              = local.log_group
  retention_in_days = 30
  tags = {
    Name = local.log_group
  }
}

# --- The CodeBuild role: read the old system, write only its own buckets ---

data "aws_iam_policy_document" "assume" {
  statement {
    actions = ["sts:AssumeRole"]
    principals {
      type        = "Service"
      identifiers = ["codebuild.amazonaws.com"]
    }
    condition {
      test     = "StringEquals"
      variable = "aws:SourceAccount"
      values   = [local.account]
    }
  }
}

resource "aws_iam_role" "build" {
  name               = local.role
  path               = "/jmail-spike/"
  assume_role_policy = data.aws_iam_policy_document.assume.json
  tags = {
    Name = local.role
  }
}

data "aws_iam_policy_document" "build" {
  statement {
    sid       = "ReadOldTable"
    actions   = ["dynamodb:Query", "dynamodb:Scan", "dynamodb:DescribeTable"]
    resources = [local.table_arn, "${local.table_arn}/index/*"]
  }
  statement {
    sid         = "NeverWriteOldTable"
    effect      = "Deny"
    not_actions = ["dynamodb:Query", "dynamodb:Scan", "dynamodb:DescribeTable", "dynamodb:GetItem", "dynamodb:BatchGetItem"]
    resources   = [local.table_arn, "${local.table_arn}/*"]
  }
  statement {
    sid       = "ReadOldBlobs"
    actions   = ["s3:GetObject"]
    resources = ["arn:${local.partition}:s3:::${local.blob_bucket}/*"]
  }
  statement {
    sid         = "NeverWriteOldBlobs"
    effect      = "Deny"
    not_actions = ["s3:GetObject"]
    resources   = ["arn:${local.partition}:s3:::${local.blob_bucket}", "arn:${local.partition}:s3:::${local.blob_bucket}/*"]
  }
  statement {
    sid = "OwnBucket"
    actions = [
      "s3:GetObject", "s3:GetObjectVersion", "s3:PutObject", "s3:DeleteObject", "s3:ListBucket",
      "s3:AbortMultipartUpload", "s3:ListMultipartUploadParts", "s3:GetBucketLocation",
    ]
    resources = [aws_s3_bucket.spike.arn, "${aws_s3_bucket.spike.arn}/*"]
  }
  statement {
    sid     = "OwnVectorBucket"
    actions = ["s3vectors:*"]
    # index/* covers spike-chunks (spike-main before chunking), the confirmation
    # indexes spike-chunks-confirm-a and -b, and any SPIKE_INDEX variant.
    resources = [aws_s3vectors_vector_bucket.spike.vector_bucket_arn, "${aws_s3vectors_vector_bucket.spike.vector_bucket_arn}/index/*"]
  }
  statement {
    sid       = "Embeddings"
    actions   = ["bedrock:InvokeModel"]
    resources = [local.embed_arn]
  }
  statement {
    sid       = "ModelThroughAuProfiles"
    actions   = ["bedrock:InvokeModel"]
    resources = values(local.profile_arns)
  }
  # Each foundation model only through its own au. profile.
  dynamic "statement" {
    for_each = var.llm_profiles
    content {
      sid       = "ModelOnlyViaAuProfile${replace(title(statement.key), "-", "")}"
      actions   = ["bedrock:InvokeModel"]
      resources = local.llm_model_arns[statement.key]
      condition {
        test     = "StringEquals"
        variable = "bedrock:InferenceProfileArn"
        values   = [local.profile_arns[statement.key]]
      }
    }
  }
  statement {
    sid       = "OwnLogs"
    actions   = ["logs:CreateLogStream", "logs:PutLogEvents"]
    resources = ["${aws_cloudwatch_log_group.build.arn}:*"]
  }
}

resource "aws_iam_role_policy" "build" {
  name   = local.role
  role   = aws_iam_role.build.id
  policy = data.aws_iam_policy_document.build.json
}

# --- The runner ---

resource "aws_codebuild_project" "spike" {
  name                   = local.name
  description            = "Search spike runner (jmail). Started with make; removed by make spike-teardown."
  service_role           = aws_iam_role.build.arn
  build_timeout          = 2160
  queued_timeout         = 60
  concurrent_build_limit = 1 # one build at a time: the state machine starts each in turn
  tags = {
    Name = local.name
  }

  source {
    type      = "S3"
    location  = "${aws_s3_bucket.spike.id}/source/spike.zip"
    buildspec = "buildspec.yml"
  }

  artifacts {
    type = "NO_ARTIFACTS"
  }

  environment {
    type         = "ARM_CONTAINER"
    compute_type = "BUILD_GENERAL1_SMALL"
    image        = "aws/codebuild/amazonlinux-aarch64-standard:4.0"

    environment_variable {
      name  = "SPIKE_BUCKET"
      value = aws_s3_bucket.spike.id
    }
    environment_variable {
      name  = "SPIKE_VECTOR_BUCKET"
      value = aws_s3vectors_vector_bucket.spike.vector_bucket_name
    }
    environment_variable {
      name  = "JMAP_TABLE"
      value = var.jmap_table
    }
    environment_variable {
      name  = "JMAP_BLOB_BUCKET"
      value = local.blob_bucket
    }
    environment_variable {
      name  = "JMAP_ACCOUNT_ID"
      value = var.jmap_account_id
    }
    environment_variable {
      name  = "EMBED_MODEL_ID"
      value = var.embed_model_id
    }
    # The model (SPIKE_LLM) is not set here: the state machine passes it to each build.
    environment_variable {
      name  = "SPIKE_STEP"
      value = "status"
    }
  }

  logs_config {
    cloudwatch_logs {
      group_name = aws_cloudwatch_log_group.build.name
    }
    s3_logs {
      status = "DISABLED"
    }
  }
}

# --- The orchestrator: runs one build after another until the step is done ---
# Builds are cut at 45 minutes in this account (cause unknown), so a run is a
# Step Functions execution that loops over builds. Each build exports
# SPIKE_NEXT (buildspec.yml); the loop and its caps are in orchestrator.asl.json.

data "aws_iam_policy_document" "orchestrator_assume" {
  statement {
    actions = ["sts:AssumeRole"]
    principals {
      type        = "Service"
      identifiers = ["states.amazonaws.com"]
    }
    condition {
      test     = "StringEquals"
      variable = "aws:SourceAccount"
      values   = [local.account]
    }
  }
}

resource "aws_iam_role" "orchestrator" {
  name               = local.orchestrator_role
  path               = "/jmail-spike/"
  assume_role_policy = data.aws_iam_policy_document.orchestrator_assume.json
  tags = {
    Name = local.orchestrator_role
  }
}

# Exactly what codebuild:startBuild.sync needs (Step Functions developer guide,
# "IAM policies for calling AWS CodeBuild"), on this project only.
data "aws_iam_policy_document" "orchestrator" {
  statement {
    sid       = "RunOwnBuilds"
    actions   = ["codebuild:StartBuild", "codebuild:StopBuild", "codebuild:BatchGetBuilds"]
    resources = [local.project_arn]
  }
  statement {
    sid       = "HearBuildsEnd"
    actions   = ["events:PutTargets", "events:PutRule", "events:DescribeRule"]
    resources = [local.build_events_rule_arn]
  }
}

resource "aws_iam_role_policy" "orchestrator" {
  name   = local.orchestrator_role
  role   = aws_iam_role.orchestrator.id
  policy = data.aws_iam_policy_document.orchestrator.json
}

resource "aws_sfn_state_machine" "spike" {
  name     = local.name
  type     = "STANDARD"
  role_arn = aws_iam_role.orchestrator.arn
  definition = templatefile("${path.module}/orchestrator.asl.json", {
    partition      = local.partition
    project        = aws_codebuild_project.spike.name
    max_iterations = 60 # builds in one run: about 37 hours of build time at most
    max_stalls     = 2  # builds in a row that timed out or reported nothing
  })
  tags = {
    Name = local.name
  }
}

# --- Budget: account-wide, because Bedrock token charges can't be tagged.
# Plus $40: the full real-vector route with Haiku 4.5 is about $33.35. ---

resource "aws_budgets_budget" "spike" {
  name         = local.name
  budget_type  = "COST"
  limit_amount = tostring(var.usual_monthly_spend_usd + 40)
  limit_unit   = "USD"
  time_unit    = "MONTHLY"
  tags = {
    Name = local.name
  }

  dynamic "notification" {
    for_each = { actual10 = ["ACTUAL", 10], actual20 = ["ACTUAL", 20], actual30 = ["ACTUAL", 30], forecast40 = ["FORECASTED", 40] }
    content {
      comparison_operator        = "GREATER_THAN"
      threshold                  = var.usual_monthly_spend_usd + notification.value[1]
      threshold_type             = "ABSOLUTE_VALUE"
      notification_type          = notification.value[0]
      subscriber_email_addresses = var.budget_emails
    }
  }
}
