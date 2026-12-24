# Search spike (docs/design/spikes/SEARCH-SPIKE.md). Run from spikes/search/.
# AWS targets need AWS_PROFILE for the account that holds the old JMAP test
# environment: export it, or put `AWS_PROFILE = ...` in local.mk (git-ignored).
# Terraform's state is in S3 (spike-state-bucket); local.mk and spike.tfvars
# are kept there too (spike-config-push, spike-config-pull).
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
# ALLOW_OFFSHORE=1 lets the rerank step send personal queries and email excerpts to
# Oregon (us-west-2). Only with the owner's agreement, on the command line for that one
# run (never in local.mk). Local runs only: spike-run doesn't pass it on.
ALLOW_OFFSHORE ?=
# LLM_CAP_USD=20 replaces the model's spend cap for a stage (config.py) for one run, up
# to $30: only with the owner's agreement, on the command line (never in local.mk). Local
# runs only: spike-run doesn't pass it on. The cap covers all the stage has ever spent.
LLM_CAP_USD ?=
# RERANK_CAP_USD=2 replaces the rerank step's $1 cap for a stage in the same way, up to $3.
RERANK_CAP_USD ?=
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
# Terraform's state, its lock and the stored config; made outside Terraform so
# that destroying the spike doesn't take its own state with it.
STATE_BUCKET = jmail-spike-tfstate-$(ACCOUNT_ID)
STATE_KEY := search/terraform.tfstate
CONFIG_URI = s3://$(STATE_BUCKET)/config
TF_BACKEND = -backend-config=bucket=$(STATE_BUCKET) -backend-config=key=$(STATE_KEY) \
	-backend-config=region=$(AWS_REGION) -backend-config=use_lockfile=true \
	-backend-config=encrypt=true
# Connects infra/ to the state in S3. A local infra/terraform.tfstate in a
# folder not yet connected is state that was never migrated: init would offer
# to copy it over the state in S3, so it stops instead.
define tf_init
@if [ -f infra/terraform.tfstate ] && ! grep -qs '"type": "s3"' infra/.terraform/terraform.tfstate; then \
	echo "infra/terraform.tfstate is local state not in S3: run make spike-state-migrate" >&2; exit 1; fi
$(TF) init -input=false $(TF_BACKEND)
endef
VECTOR_BUCKET = $(shell $(AWS_ENV) $(TF) output -raw vector_bucket 2>/dev/null)
STATE_MACHINE = arn:aws:states:$(AWS_REGION):$(ACCOUNT_ID):stateMachine:$(PROJECT)
# An execution's name: the stage (and the step, when it isn't the whole stage),
# then the time in UTC. Names must be unique for 90 days.
RUN_STAGE = $(or $(STAGE),stage1)
RUN_NAME = $(if $(filter $(STEP),$(RUN_STAGE)),$(STEP),$(RUN_STAGE)-$(STEP))-$(shell date -u +%Y%m%dT%H%M%SZ)
LOCAL_ENV = SPIKE_BUCKET=$(BUCKET) SPIKE_VECTOR_BUCKET=$(VECTOR_BUCKET) \
	JMAP_BLOB_BUCKET=jmap-service-core-blobs-test-$(ACCOUNT) JMAP_ACCOUNT_ID=auto \
	SPIKE_LLM=$(LLM) SPIKE_FRESH=$(FRESH_FLAG) VECTORS=$(VECTORS) $(CHUNK_ENV) \
	SPIKE_ALLOW_OFFSHORE=$(ALLOW_OFFSHORE) \
	$(if $(LLM_CAP_USD),SPIKE_LLM_CAP_USD=$(LLM_CAP_USD)) \
	$(if $(RERANK_CAP_USD),SPIKE_RERANK_CAP_USD=$(RERANK_CAP_USD))

.PHONY: test lint fmt aws-profile llm-check spike-preflight spike-plan spike-infra spike-upload \
	spike-stage1 spike-stage2a spike-stage2b spike-confirm spike-run spike-local \
	spike-status spike-logs spike-stop spike-results spike-review spike-judge-check \
	spike-grade-check spike-teardown \
	spike-inventory spike-tf-init spike-tf-ready spike-state-bucket spike-state-migrate spike-config-push \
	spike-config-pull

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

## The bucket for Terraform's state and the stored config, if it isn't there:
## versioned, encrypted, private, tagged. Outside Terraform; teardown deletes it last.
spike-state-bucket: aws-profile
	@if aws s3api head-bucket --bucket $(STATE_BUCKET) --expected-bucket-owner $(ACCOUNT_ID) >/dev/null 2>&1; then \
		echo "State bucket $(STATE_BUCKET) exists"; exit 0; fi; \
	set -e; \
	aws s3api create-bucket --bucket $(STATE_BUCKET) --region $(AWS_REGION) \
		--create-bucket-configuration LocationConstraint=$(AWS_REGION) >/dev/null; \
	aws s3api put-public-access-block --bucket $(STATE_BUCKET) --public-access-block-configuration \
		BlockPublicAcls=true,IgnorePublicAcls=true,BlockPublicPolicy=true,RestrictPublicBuckets=true; \
	aws s3api put-bucket-ownership-controls --bucket $(STATE_BUCKET) \
		--ownership-controls 'Rules=[{ObjectOwnership=BucketOwnerEnforced}]'; \
	aws s3api put-bucket-encryption --bucket $(STATE_BUCKET) --server-side-encryption-configuration \
		'{"Rules":[{"ApplyServerSideEncryptionByDefault":{"SSEAlgorithm":"AES256"}}]}'; \
	aws s3api put-bucket-versioning --bucket $(STATE_BUCKET) --versioning-configuration Status=Enabled; \
	aws s3api put-bucket-tagging --bucket $(STATE_BUCKET) --tagging \
		'TagSet=[{Key=Name,Value=jmail-spike-tfstate},{Key=Application,Value=jmail-spike},{Key=jmail:spike,Value=search}]'; \
	echo "Made state bucket $(STATE_BUCKET)"

