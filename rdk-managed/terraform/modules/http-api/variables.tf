variable "name" {
  type        = string
  description = "The API's name, as chosen by the naming policy."
}

variable "log_group_name" {
  type        = string
  description = "Name of the CloudWatch log group for the log of requests, as chosen by the naming policy."
}

variable "description" {
  type        = string
  description = "What this API is for."
}

variable "domain_name" {
  type        = string
  default     = ""
  nullable    = false
  description = "The full domain name for the API, or empty to use only AWS's own address, which always works."
}

variable "domain_proved" {
  type        = string
  default     = ""
  nullable    = false
  description = "The name of the record that proves the certificate for domain_name, from the module that makes it, so that the certificate is only waited for once the record is there."
}

variable "functions" {
  type        = map(string)
  description = "The ARN of each function that answers calls, by its name in the definitions."
}

variable "routes" {
  type = map(object({
    function      = string
    authorization = string
    pool          = optional(string)
    scope         = optional(string)
  }))
  description = "The calls, by method and path, such as GET /threads/{id}: the function that answers each, and how AWS checks who makes it. That is AWS_IAM, or JWT with one of the pools and the scope as a token has it, or NONE for a call that is in open_routes too."
}

variable "open_routes" {
  type = map(object({
    requests_per_second = optional(number)
    burst               = optional(number)
  }))
  default     = {}
  nullable    = false
  description = "The calls that anyone may make, by method and path as in routes, and how many requests each takes. What is left out is open_requests_per_second and open_burst. No other call can have NONE."
}

variable "open_requests_per_second" {
  type        = number
  default     = 5
  nullable    = false
  description = "How many requests a second each call in open_routes takes, over time, if it does not say."
}

variable "open_burst" {
  type        = number
  default     = 20
  nullable    = false
  description = "How many requests each call in open_routes takes at one moment, above open_requests_per_second, if it does not say."
}

variable "document_function" {
  type        = string
  nullable    = false
  description = "Which of the functions answers GET /openapi.json, with the document that the API publishes. Anyone can call that, and beside it only what is in open_routes."
}

variable "cors_origins" {
  type        = list(string)
  default     = []
  nullable    = false
  description = "The web pages that may make the calls, each as a browser sends it in Origin, such as https://app.example.com. With none, no page elsewhere can."
}

variable "cors_methods" {
  type        = list(string)
  default     = []
  nullable    = false
  description = "The methods that such a page may use, such as GET: those of the calls. It is given also if cors_origins is empty in this environment, and says then that the routes are those for web pages."
}

variable "cors_request_headers" {
  type        = list(string)
  default     = []
  nullable    = false
  description = "The headers that such a page may send, in small letters."
}

variable "cors_reply_headers" {
  type        = list(string)
  default     = []
  nullable    = false
  description = "The headers of an answer that such a page may read, in small letters, beside the few that a browser always lets it read."
}

variable "pools" {
  type = map(object({
    issuer          = string
    client_ids      = map(string)
    test_client_ids = optional(map(string), {})
  }))
  default     = {}
  nullable    = false
  description = "The user pools whose login tokens calls take, by their names in the definitions: who the tokens are from, and the ID of each client that they can be for: the apps that people log in to, and the logins for tests, where the pool has them."
}

variable "requests_per_second" {
  type        = number
  default     = 50
  nullable    = false
  description = "How many requests a second the API takes, over time."
}

variable "burst" {
  type        = number
  default     = 100
  nullable    = false
  description = "How many requests the API takes at one moment, above requests_per_second."
}

variable "log_retention_days" {
  type        = number
  default     = 30
  nullable    = false
  description = "How many days the log of requests is kept."
}

variable "errors_alarm_name" {
  type        = string
  description = "Name of the alarm for answers in the 500s, as chosen by the naming policy."
}

variable "alarm" {
  type = object({
    errors = optional(number, 1)
    send   = optional(bool, true)
  })
  default     = {}
  nullable    = false
  description = "From how many answers in the 500s in 5 minutes there is an alarm, and whether it sends messages."
}

variable "alarm_topic" {
  type        = string
  description = "ARN of the SNS topic that gets a message when an alarm goes off, and when it is over. Empty if there is none, and then an alarm tells nobody."
}
