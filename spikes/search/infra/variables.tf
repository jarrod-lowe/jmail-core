variable "region" {
  type    = string
  default = "ap-southeast-2"
}

variable "jmap_table" {
  description = "The old JMAP system's email table (read only)."
  type        = string
  default     = "jmap-service-email-data-test"
}

variable "jmap_blob_bucket_prefix" {
  description = "The old blob bucket, without the -<account id> suffix (read only)."
  type        = string
  default     = "jmap-service-core-blobs-test"
}

variable "jmap_account_id" {
  description = "JMAP account to extract, or auto for the account with the most emails."
  type        = string
  default     = "auto"
}

variable "embed_model_id" {
  type    = string
  default = "amazon.titan-embed-text-v2:0"
}

variable "llm_profiles" {
  description = <<-EOT
    The au. inference profiles the runner may call, keyed by the preset name
    in searchspike/config.py, each with the foundation model it routes to.
    Which one a build uses is chosen when it starts (make ... LLM=<name>).
    Only au. profiles by default, as we prefer to keep personal mail in
    Australia.
  EOT
  type = map(object({
    profile_id = string
    model_id   = string
  }))
  default = {
    "haiku-5-5" = {
      profile_id = "au.anthropic.claude-haiku-5-5"
      model_id   = "anthropic.claude-haiku-5-5"
    }
    "haiku-4-5" = {
      profile_id = "au.anthropic.claude-haiku-4-5-20251001-v1:0"
      model_id   = "anthropic.claude-haiku-4-5-20251001-v1:0"
    }
  }
  validation {
    condition     = alltrue([for p in values(var.llm_profiles) : startswith(p.profile_id, "au.")])
    error_message = "Only au. inference profiles are allowed."
  }
}

variable "llm_profile_regions" {
  description = "Regions the au. profiles route to (bedrock get-inference-profile)."
  type        = list(string)
  default     = ["ap-southeast-2", "ap-southeast-4"]
}

variable "usual_monthly_spend_usd" {
  description = "The account's usual monthly spend; the budget is this plus 40."
  type        = number
}

variable "budget_emails" {
  description = "Who gets the budget alerts."
  type        = list(string)
}
