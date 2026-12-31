variable "name" {
  type        = string
  description = "Bucket name, whole: an account-local one ends -<account>-<region>-an."
}

variable "account_local" {
  type        = bool
  description = "Whether the name is in S3's account regional namespace, reserved for this account and region. Changing it replaces the bucket."
}

variable "description" {
  type        = string
  description = "What this bucket is for."
}

variable "versions" {
  type        = bool
  default     = true
  description = "Whether the bucket keeps the old version of a file that is replaced or deleted. Turning it off only pauses it."
}

# The numbers are text, as each can be "never" too.
variable "retention" {
  type = object({
    remove_after_days              = optional(string, "never")
    remove_old_versions_after_days = optional(string, "30")
  })
  default     = {}
  description = "How many days a file is kept after it was written, and an old version after it was replaced or deleted. never keeps it."
}

variable "folders" {
  type = map(object({
    remove_after_days              = optional(string, "never")
    remove_old_versions_after_days = optional(string, "never")
  }))
  default     = {}
  description = "Folders with a shorter time than the bucket's, by the start of their files' names without the last slash. What one leaves out is as in the rest of the bucket."
}

variable "storage" {
  type = object({
    class = optional(string, "intelligent-tiering")
  })
  default     = {}
  description = "Where the bucket's files go from the first day: intelligent-tiering or glacier-instant."
}

variable "lock" {
  type = object({
    mode = optional(string, "disabled")
    days = optional(number)
  })
  default     = {}
  description = "How many days a new file cannot be deleted for good, and whether anybody can bypass that: disabled, governance or compliance."
}

variable "cdn_arn" {
  type        = string
  default     = null
  description = "ARN of the CloudFront distribution that serves the bucket's files, if there is one. It may read and list them."
}

variable "cors_origins" {
  type        = list(string)
  default     = []
  description = "The origins of the web pages elsewhere that may upload and read files with a signed link, such as https://app.example.com. None if it is empty."
}
