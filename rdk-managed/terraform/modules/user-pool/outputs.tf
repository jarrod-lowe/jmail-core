# The address that goes with the issuer type UPDATED:
# https://docs.aws.amazon.com/cognito-user-identity-pools/latest/APIReference/API_IssuerConfigurationType.html
output "issuer" {
  value       = "https://issuer-cognito-idp.${local.region}.amazonaws.com/${aws_cloudcontrolapi_resource.pool.id}"
  description = "Who the pool's tokens say they are from: their iss claim."
}

# For rdk's own live-updates alone, which has to name the pool to AWS. An issuer is what anything
# else needs, so no other definition can refer to this.
output "pool_id" {
  value       = aws_cloudcontrolapi_resource.pool.id
  description = "The pool's ID."
}

output "login_url" {
  value       = local.login
  description = "The address of the login pages, https and the host, with no path or slash after it."
  depends_on  = [aws_cognito_user_pool_domain.this, aws_cognito_user_pool_domain.own]
}

output "scopes" {
  value       = { for scope in keys(var.scopes) : scope => "${aws_cognito_resource_server.this.identifier}/${scope}" }
  description = "Each scope as a token has it, by its name in the definition."
}

output "client_ids" {
  value       = { for name, client in aws_cognito_user_pool_client.this : name => client.id }
  description = "The ID of each client, by its name. It is no secret."
}

output "client_scopes" {
  value       = { for name, client in aws_cognito_user_pool_client.this : name => join(" ", local.client_scopes[name]) }
  description = "What each client can ask for, by its name, as it sends it at a login: the scopes with a space between them, openid first."
}

output "logout_addresses" {
  value       = { for name, client in aws_cognito_user_pool_client.this : name => "${local.login}/logout?client_id=${client.id}&logout_uri=${urlencode(var.clients[name].log_out_to[0])}" }
  description = "For each client, the address that logs a browser out of the login pages, and then goes to the first of its log_out_to. An app opens it as soon as it has its tokens."
}

output "passkey_addresses" {
  value       = { for name, client in aws_cognito_user_pool_client.this : name => "${local.login}/passkeys/add?client_id=${client.id}&redirect_uri=${urlencode(var.clients[name].return_to[0])}" }
  description = "For each client, the page where someone who has just logged in can add a passkey. It then goes to the first of the client's return_to."
}

output "test_client_ids" {
  value       = { for name, client in aws_cognito_user_pool_client.test_login : name => client.id }
  description = "The ID of the client of each test login, by its name. There is none where test logins are off."
}

output "test_logins" {
  value = { for name in keys(var.test_logins) : name => var.allow_test_logins ? jsonencode({
    pool_id   = aws_cloudcontrolapi_resource.pool.id
    client_id = aws_cognito_user_pool_client.test_login[name].id
    login_url = local.login
  }) : "off" }
  description = "What the tests need to log in with each test login, by its name, in JSON, or the word off where test logins are off. It has no secret."
  depends_on  = [aws_cognito_user_pool_domain.this, aws_cognito_user_pool_domain.own]
}

# The zone's module makes these two records. The first must not wait for the domain, which waits for it.
output "domain_proof" {
  value = one([for c in aws_acm_certificate.login : {
    name  = one(c.domain_validation_options).resource_record_name
    type  = one(c.domain_validation_options).resource_record_type
    value = one(c.domain_validation_options).resource_record_value
  }])
  description = "The record that proves the certificate for the pool's own domain name, or null without one."
}

output "domain_address" {
  value       = one([for d in aws_cognito_user_pool_domain.own : { target = d.cloudfront_distribution, zone_id = d.cloudfront_distribution_zone_id }])
  description = "What the pool's own domain name leads to, a host name of AWS's and that host's own zone, or null without one."
}

output "project_test_logins" {
  value = { for name, login in var.test_logins : name => var.allow_test_logins ? jsonencode({
    pool_id   = aws_cloudcontrolapi_resource.pool.id
    client_id = aws_cognito_user_pool_client.test_login[name].id
    login_url = local.login
  }) : "off" if length(login.used_by_projects) > 0 }
  description = "The same, for the test logins that other projects may use too. It is what they read."
  depends_on  = [aws_cognito_user_pool_domain.this]
}

# A policy needs some resource, also where there is nothing to allow. No pool can have the
# second name, as a pool's ID begins with its region.
output "test_logins_arn" {
  value       = "arn:${data.aws_partition.current.partition}:cognito-idp:${local.region}:${data.aws_caller_identity.current.account_id}:userpool/${var.allow_test_logins ? aws_cloudcontrolapi_resource.pool.id : "test-logins-are-off"}"
  description = "The pool's ARN, for the role of the tests, or an ARN that matches nothing where test logins are off."
}
