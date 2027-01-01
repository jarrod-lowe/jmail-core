variable "subscription" {
  type = object({
    name                = string
    bus                 = string
    names               = string
    data                = optional(string)
    queue               = string
    undelivered         = string
    role                = string
    keep_trying_minutes = number
  })
  description = "One entry of the queue module's output subscriptions."
}

variable "after" {
  type        = string
  default     = null
  description = "ARN of the subscriber of the same bus that has to be made before this one, and deleted after it. Null for the first."
}
