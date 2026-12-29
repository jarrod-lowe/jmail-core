terraform {
  required_providers {
    aws = {
      source = "hashicorp/aws"
    }
  }
}

# Other projects read these at their own next deploy. A parameter says where something is, and
# lets nobody use it.
resource "aws_ssm_parameter" "this" {
  for_each = var.parameters

  name = each.value.name
  type = "String"

  # Plain text on purpose, which "value" would hide in every plan.
  insecure_value = each.value.value

  lifecycle {
    precondition {
      # A value that only the deployment finds out is checked then.
      condition     = try(length(each.value.value) >= 1 && length(each.value.value) <= 512, false)
      error_message = "The address ${each.key} has to be 1 to 512 characters. The definition ${each.value.definition} publishes it: look at the output of the module that it is from."
    }
  }
}
