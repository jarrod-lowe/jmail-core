variable "role_name" {
  type        = string
  description = "Name of the role that the tests use, as chosen by the naming policy."
}

variable "role_path" {
  type        = string
  description = "IAM path of the role, as chosen by the naming policy for the environment. The apply role may create roles in no other."
}

variable "role_boundary_name" {
  type        = string
  description = "Name of the managed policy that is the role's permissions boundary. It is in the environment's roles stack, in the same account."
}

variable "environment" {
  type        = string
  description = "Name of the environment that the tests are for."
}

variable "repository" {
  type = object({
    owner    = string
    owner_id = string
    name     = string
    id       = string
  })
  description = "The GitHub repository whose pipeline runs the tests, with GitHub's ids."
}

variable "policy_statements" {
  type = list(object({
    effect    = string
    actions   = list(string)
    resources = list(string)
  }))
  description = "IAM policy statements granted to the role by the definition's connections."
}

variable "values" {
  type        = map(string)
  description = "What the connections give, such as an API's address, by the environment variable that the tests get it in."
}
