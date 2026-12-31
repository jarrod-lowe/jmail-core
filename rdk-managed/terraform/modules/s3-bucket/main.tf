terraform {
  required_providers {
    aws = {
      source = "hashicorp/aws"
    }
  }
}

locals {
  # S3 refuses a tag's value with anything but letters, digits, spaces and
  # + - = . _ : / @, or over 256 characters, and only when it creates the bucket. A
  # description that it takes is the tag as it is. In any other, what S3 refuses is a
  # space, and the end is cut. If that leaves nothing, the tag is the bucket's name.
  # The count is in a pattern because substr counts some letters together.
  purpose = can(regex("^[\\p{L}\\p{Z}\\p{N}_.:/=+@-]{0,256}$", var.description)) ? var.description : coalesce(
    trimspace(regex("^.{0,256}", trimspace(replace(var.description, "/[^\\p{L}\\p{N}_.:/=+@-]+/", " ")))),
    var.name,
  )

  # Written out, and not the bucket's attribute, so that it is known in the plan of a new
  # bucket. A plan then shows the policies that name it.
  arn = "arn:${data.aws_partition.current.partition}:s3:::${aws_s3_bucket.this.bucket}"

  # What the bucket's policy says. The CDN may list the files too, as S3 otherwise answers for one
  # that is missing that it is forbidden. S3 does not take these for access by everyone, which the
  # public access block refuses, as they name one distribution.
  only_https = [{
    Sid       = "OnlyHTTPS"
    Effect    = "Deny"
    Principal = "*"
    Action    = "s3:*"
    Resource  = [local.arn, "${local.arn}/*"]
    Condition = { Bool = { "aws:SecureTransport" = "false" } }
  }]
  read_by_cdn = [for sid, allow in { ListByCDN = ["s3:ListBucket", local.arn], ReadByCDN = ["s3:GetObject", "${local.arn}/*"] } : {
    Sid       = sid
    Effect    = "Allow"
    Principal = { Service = "cloudfront.amazonaws.com" }
    Action    = allow[0]
    Resource  = allow[1]
    Condition = { StringEquals = { "AWS:SourceArn" = var.cdn_arn } }
  } if var.cdn_arn != null]

  storage_classes = {
    intelligent-tiering = "INTELLIGENT_TIERING"
    glacier-instant     = "GLACIER_IR"
  }

  # One set of rules for the whole bucket, and one for each folder that has retention of its
  # own. S3 applies both to a folder's files, and the shorter time holds. rdk refuses a
  # longer one, which would do nothing.
  removals = concat(
    [merge({ prefix = "", name = "" }, var.retention)],
    [for folder, retention in var.folders : merge({ prefix = "${folder}/", name = " in ${folder}/" }, retention)],
  )
}

data "aws_partition" "current" {}

resource "aws_s3_bucket" "this" {
  bucket = var.name
  # An account-local name already ends -<account>-<region>-an; S3 also needs to
  # be told which namespace it is in. null, not "global", for the rest: the
  # request is then the plain one for a global bucket.
  bucket_namespace = var.account_local ? "account-regional" : null

  # force_destroy is deliberately absent: a replaced or removed bucket that
  # still holds objects must fail the apply, never lose them.

  tags = {
    Purpose = local.purpose
  }
}

resource "aws_s3_bucket_public_access_block" "this" {
  bucket                  = aws_s3_bucket.this.id
  block_public_acls       = true
  block_public_policy     = true
  ignore_public_acls      = true
  restrict_public_buckets = true

  # Terraform destroys this before the bucket. If the bucket then cannot be
  # deleted, because it holds objects, it would be left without these settings.
  # So they are never removed on their own; they go when the bucket does.
  skip_destroy = true
}

# Until this is on, S3 ignores the bucket's tags in permission checks, and the
# apply role may change only what carries this project's and environment's tags.
# So anything added to the bucket later (a policy, versioning, lifecycle rules)
# must depend on this resource. The bucket, its public access block and its
# deletion do not: the role is held to the bucket's name for those.
resource "aws_s3_bucket_abac" "this" {
  bucket = aws_s3_bucket.this.bucket

  abac_status {
    status = "Enabled"
  }
}

# Without this a bucket has no versions, and what is replaced or deleted is gone. S3 cannot
# turn them off again: to remove this only pauses them, so the versions there are stay.
resource "aws_s3_bucket_versioning" "this" {
  count  = var.versions ? 1 : 0
  bucket = aws_s3_bucket.this.bucket

  versioning_configuration {
    status = "Enabled"
  }

  depends_on = [aws_s3_bucket_abac.this]
}

