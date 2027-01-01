terraform {
  required_providers {
    aws = {
      source = "hashicorp/aws"
    }
  }
}

locals {
  region = coalesce(var.region, data.aws_region.current.region)

  # A cross-Region profile of AWS's is in this account, in the Region that it is called in. A
  # model is in no account.
  source_account = var.cross_region ? data.aws_caller_identity.current.account_id : ""
  source_type    = var.cross_region ? "inference-profile" : "foundation-model"
  source_arn     = "arn:${data.aws_partition.current.partition}:bedrock:${local.region}:${local.source_account}:${local.source_type}/${var.model}"

  # Bedrock refuses a tag's value with anything but these characters, or over 256 of them.
  # A description that it takes is the tag as it is. In any other, what it refuses is a
  # space, and the end is cut. If that leaves nothing, the tag is the profile's name.
  purpose = can(regex("^[a-zA-Z0-9 _.:/=+@-]{0,256}$", var.description)) ? var.description : coalesce(
    trimspace(regex("^.{0,256}", trimspace(replace(var.description, "/[^a-zA-Z0-9_.:/=+@-]+/", " ")))),
    var.name,
  )
}

data "aws_partition" "current" {}

data "aws_region" "current" {}

data "aws_caller_identity" "current" {}

resource "aws_bedrock_inference_profile" "this" {
  region = local.region
  name   = var.name

  # The resource's own description is left out on purpose: to change it replaces the profile.

  model_source {
    copy_from = local.source_arn
  }

  tags = {
    Purpose = local.purpose
  }

  # Its users get the new profile before the old one goes. Two may have one name.
  # IAM takes a while to use their new policy, so calls can be refused until then,
  # mostly for seconds. Whoever calls a model should try again.
  lifecycle {
    create_before_destroy = true
  }
}

locals {
  actions = ["bedrock:InvokeModel", "bedrock:InvokeModelWithResponseStream"]

  # A call through a profile needs leave for the profile, and for the model in each Region
  # that the profile may send it to. This holds the second to calls through this profile: the
  # model alone stays closed.
  #
  # The key has this profile's ARN when the profile wraps a cross-Region one, too, and not
  # that one's (tried in AWS with an au. profile, December 2026: it is not documented).
  through_this_profile = {
    StringEquals = { "bedrock:InferenceProfileArn" = aws_bedrock_inference_profile.this.arn }
  }

  policy = {
    Version = "2012-10-17"
    Statement = [
      {
        Effect   = "Allow"
        Action   = local.actions
        Resource = aws_bedrock_inference_profile.this.arn
      },
      {
        Effect = "Allow"
        Action = local.actions
        # As AWS reports them, each with its Region. For a global profile, one has none.
        Resource  = aws_bedrock_inference_profile.this.models[*].model_arn
        Condition = local.through_this_profile
      },
    ]
  }
}
