# The address that goes with the issuer type UPDATED:
# https://docs.aws.amazon.com/cognito-user-identity-pools/latest/APIReference/API_IssuerConfigurationType.html
output "issuer" {
  value       = "https://issuer-cognito-idp.${local.region}.amazonaws.com/${aws_cloudcontrolapi_resource.pool.id}"
  description = "Who the pool's tokens say they are from: their iss claim."
}

output "login_url" {
  value       = local.login
  description = "The address of the login pages, https and the host, with no path or slash after it."
  depends_on  = [aws_cognito_user_pool_domain.this]
}

output "scopes" {
  value       = { for scope in keys(var.scopes) : scope => "${aws_cognito_resource_server.this.identifier}/${scope}" }
  description = "Each scope as a token has it, by its name in the definition."
}

output "client_ids" {
  value       = { for name, client in aws_cognito_user_pool_client.this : name => client.id }
  description = "The ID of each client, by its name. It is no secret."
}

output "logout_addresses" {
  value       = { for name, client in aws_cognito_user_pool_client.this : name => "${local.login}/logout?client_id=${client.id}&logout_uri=${urlencode(var.clients[name].log_out_to[0])}" }
  description = "For each client, the address that logs a browser out of the login pages, and then goes to the first of its log_out_to. An app opens it as soon as it has its tokens."
}

output "passkey_addresses" {
  value       = { for name, client in aws_cognito_user_pool_client.this : name => "${local.login}/passkeys/add?client_id=${client.id}&redirect_uri=${urlencode(var.clients[name].return_to[0])}" }
  description = "For each client, the page where someone who has just logged in can add a passkey. It then goes to the first of the client's return_to."
}
