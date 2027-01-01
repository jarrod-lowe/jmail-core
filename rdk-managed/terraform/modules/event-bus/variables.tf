variable "name" {
  type        = string
  description = "Name of the bus, whole. Changing it replaces the bus."
}

variable "description" {
  type        = string
  description = "What this bus is for."
}

variable "retention" {
  type = object({
    days = optional(number, 14)
  })
  default     = {}
  description = "How many days the bus keeps each event."
}

variable "deletion_protection" {
  type        = bool
  default     = true
  nullable    = false
  description = "Whether the apply role is refused when it deletes the bus."
}