## One-off: copy the local infra/terraform.tfstate into S3. Refuses if S3
## already has state, so it never overwrites it. It counts Contents: the CLI's
## paginated text output drops KeyCount, which then reads None either way.
spike-state-migrate: spike-state-bucket
	@test -f infra/terraform.tfstate || { echo "No local infra/terraform.tfstate: nothing to migrate"; exit 0; }; \
	n=$$(aws s3api list-objects-v2 --bucket $(STATE_BUCKET) --prefix $(STATE_KEY) \
		--query 'length(Contents || `[]`)' --output text) || exit 1; \
	if [ "$$n" != "0" ]; then \
		echo "s3://$(STATE_BUCKET)/$(STATE_KEY) already exists; not overwriting it with local state" >&2; \
		exit 1; fi; \
	echo "$(TF) init -input=false -migrate-state -force-copy ..."; \
	$(TF) init -input=false -migrate-state -force-copy $(TF_BACKEND) && \
	echo "State is in S3. The local infra/terraform.tfstate* files are no longer used."

## Connect infra/ to the state in S3 (targets that read Terraform's outputs do this).
spike-tf-init: aws-profile
	$(tf_init)

## Run first by targets that read Terraform's outputs: connects infra/ to the
## state in S3 unless Terraform's metadata already names the S3 backend (the
## metadata from a local backend doesn't count, and init's local-state check runs).
spike-tf-ready: aws-profile
	@if grep -qs '"type": "s3"' infra/.terraform/terraform.tfstate; then exit 0; fi; \
	$(MAKE) --no-print-directory spike-tf-init

## Copy infra/spike.tfvars and local.mk (those present) to the state bucket.
spike-config-push: aws-profile
	@for f in infra/spike.tfvars local.mk; do \
		if [ -f $$f ]; then \
			aws s3 cp --only-show-errors $$f $(CONFIG_URI)/$$(basename $$f) || exit 1; \
			echo "pushed $$f"; \
		else echo "no $$f here; skipped"; fi; \
	done

## Fetch them on another machine: make spike-config-pull AWS_PROFILE=<profile>
## Keeps a local file that exists unless FORCE=1.
spike-config-pull: aws-profile
	@for pair in spike.tfvars:infra/spike.tfvars local.mk:local.mk; do \
		name=$${pair%%:*}; dest=$${pair#*:}; \
		if [ -f $$dest ] && [ -z "$(FORCE)" ]; then \
			echo "kept $$dest: it exists here (FORCE=1 overwrites it)"; continue; fi; \
		if ! aws s3api head-object --bucket $(STATE_BUCKET) --key config/$$name >/dev/null 2>&1; then \
			echo "no config/$$name in $(STATE_BUCKET) (or no access); skipped"; continue; fi; \
		aws s3 cp --only-show-errors $(CONFIG_URI)/$$name $$dest || exit 1; \
		echo "pulled $$dest"; \
	done

## Show what Terraform would create, saved for spike-infra to apply.
spike-plan: aws-profile
	@test -f infra/spike.tfvars || { echo "Copy infra/spike.tfvars.example to infra/spike.tfvars"; exit 1; }
	$(tf_init)
	$(TF) plan $(TFVARS) -out=tfplan
	@echo "Changed infra/spike.tfvars or local.mk? Run make spike-config-push to keep the copy in S3."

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
spike-local: aws-profile spike-tf-ready
	@test -n "$(STEP)" || { echo "Set STEP"; exit 1; }
	$(LOCAL_ENV) $(UV) python spike.py $(STEP) --stage $(or $(STAGE),stage1) --cache data

## The latest run: its status, the state it is in, its current build and that
## build's iteration; then progress and the last log lines.
spike-status: aws-profile spike-tf-ready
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

spike-review: aws-profile spike-tf-ready
	$(LOCAL_ENV) $(UV) python spike.py review --stage $(or $(STAGE),stage1) --cache data

## The owner's own check of the judge-top step. It shows personal mail: for the
## owner only, in their own terminal.
spike-judge-check: aws-profile spike-tf-ready
	$(LOCAL_ENV) $(UV) python spike.py judge-top-check --stage $(or $(STAGE),stage1) --cache data

## The owner's own check of the grade-top step, as spike-judge-check.
spike-grade-check: aws-profile spike-tf-ready
	$(LOCAL_ENV) $(UV) python spike.py grade-top-check --stage $(or $(STAGE),stage1) --cache data

## Remove everything the spike created; DRY_RUN=1 only lists, FORCE=1 skips the results check.
## Running executions are stopped first, then builds.
spike-teardown: aws-profile spike-tf-ready
	SPIKE_VECTOR_BUCKET=$(VECTOR_BUCKET) $(UV) python spike.py teardown --var-file spike.tfvars \
		$(if $(DRY_RUN),--dry-run) $(if $(FORCE),--force)

spike-inventory: aws-profile
	SPIKE_VECTOR_BUCKET=$(VECTOR_BUCKET) $(UV) python spike.py inventory
