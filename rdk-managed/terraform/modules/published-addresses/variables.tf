variable "parameters" {
  type = map(object({
    definition = string
    name       = string
    value      = string
  }))
  description = "What all the definitions publish, by address and value: the definition's name, for messages, the parameter's whole name, and the text to put in it."
}
