variable "name" {
  type        = string
  description = "Vector bucket name, whole. Changing it replaces the bucket, which AWS refuses while it has an index."
}

variable "description" {
  type        = string
  description = "What this vector bucket is for."
}
