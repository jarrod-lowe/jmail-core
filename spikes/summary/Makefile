# Summary model spike (docs/design/spikes/SUMMARY-SPIKE.md). Run from spikes/summary/;
# README.md has the order, what the owner runs, and what needs approval.
# The AWS commands use AWS_PROFILE: export it, or put it in local.mk (git-ignored).
-include local.mk

ifneq ($(AWS_PROFILE),)
export AWS_PROFILE
endif
export CHECKPOINT_DISABLE := 1
SHELL := /bin/bash
UV := uv run --quiet
TF := terraform -chdir=infra
# The bucket's name holds the account's ID, so 12-digit numbers are masked in what
# Terraform prints. With pipefail, its failure still stops make.
masked = set -o pipefail; $(1) 2>&1 | sed -E 's/[0-9]{12}/************/g'
# CAP_USD=1.50 lowers the cap for a command. Set but empty is refused, not ignored.
ARGS = $(if $(DRY_RUN),--dry-run) $(if $(FORCE),--force) $(if $(ID),--id $(ID)) \
	$(if $(FOLLOWED),--followed $(FOLLOWED)) $(if $(SET),--set $(SET)) \
	$(if $(REGRESSION),--regression) \
	$(if $(filter undefined,$(origin CAP_USD)),,--cap='$(CAP_USD)')

COMMANDS := rehearse fetch-enron enron-stats preflight smoke tune-sample tune tune-show \
	freeze hidden hidden-show hidden-verdict hidden-tally sample price screen-run screen run judge enron-show mark \
	flagged report teardown inventory

.PHONY: test lint fmt plan infra $(COMMANDS)

# --- offline ---

## In four parallel parts (pytest-xdist).
test:
	$(UV) pytest

lint:
	$(UV) ruff format --check .
	$(UV) ruff check .
	terraform fmt -check -recursive infra
	$(TF) init -backend=false -input=false >/dev/null
	$(TF) validate

fmt:
	$(UV) ruff format .
	$(UV) ruff check --fix .
	terraform fmt -recursive infra

# --- the bucket: needs the owner's approval ---

plan:
	@$(call masked,$(TF) init -input=false)
	@$(call masked,$(TF) plan -input=false -out=tfplan)

infra:
	@$(call masked,$(TF) apply -input=false tfplan)
	rm -f infra/tfplan

# --- everything else is `python spike.py <command>` ---

$(COMMANDS):
	@$(UV) python spike.py $@ $(ARGS)
