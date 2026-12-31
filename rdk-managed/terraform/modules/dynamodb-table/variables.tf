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

# The days are text, as they can be "none" too.
variable "backup" {
  type = object({
    days = optional(string, "35")
  })
  default     = {}
  description = "How many days back the table can be restored to, 1 to 35, or none for no backups."
}

variable "deletion_protection" {
  type        = bool
  default     = true
  description = "Whether AWS refuses to delete the table."
}

variable "relay" {
  type = object({
    events   = list(string)
    filters  = list(string)
    zip_path = string
  })
  default     = null
  description = "What sends the table's events to event buses: each event as <bus>/<event>, the filters of AWS that run the relay (none for every change), and its code. Null for a table that sends none, which then has no stream."
}

variable "relay_names" {
  type        = map(string)
  default     = {}
  description = "Names of what a table that sends events has besides: the function, role, log_group, the queues waiting and unsent, and the alarms."
}

variable "buses" {
  type        = map(string)
  default     = {}
  description = "ARN of each event bus that the table sends to, by the name of its definition."
}

variable "listeners" {
  type        = map(string)
  default     = {}
  description = "ARN of the last subscriber of each event bus that the table sends to, by the name of the bus's definition. A subscriber gets only what comes after it, so the relay starts, and changes, only once they are there."
}

variable "retries" {
  type = map(object({
    keep_trying_minutes = optional(number, 1440)
  }))
  default     = {}
  nullable    = false
  description = "How long to keep trying to reach the bus, by <bus>/<event>. The relay's own default, a day, is for one that is not here."
}

variable "alarm" {
  type = object({
    unsent          = optional(number, 1)
    waiting_minutes = optional(number, 15)
    behind_minutes  = optional(number, 15)
    relay_errors    = optional(number, 1)
    send            = optional(bool, true)
  })
  default     = {}
  nullable    = false
  description = "When the alarms of a table that sends events go off, and whether they send messages."
}

variable "alarm_topic" {
  type        = string
  default     = ""
  description = "ARN of the SNS topic that gets a message when an alarm goes off, and when it is over. Empty if there is none, and then an alarm tells nobody."
}

variable "role_path" {
  type        = string
  default     = ""
  description = "Path of the relay's IAM role. The apply role can create no other."
}

variable "role_boundary_name" {
  type        = string
  default     = ""
  description = "Name of the permissions boundary that the relay's role must have."
}
