# Search spike (docs/design/spikes/SEARCH-SPIKE.md). Run from spikes/search/.
# AWS targets need AWS_PROFILE for the account that holds the old JMAP test
# environment: export it, or put `AWS_PROFILE = ...` in local.mk (git-ignored).
-include local.mk

AWS_REGION ?= ap-southeast-2
export AWS_REGION AWS_PROFILE
PROJECT := jmail-spike-search
LOG_GROUP := /aws/codebuild/$(PROJECT)
VECTORS ?= real
TF := terraform -chdir=infra
TFVARS := -var-file=spike.tfvars
UV := uv run

# Resolved only when an AWS target runs.
ACCOUNT = $(shell aws sts get-caller-identity --query Account --output text)
BUCKET = $(PROJECT)-$(ACCOUNT)
VECTOR_BUCKET = $(shell $(TF) output -raw vector_bucket 2>/dev/null)
LOCAL_ENV = SPIKE_BUCKET=$(BUCKET) SPIKE_VECTOR_BUCKET=$(VECTOR_BUCKET) \
	JMAP_BLOB_BUCKET=jmap-service-core-blobs-test-$(ACCOUNT) JMAP_ACCOUNT_ID=auto \
	LLM_MODEL_ID=$${LLM_MODEL_ID:-au.anthropic.claude-haiku-5-5} VECTORS=$(VECTORS)

.PHONY: test lint fmt aws-profile spike-preflight spike-plan spike-infra spike-upload \
	spike-upload-enron spike-stage1 spike-stage2a spike-stage2b spike-confirm spike-run spike-local \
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

## Read-only checks before the first apply: identity, au. profile, quotas, logging.
spike-preflight: aws-profile
	$(UV) python spike.py preflight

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

## Upload a hand-downloaded Enron archive: make spike-upload-enron ENRON_TGZ=path
spike-upload-enron: aws-profile
	@test -f "$(ENRON_TGZ)" || { echo "Set ENRON_TGZ to the downloaded .tgz"; exit 1; }
	aws s3 cp "$(ENRON_TGZ)" s3://$(BUCKET)/raw/enron/enron_mail_20150507.tgz

spike-stage1:
	$(MAKE) spike-run STEP=stage1 STAGE=stage1

spike-stage2a:
	$(MAKE) spike-run STEP=stage2a STAGE=stage2a VECTORS=$(VECTORS)

spike-stage2b:
	$(MAKE) spike-run STEP=stage2b STAGE=stage2b VECTORS=$(VECTORS)

## Real-embedding confirmation of a synthetic step, into a fresh spike-confirm-a or -b
## index: make spike-confirm STEP=a (or b)
spike-confirm:
	@case "$(STEP)" in a|b) ;; *) echo "Set STEP=a or STEP=b"; exit 1;; esac
	$(MAKE) spike-run STEP=confirm-$(STEP) STAGE=confirm-$(STEP) VECTORS=real

## Start a build for one step: make spike-run STEP=embed STAGE=stage1
spike-run: spike-upload
	@test -n "$(STEP)" || { echo "Set STEP"; exit 1; }
	aws codebuild start-build --project-name $(PROJECT) --query build.id --output text \
		--environment-variables-override \
		name=SPIKE_STEP,value=$(STEP),type=PLAINTEXT \
		name=SPIKE_STAGE,value=$(or $(STAGE),stage1),type=PLAINTEXT \
		name=VECTORS,value=$(VECTORS),type=PLAINTEXT

## Run a step on the laptop against the same S3 state, mirrored to data/.
spike-local: aws-profile
	@test -n "$(STEP)" || { echo "Set STEP"; exit 1; }
	$(LOCAL_ENV) $(UV) python spike.py $(STEP) --stage $(or $(STAGE),stage1) --cache data

spike-status: aws-profile
	@id=$$(aws codebuild list-builds-for-project --project-name $(PROJECT) \
		--sort-order DESCENDING --query 'ids[0]' --output text); \
	aws codebuild batch-get-builds --ids $$id --output table \
		--query 'builds[0].{id:id,status:buildStatus,phase:currentPhase,start:startTime,end:endTime}'
	@$(LOCAL_ENV) $(UV) python spike.py status
	@aws logs tail $(LOG_GROUP) --since 2h --format short | tail -20

spike-logs: aws-profile
	aws logs tail $(LOG_GROUP) --follow --format short

spike-stop: aws-profile
	@for id in $$(aws codebuild list-builds-for-project --project-name $(PROJECT) \
		--query 'ids[0:5]' --output text); do \
		s=$$(aws codebuild batch-get-builds --ids $$id --query 'builds[0].buildStatus' --output text); \
		if [ "$$s" = IN_PROGRESS ]; then aws codebuild stop-build --id $$id >/dev/null && echo "stopped $$id"; fi; \
	done

spike-results: aws-profile
	$(UV) python spike.py results

spike-review: aws-profile
	$(LOCAL_ENV) $(UV) python spike.py review --stage $(or $(STAGE),stage1) --cache data

## Remove everything the spike created; DRY_RUN=1 only lists, FORCE=1 skips the results check.
spike-teardown: aws-profile
	SPIKE_VECTOR_BUCKET=$(VECTOR_BUCKET) $(UV) python spike.py teardown --var-file spike.tfvars \
		$(if $(DRY_RUN),--dry-run) $(if $(FORCE),--force)

spike-inventory: aws-profile
	SPIKE_VECTOR_BUCKET=$(VECTOR_BUCKET) $(UV) python spike.py inventory
