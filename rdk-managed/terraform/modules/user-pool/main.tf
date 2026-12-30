terraform {
  required_providers {
    aws = {
      source = "hashicorp/aws"
    }
  }
}

data "aws_region" "current" {}
data "aws_partition" "current" {}
data "aws_caller_identity" "current" {}

# The provider adds its tags to its own resources, and not to what the Cloud Control API
# makes. The deploy roles can only touch a pool that has them.
data "aws_default_tags" "this" {}

# Every pool with this name: ours, and any that a deployment made and then lost.
data "aws_cognito_user_pools" "same_name" {
  name = var.name
}

locals {
  # Cognito takes only letters, digits, spaces and + - = . _ : / @ in a tag's value, and up
  # to 256 characters. A description that it takes is the tag as it is. In any other, what
  # it does not take is a space, and the end is cut. If that leaves nothing, the tag is the
  # pool's name. The count is in a pattern because substr counts some letters together.
  purpose = can(regex("^[\\p{L}\\p{Z}\\p{N}_.:/=+@-]{0,256}$", var.description)) ? var.description : coalesce(
    trimspace(regex("^.{0,256}", trimspace(replace(var.description, "/[^\\p{L}\\p{N}_.:/=+@-]+/", " ")))),
    var.name,
  )

  region = data.aws_region.current.region
  login  = "https://${var.name}.auth.${local.region}.amazoncognito.com"

  # What each app can ask for, as it sends it. An output tells it to others.
  client_scopes = { for name, client in var.clients : name => concat(["openid"], [for scope in client.scopes : "${aws_cognito_resource_server.this.identifier}/${scope}"]) }

  test_logins = var.allow_test_logins ? var.test_logins : {}
}

# The provider's own resource for a pool cannot say that a passkey counts as MFA, or set the
# issuer, so the pool is made with the Cloud Control API. All of it is here, as Cognito
# resets each setting that a change leaves out.
resource "aws_cloudcontrolapi_resource" "pool" {
  type_name = "AWS::Cognito::UserPool"

  desired_state = jsonencode({
    UserPoolName       = var.name
    UserPoolTier       = "ESSENTIALS"
    UserPoolTags       = merge(data.aws_default_tags.this.tags, { Purpose = local.purpose })
    DeletionProtection = var.deletion_protection ? "ACTIVE" : "INACTIVE"

    # Neither of these two can be changed later.
    UsernameAttributes    = ["email"]
    UsernameConfiguration = { CaseSensitive = false }

    AdminCreateUserConfig  = { AllowAdminCreateUserOnly = true }
    AccountRecoverySetting = { RecoveryMechanisms = [{ Name = "admin_only", Priority = 1 }] }

    MfaConfiguration            = "ON"
    EnabledMfas                 = ["SOFTWARE_TOKEN_MFA"]
    WebAuthnUserVerification    = "required"
    WebAuthnFactorConfiguration = "MULTI_FACTOR_WITH_USER_VERIFICATION"
    Policies = {
      PasswordPolicy = {
        MinimumLength    = 12
        RequireLowercase = false
        RequireNumbers   = false
        RequireSymbols   = false
        RequireUppercase = false
      }
      SignInPolicy = { AllowedFirstAuthFactors = ["PASSWORD", "WEB_AUTHN"] }
    }

    IssuerConfiguration = { Type = "UPDATED" }
  })

  lifecycle {
    precondition {
      condition     = length(data.aws_default_tags.this.tags) > 0
      error_message = "The AWS provider has no default tags, so nobody could tell whose pool this is. This is an rdk bug: report it."
    }
  }
}

resource "aws_cognito_user_pool_domain" "this" {
  user_pool_id          = aws_cloudcontrolapi_resource.pool.id
  domain                = var.name
  managed_login_version = 2

  lifecycle {
    precondition {
      condition = alltrue([for id in data.aws_cognito_user_pools.same_name.ids : id == aws_cloudcontrolapi_resource.pool.id])
      error_message = format(
        "There is another user pool with the name %s: %s. A deployment that failed may have left it behind. Check in the AWS console that it has no users, delete it, and deploy again. If it has users, do not delete it: find out who made it first.",
        var.name, join(", ", [for id in data.aws_cognito_user_pools.same_name.ids : id if id != aws_cloudcontrolapi_resource.pool.id]),
      )
    }
  }
}

