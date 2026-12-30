variable "name" {
  type        = string
  description = "The name of the API and of its channel namespace, as chosen by the naming policy. Each channel starts with it."
}

variable "description" {
  type        = string
  description = "What these live updates are for."
}

variable "pool_id" {
  type        = string
  description = "The ID of the user pool whose login tokens let people connect."
}

variable "issuer" {
  type        = string
  description = "Who that pool's tokens say they are from: their iss claim."
}

variable "scope" {
  type        = string
  description = "The scope that a token needs, as a token has it."
}

variable "function_arn" {
  type        = string
  description = "ARN of the function that decides who may listen."
}

variable "role_name" {
  type        = string
  description = "Name of the role with which AppSync calls the function, as chosen by the naming policy."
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
  description = "Name of the alarm for errors of AWS's own, as chosen by the naming policy."
}

variable "alarm" {
  type = object({
    errors = optional(number, 5)
    send   = optional(bool, true)
  })
  default     = {}
  nullable    = false
  description = "From how many errors of AWS's own in 5 minutes there is an alarm, and whether it sends messages."
}

variable "alarm_topic" {
  type        = string
  description = "ARN of the SNS topic that gets a message when an alarm goes off, and when it is over. Empty if there is none, and then an alarm tells nobody."
}
