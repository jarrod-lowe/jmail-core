terraform {
  required_providers {
    aws = {
      source = "hashicorp/aws"
    }
  }
}

locals {
  # S3 Vectors takes only letters, digits, spaces and + - = . _ : / @ in a tag's value, and up to
  # 256 characters. A description that it takes is the tag as it is. In any other, what it does
  # not take is a space, and the end is cut. If that leaves nothing, the tag is the bucket's name.
  # The count is in a pattern because substr counts some letters together.
  purpose = can(regex("^[\\p{L}\\p{Z}\\p{N}_.:/=+@-]{0,256}$", var.description)) ? var.description : coalesce(
    trimspace(regex("^.{0,256}", trimspace(replace(var.description, "/[^\\p{L}\\p{N}_.:/=+@-]+/", " ")))),
    var.name,
  )
}

# The indexes are not here, as functions make them. The provider reads only the bucket and its
# tags, so an index is no change in a plan.
#
# There is no force_destroy, which would delete every index with its vectors: AWS refuses to
# delete a vector bucket that has one, and that is what protects them. With no encryption_configuration the key
# is one that S3 has, which is free.
resource "aws_s3vectors_vector_bucket" "this" {
  vector_bucket_name = var.name

  tags = {
    Purpose = local.purpose
  }
}
