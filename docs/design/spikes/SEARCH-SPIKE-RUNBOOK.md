# Search spike runbook

How to run [spike 1](SEARCH-SPIKE.md) with the tooling in
`spikes/search/`. Every command runs from that folder. Costs are USD in
ap-southeast-2, from the plan's section 4; the human's part is about an
hour across both stages.

Nothing here writes to the old JMAP test environment: the build's role can
only read its table and blob bucket, with explicit denies on every write.

## Prerequisites

- `uv`, `terraform` (1.9 or later), `zip` and the AWS CLI on the laptop.
- `AWS_PROFILE` set to the profile for the account that holds the old JMAP
  test environment (export it, or put `AWS_PROFILE = <name>` in
  `spikes/search/local.mk`, which is git-ignored).
- `infra/spike.tfvars`, copied from `infra/spike.tfvars.example`, with
  the account's usual monthly spend and the budget alert email. It is
  git-ignored.
- **Haiku 5.5 quota (a blocker, checked 2026-12-21).** The `au.` profile
  `au.anthropic.claude-haiku-5-5` is offered in ap-southeast-2 and routes
  to ap-southeast-2 and ap-southeast-4, at $0.11 per million input and
  $0.55 per million output tokens (Price List, regional rate). But the
  account's applied quota "Cross-region model inference tokens per minute
  for Anthropic Claude Haiku 5.5" is **0** (the AWS default is 10M). Ask
  for an increase in Service Quotas (quota code `L-47520EB7`; about
  500,000 is plenty), or choose another `au.` model (see "Model choice").
- Bedrock model invocation logging is off (checked 2026-12-21; the
  preflight re-checks it). If Anthropic models haven't been used in the
  account, Bedrock may ask for a one-off use-case form in the console.

## Model choice

The model is configuration, not code. Terraform's `llm_profile_id`,
`llm_model_id`, `llm_price_in` and `llm_price_out` set it, and only `au.`
profiles are accepted (Terraform validation, the runner's configuration
and the IAM condition all check). `au.` Anthropic profiles in the account
on 2026-12-21, with their applied quotas:

| Profile | Applied tokens a minute | Price in / out per million |
| --- | --- | --- |
| `au.anthropic.claude-haiku-5-5` | 0 (ask for an increase) | $0.11 / $0.55 |
| `au.anthropic.claude-haiku-4-5-20251001-v1:0` | 5,000,000 | $1.10 / $5.50 |
| `au.anthropic.claude-sonnet-4-6` | 6,000,000 | higher |

Haiku 4.5 works today with no quota request, but it makes the model's
share about ten times dearer (roughly $5 instead of $0.45 for stage 1),
which is over the $3 per stage cap in `searchspike/config.py`. Prefer the
Haiku 5.5 quota increase.

The effort setting is sent as `output_config.effort` (`LLM_EFFORT`,
default `low`). Whether Bedrock's InvokeModel accepts it for Haiku 5.5
is unverified: if the first model call fails on it, set `LLM_EFFORT` to
an empty string on the CodeBuild project and rerun.

## Commands in order

