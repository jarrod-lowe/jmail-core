variable "name" {
  type        = string
  description = "The inference profile's name, whole. Another name replaces the profile."
}

variable "description" {
  type        = string
  description = "What this model is for."
}

variable "model" {
  type        = string
  description = "The ID of the model, or of one of AWS's cross-Region inference profiles."
}

variable "cross_region" {
  type        = bool
  description = "Whether the ID is that of a cross-Region inference profile."
}

variable "region" {
  type        = string
  default     = null
  description = "The Region to call the model in. null is the environment's own."
}
