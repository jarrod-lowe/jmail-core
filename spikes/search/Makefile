# Search spike (docs/design/spikes/SEARCH-SPIKE.md). Run from spikes/search/.
# AWS targets need AWS_PROFILE for the account that holds the old JMAP test
# environment: export it, or put `AWS_PROFILE = ...` in local.mk (git-ignored).
-include local.mk

AWS_REGION ?= ap-southeast-2
export AWS_REGION AWS_PROFILE
PROJECT := jmail-spike-search
LOG_GROUP := /aws/codebuild/$(PROJECT)
VECTORS ?= real
# The model for every run that does model work: haiku-5-5 or haiku-4-5 (the
# presets in searchspike/config.py; this default must match DEFAULT_LLM).
# FRESH=1 lets a step rebuild stale work it makes (another model's, or from changed inputs).
LLM ?= haiku-5-5
FRESH ?=
FRESH_FLAG = $(if $(FRESH),1,0)
# How messages become vectors (searchspike/config.py; these defaults must match
# it). A run with other chunk settings needs its own INDEX, and keeps its own
# results: make spike-stage1 INDEX=spike-chunks-para CHUNK_UNIT=paragraph
INDEX ?= spike-chunks
CHUNK_UNIT ?= slice
CHUNK_CHARS ?= 4000
CHUNK_OVERLAP ?= 2
CHUNK_ELIDE ?= fixed
SUBJECT_VECTOR ?= 1
CHUNK_ENV = SPIKE_INDEX=$(INDEX) CHUNK_UNIT=$(CHUNK_UNIT) CHUNK_CHARS=$(CHUNK_CHARS) \
	CHUNK_OVERLAP=$(CHUNK_OVERLAP) CHUNK_ELIDE=$(CHUNK_ELIDE) SUBJECT_VECTOR=$(SUBJECT_VECTOR)
TF := terraform -chdir=infra
TFVARS := -var-file=spike.tfvars
UV := uv run

# Resolved only when an AWS target runs. GNU Make 3.81 (macOS) doesn't pass
# exported variables to $(shell), so the profile and Region are given to it
# explicitly; without them a profile set in local.mk is ignored and the
# account comes back empty.
AWS_ENV = $(if $(AWS_PROFILE),AWS_PROFILE=$(AWS_PROFILE)) AWS_REGION=$(AWS_REGION)
ACCOUNT = $(shell $(AWS_ENV) aws sts get-caller-identity --query Account --output text 2>/dev/null)
ACCOUNT_ID = $(or $(ACCOUNT),$(error Could not read the AWS account: check AWS_PROFILE and that you are logged in))
BUCKET = $(PROJECT)-$(ACCOUNT_ID)
VECTOR_BUCKET = $(shell $(TF) output -raw vector_bucket 2>/dev/null)
STATE_MACHINE = arn:aws:states:$(AWS_REGION):$(ACCOUNT_ID):stateMachine:$(PROJECT)
# An execution's name: the stage (and the step, when it isn't the whole stage),
# then the time in UTC. Names must be unique for 90 days.
RUN_STAGE = $(or $(STAGE),stage1)
RUN_NAME = $(if $(filter $(STEP),$(RUN_STAGE)),$(STEP),$(RUN_STAGE)-$(STEP))-$(shell date -u +%Y%m%dT%H%M%SZ)
LOCAL_ENV = SPIKE_BUCKET=$(BUCKET) SPIKE_VECTOR_BUCKET=$(VECTOR_BUCKET) \
	JMAP_BLOB_BUCKET=jmap-service-core-blobs-test-$(ACCOUNT) JMAP_ACCOUNT_ID=auto \
	SPIKE_LLM=$(LLM) SPIKE_FRESH=$(FRESH_FLAG) VECTORS=$(VECTORS) $(CHUNK_ENV)

.PHONY: test lint fmt aws-profile llm-check spike-preflight spike-plan spike-infra spike-upload \
	spike-stage1 spike-stage2a spike-stage2b spike-confirm spike-run spike-local \
	spike-status spike-logs spike-stop spike-results spike-review spike-teardown \
	spike-inventory

# --- offline ---

test:
	$(UV) pytest

lint:
	$(UV) ruff format --check .
	$(UV) ruff check .
	terraform fmt -check -recursive infra
	$(TF) init -backend=false -input=false >/dev/null
	$(TF) validate
	@echo "shellcheck: no shell scripts in this folder"

fmt:
	$(UV) ruff format .
	$(UV) ruff check --fix .
	terraform fmt -recursive infra

# --- AWS ---

aws-profile:
	@test -n "$(AWS_PROFILE)" || { echo "Set AWS_PROFILE (or put it in local.mk)"; exit 1; }

## Fails on a model name that isn't a preset, before anything starts.
llm-check:
	SPIKE_LLM=$(LLM) $(UV) python spike.py llm-check

