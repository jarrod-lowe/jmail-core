variable "name" {
  type        = string
  description = "Name of the group that the schedules are in, as chosen by the naming policy. Changing it replaces them all."
}

variable "description" {
  type        = string
  description = "What this schedule is for."
}

variable "expression" {
  type        = string
  description = "When it runs, as a cron expression of EventBridge Scheduler."
}

variable "time_zone" {
  type        = string
  description = "The time zone of that expression, by its name in the IANA database."
}

variable "enabled" {
  type        = bool
  default     = true
  nullable    = false
  description = "Whether AWS starts anything. The schedules are there either way."
}

variable "function_arns" {
  type        = map(string)
  default     = {}
  description = "The functions to start, by their names in the project."
}

variable "queue_arns" {
  type        = map(string)
  default     = {}
  description = "The queues to send a message to, by their names in the project."
}

variable "inputs" {
  type        = map(string)
  description = "The JSON that each function and queue gets, by the same names. AWS fills in its keywords, such as <aws.scheduler.scheduled-time>."
}

variable "schedule_names" {
  type        = map(string)
  description = "Name of the schedule for each function and queue, by the same names, as chosen by the naming policy."
}

variable "role_name" {
  type        = string
  description = "Name of the role with which AWS starts the functions and sends to the queues, as chosen by the naming policy."
}

variable "role_path" {
  type        = string
  description = "IAM path of the role, as chosen by the naming policy."
}

variable "role_boundary_name" {
  type        = string
  description = "Name of the permissions boundary of the role: the most that it may do."
}

variable "errors_alarm_name" {
  type        = string
  description = "Name of the alarm for starts that failed, as chosen by the naming policy."
}

variable "alarm" {
  type = object({
    errors = optional(number, 1)
    send   = optional(bool, true)
  })
  default     = {}
  nullable    = false
  description = "From how many failures to start something in 5 minutes there is an alarm, and whether it sends messages."
}

variable "alarm_topic" {
  type        = string
  default     = ""
  description = "ARN of the SNS topic that gets a message when the alarm goes off, and when it is over. Empty if there is none, and then the alarm tells nobody."
}