resource "aws_cognito_resource_server" "this" {
  user_pool_id = aws_cloudcontrolapi_resource.pool.id
  identifier   = var.project
  name         = var.project

  dynamic "scope" {
    for_each = var.scopes
    content {
      scope_name        = scope.key
      scope_description = scope.value
    }
  }
}

resource "aws_cognito_user_pool_client" "this" {
  for_each = var.clients

  user_pool_id                  = aws_cloudcontrolapi_resource.pool.id
  name                          = each.key
  generate_secret               = false
  explicit_auth_flows           = ["ALLOW_USER_AUTH"]
  prevent_user_existence_errors = "ENABLED"
  supported_identity_providers  = ["COGNITO"]

  # Never aws.cognito.signin.user.admin: whoever stole such a token could add a passkey.
  allowed_oauth_flows_user_pool_client = true
  allowed_oauth_flows                  = ["code"]
  allowed_oauth_scopes                 = local.client_scopes[each.key]
  callback_urls                        = each.value.return_to
  logout_urls                          = each.value.log_out_to

  access_token_validity   = 15
  id_token_validity       = 15
  refresh_token_validity  = var.login_days
  enable_token_revocation = true
  token_validity_units {
    access_token  = "minutes"
    id_token      = "minutes"
    refresh_token = "days"
  }
  refresh_token_rotation {
    feature                    = "ENABLED"
    retry_grace_period_seconds = 60
  }
}

# The login pages show nothing for a client without one.
resource "aws_cognito_managed_login_branding" "this" {
  for_each = var.clients

  user_pool_id                = aws_cloudcontrolapi_resource.pool.id
  client_id                   = aws_cognito_user_pool_client.this[each.key].id
  use_cognito_provided_values = true
}

# Cognito refuses this while a domain has the classic pages, so the domain is first.
resource "aws_cloudcontrolapi_resource" "sessions" {
  type_name = "AWS::Cognito::UserPoolSessionConfigurationAttachment"

  desired_state = jsonencode({
    UserPoolId          = aws_cloudcontrolapi_resource.pool.id
    UserSessionTracking = "ENABLED"
    TokenSession        = { MaxPerUser = 20 } # AWS needs a number, and this is what it has without one
  })

  depends_on = [aws_cognito_user_pool_domain.this]
}

# Every login is a real one: the browser's last one is never used again.
resource "aws_cloudcontrolapi_resource" "client_sessions" {
  for_each = var.clients

  type_name = "AWS::Cognito::UserPoolClientSessionConfigurationAttachment"

  desired_state = jsonencode({
    UserPoolId = aws_cloudcontrolapi_resource.pool.id
    ClientId   = aws_cognito_user_pool_client.this[each.key].id
    SSOSession = { MaxValidityMinutes = 0 }
  })

  depends_on = [aws_cloudcontrolapi_resource.sessions]
}

# The logins for tests (DD-49): each is an app that logs in as itself, and not a person. The
# secret that Cognito makes here is in Terraform's state, so straight after the apply the
# pipeline makes another, which nobody sees, and deletes this one. The tests then make one
# for each run. The pipeline finds these clients by the start of their names.
resource "aws_cognito_user_pool_client" "test_login" {
  for_each = local.test_logins

  user_pool_id                  = aws_cloudcontrolapi_resource.pool.id
  name                          = "rdk-test-login-${each.key}"
  generate_secret               = true
  prevent_user_existence_errors = "ENABLED"

  # No person can log in to it: there is no other flow, and Cognito wants at least one here.
  explicit_auth_flows                  = ["ALLOW_REFRESH_TOKEN_AUTH"]
  allowed_oauth_flows_user_pool_client = true
  allowed_oauth_flows                  = ["client_credentials"]
  allowed_oauth_scopes                 = [for scope in each.value.scopes : "${aws_cognito_resource_server.this.identifier}/${scope}"]

  access_token_validity = 15
  token_validity_units {
    access_token = "minutes"
  }
}