| # | Command | What it does | Cost | Safe to stop? |
| --- | --- | --- | --- | --- |
| 0 | `make test lint` | Offline checks | free | yes |
| 1 | `make spike-preflight` | Read only: identity, the `au.` profile, invocation logging off, the Haiku and Titan quotas. Exits non-zero on a blocker | free | yes |
| 2 | `make spike-plan` | `terraform init` and `plan`, saved to `infra/tfplan`. Read it: about 13 resources, all tagged `jmail:spike=search` | free | yes |
| 3 | `make spike-infra` | Applies the saved plan. Nothing runs yet; the idle cost is S3 storage only | cents | yes |
| 4 | `make spike-stage1` | Uploads the runner and starts the stage 1 build (about 7.5 hours unattended) | about $4 | yes: `make spike-stop`, then rerun step 4; it resumes |
| 5 | `make spike-status` | Build phase, progress (for example `embed-jmap 8,500`) and the last 20 log lines. `make spike-logs` follows the log | free | yes |
| 6 | `make spike-results` | Copies `results/` and the build logs to `data/results/` (git-ignored) | free | yes |
| 7 | Decide | Read `data/results/stage1/report.md`. Red: go to teardown. Green or amber: stage 2. Pending: it says what must be rerun | free | |
| 7a | `make spike-review` (optional) | Terminal prompts: query realism (about 10 minutes) and a judge spot-check (about 30 minutes); then rerun `make spike-run STEP=report STAGE=stage1` | free | yes |
| 8 | `make spike-stage2a VECTORS=synthetic` (or `real`) | Fetches Enron, adds about 100k messages and re-runs the evaluation (about 9 to 12 hours) | about $5.25 real; synthetic about $7 for both steps | yes, as step 4 |
| 9 | `make spike-results`, decide | The report's notes give the step A decision: stop, run step B, or decide now | free | |
| 10 | `make spike-stage2b VECTORS=...` (only if step A says so) | Adds the rest of Enron (about 535k vectors in all) | about $12 real | yes, as step 4 |
| 11 | `make spike-teardown DRY_RUN=1` | Lists what teardown would remove; changes nothing | free | yes |
| 12 | `make spike-teardown` | Removes everything in the plan's order (below), then runs the inventory | free | rerun it if it stops part way |
| 13 | `make spike-inventory` | Proves nothing is left; exits non-zero if anything is | free | yes |

A few days after teardown, check Cost Explorer for spike charges after
the teardown date.

### If the Enron download fails

CMU didn't answer automated fetches when this was planned. If the stage 2
build stops with "Enron download failed", download
`enron_mail_20150507.tgz` once (CMU in a browser, or the Academic
Torrents mirror), run
`make spike-upload-enron ENRON_TGZ=/path/to/file.tgz`, and rerun step 8.
The archive is streamed and parsed, never unpacked or executed.

### Running a single step

`make spike-run STEP=<step> STAGE=<stage>` starts a build for one step:
`extract-jmap`, `fetch-enron`, `parse`, `embed`, `create`, `load`,
`gen-queries`, `bench`, `judge`, `cold` or `report`.
`make spike-local STEP=... STAGE=...` runs it on the laptop against the
same S3 state, mirrored to `data/`. Every step skips work whose output
already exists, so a rerun is always safe.

## Guard rails while it runs

- `parse` estimates embedding and PUT cost and stops a stage over its cap
  ($8 for stage 1, $10 for step A, $15 for step B).
- Model calls stop at $3 a stage; every reply is saved, so a rerun
  doesn't pay twice.
- Embedding throttles itself to 280,000 tokens a minute (the Titan quota
  is 300,000).
- The build times out at 36 hours, and only one runs at a time.
- The budget alerts at the usual spend plus $10 and $20 (actual) and plus
  $30 (forecast). Budgets only alert: the caps above stop spend.
- M7 deletes only 100 fresh `set=deltest` records per stage, never the
  corpus or the needles.

## Teardown order

`make spike-teardown`:

1. Stops any running build.
2. Copies results and build logs to `data/results/`, and refuses to go
   on without a final report unless `FORCE=1`. The log group stays until
   this succeeds.
3. Deletes the vector indexes (timed, for M7) and checks none remain.
4. Deletes every object version and delete marker in the spike bucket,
   and aborts incomplete uploads.
5. Deletes the CodeBuild build records.
6. Runs `terraform destroy`: the project, role, both buckets, log group
   and budget.
7. Deletes local state and data: `infra/terraform.tfstate*`,
   `infra/.terraform/`, `infra/tfplan`, `dist/` and `data/` (personal
   mail, results, generated queries and grades).
8. Runs the inventory.

The inventory checks the tagging API (re-checking each hit with the
service's own API), then by name: the CodeBuild project and its builds,
IAM roles under `/jmail-spike/`, the spike bucket, vector buckets starting
`jmail-spike` and their indexes, the log group, the budget, Bedrock batch
jobs and SSM parameters (neither should exist), and local leftovers.

## Where results live

Everything that quotes personal mail (the corpus, generated queries,
model grades, highlight snippets, review answers) stays in the spike
bucket and `data/`, both removed at teardown, and never in git. Only
figures and the verdict go into SEARCH-SPIKE.md under "Results", with
example queries taken from Enron or written fresh.
