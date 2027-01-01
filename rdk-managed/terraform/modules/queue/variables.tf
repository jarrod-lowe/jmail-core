variable "name" {
  type        = string
  description = "Queue name, whole. Changing it replaces the queue."
}

variable "set_aside_name" {
  type        = string
  description = "Name of the queue for messages whose last try failed. It is only made if there is a function. Changing it replaces that queue."
}

variable "description" {
  type        = string
  description = "What this queue is for."
}

variable "function_arn" {
  type        = string
  default     = null
  description = "The function that handles the messages. Without one the queue only holds them."
}

variable "function_role_name" {
  type        = string
  default     = null
  description = "Name of that function's role, which gets a policy to handle this queue."
}

# Nothing about the queue itself may depend on the two above: a function that sends to its own
# queue would then depend on itself.
variable "function_timeout_seconds" {
  type        = number
  default     = null
  description = "How long that function may run, in seconds."
}

variable "retry" {
  type = object({
    waits_seconds = optional(list(number), [60, 300, 900, 3600])
  })
  default     = {}
  description = "How long to wait after each failed try, in seconds. There is one more try than there are waits."
}

variable "delay" {
  type = object({
    delay_seconds = optional(number, 0)
  })
  default     = {}
  description = "How long each new message waits before the function can get it, in seconds."
}

variable "max_concurrent" {
  type        = number
  default     = 5
  nullable    = false
  description = "The most copies of the function that this queue runs at once."
}

variable "messages_per_call" {
  type        = number
  default     = 1
  nullable    = false
  description = "How many messages the function may get in one call."
}

variable "senders" {
  type = map(object({
    rule = optional(string)
    bus  = optional(string)
    role = optional(string)
  }))
  default     = {}
  description = "What outside the project may send: EventBridge rules, with their bus if it is not the default one, and IAM roles, by name. The keys mean nothing."
}

variable "deletion_protection" {
  type        = bool
  default     = true
  nullable    = false
  description = "Whether the apply role is refused when it deletes the queue."
}

variable "set_aside_alarm_name" {
  type        = string
  description = "Name of the alarm for messages that were set aside. It is only made if there is a function."
}

variable "waiting_alarm_name" {
  type        = string
  description = "Name of the alarm for a message that has waited too long. It is only made if there is a function."
}

variable "stopped_alarm_name" {
  type        = string
  description = "Name of the alarm for a queue that is stopped. It is only made if there is a function."
}

variable "alarm" {
  type = object({
    set_aside      = optional(number, 1)
    oldest_minutes = optional(number, 15)
    undelivered    = optional(number, 1)
    unrecorded     = optional(number, 1)
    send           = optional(bool, true)
  })
  default     = {}
  nullable    = false
  description = "From how many set-aside messages, and from how many minutes that the oldest message has waited, there is an alarm; from how many records of events that were not delivered, and from how many events in 5 minutes without a record; and whether the alarms send messages."
}

variable "alarm_topic" {
  type        = string
  default     = ""
  description = "ARN of the SNS topic that gets a message when an alarm goes off, and when it is over. Empty if there is none, and then an alarm tells nobody. A queue without a function and without events has no alarms, and no use for it."
}

variable "events" {
  type = map(object({
    bus   = string
    names = string
    data  = optional(string)
  }))
  default     = {}
  description = "The events that the queue gets, by <bus>/<which entry>: the ARN of the bus, and AWS's filters of the names and of what is in the events."
}

variable "event_names" {
  type        = map(string)
  default     = {}
  description = "Names of what a queue that gets events has besides: the role, the queue undelivered, two alarms, and a subscriber for each key of events."
}

variable "subscribers" {
  type        = map(string)
  default     = {}
  description = "ARN of the subscriber for each key of events, which the root module makes with subscriber/. Only the alarm may depend on it."
}

variable "retries" {
  type = map(object({
    keep_trying_minutes = optional(number, 1440)
  }))
  default     = {}
  nullable    = false
  description = "How long AWS keeps trying to deliver an event, for each key of events."
}

variable "role_path" {
  type        = string
  default     = ""
  description = "Path of the role that EventBridge delivers events with. The apply role can create no other."
}

variable "role_boundary_name" {
  type        = string
  default     = ""
  description = "Name of the permissions boundary that this role must have."
}
