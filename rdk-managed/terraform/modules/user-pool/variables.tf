variable "name" {
  type        = string
  description = "The pool's name, whole, and the first part of its login address at Cognito. Another name makes a new address, and every passkey is useless then, unless the pool has a domain_name."
}

variable "project" {
  type        = string
  description = "The project's name, which is the first part of each scope in a token."
}

variable "description" {
  type        = string
  description = "Who this pool is for."
}

variable "scopes" {
  type        = map(string)
  description = "What a token can be for: the name of each scope, without the project's, and what it allows."
}

variable "clients" {
  type = map(object({
    return_to  = list(string)
    log_out_to = list(string)
    scopes     = list(string)
  }))
  description = "The apps that people log in to, by name: where the login page may send people back to, where they may go after they log out, and the scopes that the app can ask for."
}

variable "login_days" {
  type        = number
  default     = 30
  description = "How many days a login lasts. Using the app does not extend it."
}

variable "deletion_protection" {
  type        = bool
  default     = true
  description = "Whether AWS refuses to delete the pool."
}

variable "test_logins" {
  type = map(object({
    scopes           = list(string)
    used_by_projects = optional(list(string), [])
  }))
  default     = {}
  description = "The logins for the tests that run after a deployment, by name: the scopes that the tokens of each have, and the other projects whose tests may use it."
}

variable "allow_test_logins" {
  type        = bool
  default     = false
  description = "Whether the pool has its test logins in this environment. rdk always says, from the type of the environment and the policies."
}

variable "domain_name" {
  type        = string
  default     = ""
  description = "The full domain name for the login pages, or empty to use only Cognito's own address. Passkeys belong to it, so another one makes them all useless."
}

variable "domain_proved" {
  type        = string
  default     = ""
  description = "The name of the record that proves the certificate for domain_name, from the module that makes it, so that the certificate is only waited for once the record is there."
}

variable "domain_after" {
  type        = list(string)
  default     = []
  description = "What domain_name waits for: the address records of the sites in the same zone. Its value is not used."
}
