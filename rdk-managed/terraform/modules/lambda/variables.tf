variable "name" {
  type        = string
  description = "Function name, as chosen by the naming policy."
}

variable "role_name" {
  type        = string
  description = "Name of the function's execution role, as chosen by the naming policy."
}

variable "role_path" {
  type        = string
  description = "IAM path of the execution role, as chosen by the naming policy for the environment. The apply role may create roles in no other."
}

variable "role_boundary_name" {
  type        = string
  description = "Name of the managed policy that is the execution role's permissions boundary. It is in the environment's roles stack, in the same account."
}

variable "log_group_name" {
  type        = string
  description = "Name of the function's CloudWatch log group, as chosen by the naming policy. Lambda writes to the group named by logging_config, so it need not be /aws/lambda/<function>."
}

variable "description" {
  type        = string
  description = "What this function does."
}

variable "memory_mb" {
  type        = number
  description = "Memory in MB, which also scales CPU."
}

variable "timeout_seconds" {
  type        = number
  description = "Longest a single invocation may run, in seconds."
}

variable "log_retention_days" {
  type        = number
  default     = 30
  description = "How many days the function's logs are kept."
}

variable "zip_path" {
  type        = string
  description = "Path to the zip holding the compiled bootstrap binary; written by the build step before terraform runs."
}

# Region-specific, so a literal default is impossible: a variable default
# cannot read a data source. null means "use the pinned layer for the current
# region" (see local.adot_layer_arn); set it to move to another layer.
variable "adot_layer_arn" {
  type        = string
  default     = null
  description = "ARN of the AWS Distro for OpenTelemetry collector layer; null selects the pinned arm64 layer for the current region."
}

variable "policy_statements" {
  type = list(object({
    effect    = string
    actions   = list(string)
    resources = list(string)
    conditions = optional(list(object({
      test     = string
      variable = string
      values   = list(string)
    })), [])
  }))
  default     = []
  description = "IAM policy statements granted to the function's role by its connections; empty means no extra policy."
}

variable "access_policies" {
  type        = map(string)
  default     = {}
  description = "IAM policies, as JSON, granted to the function's role by the `access` of the user's modules it connects to, by module."
}

variable "connection_values" {
  type        = map(string)
  default     = {}
  description = "Environment variables the function receives from its connections."
}

variable "variables" {
  type        = map(string)
  default     = {}
  description = "Environment variables that the function's definition sets."
}

variable "environment" {
  type = object({
    name = string
    type = string
  })
  description = "The environment the function is deployed to. It gets the name and the type as RDK_ENVIRONMENT and RDK_ENVIRONMENT_TYPE."
}

# Not map(any): Terraform would then want all of one type.
variable "callers" {
  type        = any
  default     = {}
  description = "What the function's code has to know of each definition that calls it, by its name, such as a queue's waits. The function gets it as RDK_CALLERS, in JSON."
}

variable "errors_alarm_name" {
  type        = string
  description = "Name of the alarm for failed runs, as chosen by the naming policy."
}

variable "alarm" {
  type = object({
    errors = optional(number, 1)
    send   = optional(bool, true)
  })
  default     = {}
  nullable    = false
  description = "From how many failed runs in 5 minutes there is an alarm, and whether it sends messages."
}

variable "alarm_topic" {
  type        = string
  description = "ARN of the SNS topic that gets a message when an alarm goes off, and when it is over. Empty if there is none, and then an alarm tells nobody."
}
