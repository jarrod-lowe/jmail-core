# The variables that tools/cold-start takes reach it when they are on the command line:
#   make cold-start MEMORY="512 1024" ROUNDS=4
.PHONY: cold-start
cold-start:
	@tools/cold-start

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

# Deletes core's messages in test, and all else but who has which account and address, with the login of AWS_PROFILE. It
# counts first, and asks. With DRY_RUN=1 it only counts:
#   make reset ENV=test DRY_RUN=1
.PHONY: reset
reset: export RESET_ENV = $(value ENV)
reset: export RESET_DRY_RUN = $(value DRY_RUN)
reset:
	@go run ./cmd/operator reset -env "$$RESET_ENV" -dry-run "$$RESET_DRY_RUN"