## Read-only checks before the first apply: identity, the model's au. profile and
## quota, the Titan quota, logging. make spike-preflight LLM=haiku-4-5
spike-preflight: aws-profile
	SPIKE_LLM=$(LLM) $(UV) python spike.py preflight

## Show what Terraform would create, saved for spike-infra to apply.
spike-plan: aws-profile
	@test -f infra/spike.tfvars || { echo "Copy infra/spike.tfvars.example to infra/spike.tfvars"; exit 1; }
	$(TF) init -input=false
	$(TF) plan $(TFVARS) -out=tfplan

## Apply the saved plan (review the `make spike-plan` output first).
spike-infra: aws-profile
	$(TF) apply tfplan
	rm -f infra/tfplan

## Zip the runner to s3://<bucket>/source/spike.zip (every run depends on it).
spike-upload: aws-profile
	mkdir -p dist
	rm -f dist/spike.zip
	zip -qr dist/spike.zip buildspec.yml pyproject.toml uv.lock spike.py needles.json \
		searchspike prompts -x '*/__pycache__/*'
	aws s3 cp --only-show-errors dist/spike.zip s3://$(BUCKET)/source/spike.zip

spike-stage1:
	$(MAKE) spike-run STEP=stage1 STAGE=stage1

spike-stage2a:
	$(MAKE) spike-run STEP=stage2a STAGE=stage2a VECTORS=$(VECTORS)

spike-stage2b:
	$(MAKE) spike-run STEP=stage2b STAGE=stage2b VECTORS=$(VECTORS)

## Real-embedding confirmation of a synthetic step, into a fresh spike-chunks-confirm-a or -b
## index: make spike-confirm STEP=a (or b)
spike-confirm:
	@case "$(STEP)" in a|b) ;; *) echo "Set STEP=a or STEP=b"; exit 1;; esac
	$(MAKE) spike-run STEP=confirm-$(STEP) STAGE=confirm-$(STEP) VECTORS=real

## Start a run of one step: make spike-run STEP=embed STAGE=stage1 [LLM=haiku-4-5]
## A run is a Step Functions execution that starts one build after another
## (builds are cut at 45 minutes in this account) until the step is done; see
## infra/orchestrator.asl.json. The model is an input to this run, never baked
## into the project. llm-check runs first (prerequisites run in order), so a bad
## name uploads nothing. Prints the execution's ARN.
spike-run: llm-check spike-upload
	@test -n "$(STEP)" || { echo "Set STEP"; exit 1; }
	aws stepfunctions start-execution --region $(AWS_REGION) \
		--state-machine-arn $(STATE_MACHINE) --name $(RUN_NAME) \
		--query executionArn --output text \
		--input '{"step":"$(STEP)","stage":"$(RUN_STAGE)","vectors":"$(VECTORS)","llm":"$(LLM)","fresh":"$(FRESH_FLAG)","index":"$(INDEX)","unit":"$(CHUNK_UNIT)","chars":"$(CHUNK_CHARS)","overlap":"$(CHUNK_OVERLAP)","elide":"$(CHUNK_ELIDE)","subject":"$(SUBJECT_VECTOR)"}'

## Run a step on the laptop against the same S3 state, mirrored to data/.
spike-local: aws-profile
	@test -n "$(STEP)" || { echo "Set STEP"; exit 1; }
	$(LOCAL_ENV) $(UV) python spike.py $(STEP) --stage $(or $(STAGE),stage1) --cache data

## The latest run: its status, the state it is in, its current build and that
## build's iteration; then progress and the last log lines.
spike-status: aws-profile
	@$(LOCAL_ENV) SPIKE_STATE_MACHINE=$(STATE_MACHINE) $(UV) python spike.py run-status
	@$(LOCAL_ENV) $(UV) python spike.py status
	@aws logs tail $(LOG_GROUP) --since 2h --format short | tail -20

spike-logs: aws-profile
	aws logs tail $(LOG_GROUP) --follow --format short

## Stops every running execution (so no build starts), then its build. Resume
## with the same make command: every step skips finished work.
spike-stop: aws-profile
	SPIKE_STATE_MACHINE=$(STATE_MACHINE) $(UV) python spike.py stop

spike-results: aws-profile
	$(UV) python spike.py results

spike-review: aws-profile
	$(LOCAL_ENV) $(UV) python spike.py review --stage $(or $(STAGE),stage1) --cache data

## Remove everything the spike created; DRY_RUN=1 only lists, FORCE=1 skips the results check.
## Running executions are stopped first, then builds.
spike-teardown: aws-profile
	SPIKE_VECTOR_BUCKET=$(VECTOR_BUCKET) $(UV) python spike.py teardown --var-file spike.tfvars \
		$(if $(DRY_RUN),--dry-run) $(if $(FORCE),--force)

spike-inventory: aws-profile
	SPIKE_VECTOR_BUCKET=$(VECTOR_BUCKET) $(UV) python spike.py inventory
