variable "name" {
  type        = string
  description = "Table name, whole. Changing it replaces the table."
}

variable "description" {
  type        = string
  description = "What this table is for."
}

variable "partition_key" {
  type        = string
  description = "The attribute that is the partition key. Changing it replaces the table."
}

variable "sort_key" {
  type        = string
  description = "The attribute that is the sort key. Changing it replaces the table."
}

variable "expiry" {
  type        = string
  description = "The attribute that says when a row expires. AWS refuses to change it until Time to Live is off."
}

# The ceilings are text, as each can be "unlimited" too.
variable "capacity" {
  type = object({
    mode            = optional(string, "on-demand")
    max_read_units  = optional(string, "12000")
    max_write_units = optional(string, "4000")
    read_units      = optional(number)
    write_units     = optional(number)
  })
  default     = {}
  description = "How the table is charged for. The ceilings are for the mode on-demand, and the other two for provisioned."
}

variable "deletion_protection" {
  type        = bool
  default     = true
  description = "Whether AWS refuses to delete the table."
}