# Locks every new version of a file for some days. A plain delete still works, as it only puts a
# marker in place of the file. S3 cannot turn this off again: to remove it only stops locking new
# files, and the bucket can never pause its versions again.
resource "aws_s3_bucket_object_lock_configuration" "this" {
  count  = var.lock.mode == "disabled" ? 0 : 1
  bucket = aws_s3_bucket.this.bucket

  rule {
    default_retention {
      mode = upper(var.lock.mode)
      days = var.lock.days
    }
  }

  # S3 refuses it for a bucket without versions.
  depends_on = [aws_s3_bucket_abac.this, aws_s3_bucket_versioning.this]
}

# What S3 does with files as they get older. The rules for old versions are there whatever
# var.versions says: a bucket that had versions still has the old ones.
resource "aws_s3_bucket_lifecycle_configuration" "this" {
  bucket = aws_s3_bucket.this.bucket

  # S3 keeps smaller files where they are: to move them costs more than it saves.
  transition_default_minimum_object_size = "all_storage_classes_128K"

  rule {
    id     = "unfinished uploads"
    status = "Enabled"
    filter {}
    abort_incomplete_multipart_upload {
      days_after_initiation = 7
    }
  }

  rule {
    id     = "storage"
    status = "Enabled"
    filter {}
    transition {
      days          = 0
      storage_class = local.storage_classes[var.storage.class]
    }
  }

  # A deleted file leaves a marker in place of its last version. This removes the marker once
  # there are no versions behind it. S3 does not take it together with a number of days.
  rule {
    id     = "markers of deleted files"
    status = "Enabled"
    filter {}
    expiration {
      expired_object_delete_marker = true
    }
  }

  dynamic "rule" {
    for_each = [for r in local.removals : r if r.remove_after_days != "never"]
    content {
      id     = "files${rule.value.name}"
      status = "Enabled"
      filter {
        prefix = rule.value.prefix
      }
      expiration {
        days = rule.value.remove_after_days
      }
    }
  }

  dynamic "rule" {
    for_each = [for r in local.removals : r if r.remove_old_versions_after_days != "never"]
    content {
      id     = "old versions${rule.value.name}"
      status = "Enabled"
      filter {
        prefix = rule.value.prefix
      }
      noncurrent_version_expiration {
        noncurrent_days = rule.value.remove_old_versions_after_days
      }
    }
  }

  # After versions, as the provider asks for rules about old ones.
  depends_on = [aws_s3_bucket_abac.this, aws_s3_bucket_versioning.this]
}

# Nobody may use plain HTTP, whatever else allows them to use the bucket. And one CDN may read
# the files, if there is one: this is the only policy that a bucket has, so nothing else can add
# that. It waits for the public access block too, as S3 refuses two changes to who may use a bucket
# at once.
resource "aws_s3_bucket_policy" "this" {
  bucket = aws_s3_bucket.this.bucket
  policy = jsonencode({
    Version   = "2012-10-17"
    Statement = concat(local.only_https, local.read_by_cdn)
  })

  depends_on = [aws_s3_bucket_abac.this, aws_s3_bucket_public_access_block.this]
}

# Which web pages elsewhere may use the bucket, if any. Without this a browser lets none of them. It opens
# nothing by itself: the bucket is as closed as before, and a page needs a link that is signed.
resource "aws_s3_bucket_cors_configuration" "this" {
  count  = length(var.cors_origins) > 0 ? 1 : 0
  bucket = aws_s3_bucket.this.bucket

  cors_rule {
    allowed_origins = var.cors_origins
    # Upload and read. Not DELETE or POST, whatever a link is signed for.
    allowed_methods = ["GET", "HEAD", "PUT"]
    # Any, as the page needs a signed link, and the signature fixes the headers that matter: S3
    # refuses a request without one that was signed, or with an x-amz- header that was not. A list here
    # would have to follow each program that signs links.
    allowed_headers = ["*"]
    # What a page can read of an answer, beside the few that a browser always shows. S3 takes no
    # wildcard here, so each checksum that S3 can send is named. The type says whether a
    # checksum is of the whole file or of its parts' checksums.
    expose_headers = [
      "ETag",
      "Content-Range",
      "Accept-Ranges",
      "x-amz-checksum-crc32",
      "x-amz-checksum-crc32c",
      "x-amz-checksum-crc64nvme",
      "x-amz-checksum-md5",
      "x-amz-checksum-sha1",
      "x-amz-checksum-sha256",
      "x-amz-checksum-sha512",
      "x-amz-checksum-type",
      "x-amz-checksum-xxhash128",
      "x-amz-checksum-xxhash3",
      "x-amz-checksum-xxhash64",
    ]
    max_age_seconds = 7200 # 2 hours, the most that Chrome allows
  }

  depends_on = [aws_s3_bucket_abac.this]
}
