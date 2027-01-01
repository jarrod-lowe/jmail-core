# The variables that tools/cold-start takes reach it when they are on the command line:
#   make cold-start MEMORY="512 1024" ROUNDS=4
.PHONY: cold-start
cold-start:
	@tools/cold-start

# given is a variable that is on the command line. LANGUAGE and others may be in the environment for another reason.
given = $(if $(filter command,$(origin $1)),$(value $1))

# Makes a user, with an account, for somebody who can log in already, with the login of AWS_PROFILE:
#   make create-user ENV=test NAME="Sam Sample" EMAIL=sam@madeup.example
# ACCOUNT_NAME, if not the same as NAME, and LANGUAGE, if not en, are for the account. The address is only for finding
# the login: it isn't stored or shown. Doing it again changes nothing, and gives the account's ID again.
.PHONY: create-user
create-user: export CREATE_ENV = $(call given,ENV)
create-user: export CREATE_NAME = $(call given,NAME)
create-user: export CREATE_EMAIL = $(call given,EMAIL)
create-user: export CREATE_ACCOUNT_NAME = $(call given,ACCOUNT_NAME)
create-user: export CREATE_LANGUAGE = $(call given,LANGUAGE)
create-user:
	@go run ./cmd/operator create-user -env "$$CREATE_ENV" -name "$$CREATE_NAME" -login "$$CREATE_EMAIL" \
		-account-name "$$CREATE_ACCOUNT_NAME" -language "$$CREATE_LANGUAGE"

# Gives somebody who lost their passkey a new login, with a password that they use once, and removes all their old ones.
# Their accounts and messages stay as they are. It says whose login it is, and asks. With DRY_RUN=1 it only says:
#   make replace-login ENV=test EMAIL=sam@madeup.example DRY_RUN=1
# If it stops halfway, it says which command finishes it, which has their ID as USER. For the steps, see "Getting back in
# after losing a passkey" in docs/design/architecture/SECURITY.md.
.PHONY: replace-login
replace-login: export REPLACE_ENV = $(call given,ENV)
replace-login: export REPLACE_EMAIL = $(call given,EMAIL)
replace-login: export REPLACE_USER = $(call given,USER)
replace-login: export REPLACE_DRY_RUN = $(call given,DRY_RUN)
replace-login:
	@go run ./cmd/operator replace-login -env "$$REPLACE_ENV" -login "$$REPLACE_EMAIL" -user "$$REPLACE_USER" \
		-dry-run "$$REPLACE_DRY_RUN"

# Gives an address to an account, with the login of AWS_PROFILE:
#   make claim-address ENV=test ACCOUNT=madeup1 KIND=madeup ADDRESS=someone@madeup.example
# It is stored exactly as you write it, so write it as its type of message gives it to core.
.PHONY: claim-address
claim-address: export CLAIM_ENV = $(value ENV)
claim-address: export CLAIM_ACCOUNT = $(value ACCOUNT)
claim-address: export CLAIM_KIND = $(value KIND)
claim-address: export CLAIM_ADDRESS = $(value ADDRESS)
claim-address:
	@go run ./cmd/operator claim-address -env "$$CLAIM_ENV" -account "$$CLAIM_ACCOUNT" -kind "$$CLAIM_KIND" -address "$$CLAIM_ADDRESS"

# Registers a made-up type, sends core a message of it, and looks for that in the list, with the login of AWS_PROFILE:
#   make sample ENV=test
.PHONY: sample
sample: export SAMPLE_ENV = $(value ENV)
sample:
	@go run ./cmd/operator sample -env "$$SAMPLE_ENV"

# Deletes core's messages and search indexes in test, and all else but who has which account and address, with the login of
# AWS_PROFILE. It counts first, and asks. Then it stores the message that jmail-web's browser test opens. With DRY_RUN=1 it
# only counts:
#   make reset ENV=test DRY_RUN=1
.PHONY: reset
reset: export RESET_ENV = $(value ENV)
reset: export RESET_DRY_RUN = $(value DRY_RUN)
reset:
	@go run ./cmd/operator reset -env "$$RESET_ENV" -dry-run "$$RESET_DRY_RUN"
