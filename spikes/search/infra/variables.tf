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

variable "llm_profile_id" {
  description = "Must be an au. inference profile, so personal mail stays in Australia."
  type        = string
  default     = "au.anthropic.claude-haiku-5-5"
  validation {
    condition     = startswith(var.llm_profile_id, "au.")
    error_message = "Only au. inference profiles are allowed."
  }
}

variable "llm_model_id" {
  description = "The foundation model the au. profile routes to."
  type        = string
  default     = "anthropic.claude-haiku-5-5"
}

variable "llm_profile_regions" {
  description = "Regions the au. profile routes to (bedrock get-inference-profile)."
  type        = list(string)
  default     = ["ap-southeast-2", "ap-southeast-4"]
}

variable "llm_price_in" {
  description = "USD per million input tokens, au. geo price in the Price List."
  type        = number
  default     = 0.11
}

variable "llm_price_out" {
  type    = number
  default = 0.55
}

variable "usual_monthly_spend_usd" {
  description = "The account's usual monthly spend; the budget is this plus 30."
  type        = number
}

variable "budget_emails" {
  description = "Who gets the budget alerts."
  type        = list(string)
}
