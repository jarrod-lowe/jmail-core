# Search spike runbook

> **Historical: the spike was torn down on 2026-12-25.** Nothing below exists in
> AWS any more, so every command but `make test lint` needs a full rebuild first,
> and the owner's approval. The results are in
> [SEARCH-SPIKE-STATUS.md](SEARCH-SPIKE-STATUS.md), and what to build is in
> [SEARCH-DESIGN.md](../SEARCH-DESIGN.md).
>
> If you do rebuild, use `LLM=haiku-4-5`: Haiku 5.5, still the Makefile's
> default, isn't available to this account.

How to run [spike 1](SEARCH-SPIKE.md) with the tooling in
`spikes/search/`. Every command runs from that folder. Costs are USD in
ap-southeast-2, from the plan's section 4; the human's part is about an
hour across both stages.

Nothing here writes to the old JMAP test environment: the build's role can
only read its table and blob bucket, with explicit denies on every write.

## Prerequisites

- `uv`, `terraform` (1.10 or later), `zip` and the AWS CLI on the laptop.
- `AWS_PROFILE` set to the profile for the account that holds the old JMAP
  test environment (export it, or put `AWS_PROFILE = <name>` in
  `spikes/search/local.mk`, which is git-ignored).
- `infra/spike.tfvars`, copied from `infra/spike.tfvars.example`, with
  the account's usual monthly spend and the budget alert email. It is
  git-ignored.
- Terraform's state, `infra/spike.tfvars` and `local.mk` are kept in S3, so
  the spike can be run from any machine (see "State and config in S3").
- **A model with quota (checked 2026-12-21).** Haiku 5.5, the default,
  has an applied quota of **0** in the account: "Cross-region model
  inference tokens per minute for Anthropic Claude Haiku 5.5" (the AWS
  default is 10M). Either ask for an increase in Service Quotas (quota
  code `L-47520EB7`; about 500,000 is plenty), or run with
  `LLM=haiku-4-5`, which needs no quota request (see "Model choice").
- Bedrock model invocation logging is off (checked 2026-12-21; the
  preflight re-checks it). If Anthropic models haven't been used in the
  account, Bedrock may ask for a one-off use-case form in the console.

## Model choice

Each run chooses its model with `LLM=`: `haiku-5-5` (the default) or
`haiku-4-5`. Every target that does model work takes it:
`spike-preflight`, `spike-stage1`, `spike-stage2a`, `spike-stage2b`,
`spike-confirm`, `spike-run`, `spike-local` and `spike-review`. For
example:

    make spike-preflight LLM=haiku-4-5
    make spike-stage1 LLM=haiku-4-5

`make` checks the name first, so an unknown one stops before anything
is uploaded or started. The name is part of the run's input, and the
state machine passes it to every build of the run as an environment
override (`SPIKE_LLM`); the project itself holds no model.
The presets live in `searchspike/config.py`. Only `au.` profiles are
allowed by default: Terraform validation, the role's policy and the
runner's configuration all check.

| `LLM=` | Profile | Applied tokens a minute (2026-12-21) | Price in / out per million | Effort | Model cap a stage |
| --- | --- | --- | --- | --- | --- |
| `haiku-5-5` | `au.anthropic.claude-haiku-5-5` | 0 (ask for an increase) | $0.11 / $0.55 | low | $3 |
| `haiku-4-5` | `au.anthropic.claude-haiku-4-5-20251001-v1:0` | 5,000,000 (no request needed) | $1.10 / $5.50 | none | $16 |

Haiku 4.5 makes the model's share about ten times dearer: a fresh
stage 1 is about $13.05 instead of $4.95, and the chunked stage 1 rerun
about $4.40 instead of $3.45. From here, the rerun and a real step A are
about $12.65, and the whole real-vector route about $28.95. The plan's
section 4 has the figures.

The first stage 1 run used one vector per message. It was RED, and it is
superseded: rerun stage 1 (step 4) into the chunked index,
`spike-chunks`. The rerun reuses the parsed corpus, the queries and the
grades, and embeds and loads again (plan, section 1, "Vectors: chunked,
as the existing indexer does it"). The chunk settings (`CHUNK_UNIT`,
`CHUNK_CHARS`, `CHUNK_OVERLAP`, `CHUNK_ELIDE`, `SUBJECT_VECTOR`) are
Makefile variables; a run with others needs its own `INDEX=`.

Haiku 5.5 is sent `output_config.effort` (`LLM_EFFORT`, default `low`).
Whether Bedrock's InvokeModel accepts it for Haiku 5.5 is unverified:
if the first model call fails on it, either run that step on the laptop
with `LLM_EFFORT=` (empty) exported before `make spike-local`, or set
`LLM_EFFORT` to an empty value on the CodeBuild project in the console,
and rerun. Haiku 4.5 rejects the setting, so it never gets one,
and the runner refuses a non-empty `LLM_EFFORT` with it. Neither model is sent
thinking. `LLM_PRICE_IN` and `LLM_PRICE_OUT` still override a preset's
prices.

### Changing model part way, and stale work

Use one model per stage. Every generated query set and result (top-ups,
M1 to M9, the cold probes, topic results, the human review, the summary)
carries a provenance stamp: the model that made it, if it is model work,
and a hash of each file it read while it was made, in its own stage or an
earlier one. Nothing lists those inputs by hand: the store records every
read as the result is made, and the stamp holds exactly those. The only
reads left out are the corpus (parsed records, vectors and load markers),
the model's reply cache and spend ledger, progress, and stage 1's keyword
queries where M1, M2 and the cold probes use them only as search load;
each is named where it is read. Each stage also records the model doing
its model work. A result is used only if its stamp is there, its model is
the stage's, and every input is unchanged since. Otherwise it is stale:
it is never read, resumed or reported. Stale work includes another
model's work in the same stage, work with no stamp (including results
from before stamps were recorded), and work made from inputs that have
changed since, such as a later stage's M4 and topic results after stage
1's personal queries are regenerated.

Work another step builds up a piece at a time is not used until that step
has finished it: M4's runs until M4 is saved from them, and a known-item
set until its stage's near-miss top-ups are done. A step that would read
such work early (`judge` before `bench` has finished, say, or a stage 2
step before stage 1's top-ups) saves nothing and stops with "incomplete
work" (exit 3), naming the step to run first.

If `gen-queries`, `bench`, `judge` or the review would make or read stale
work, it stops before changing anything, with "stale work" (exit 3). The
message names each stale file, why it is stale, and the command that
rebuilds it. Then either:

- if it is another model's work, rerun with the model that started the
  stage (`LLM=<that one>`, which the message names), or
- rerun the whole stage that owns the stale work with `FRESH=1`, for
  example `make spike-stage1 LLM=haiku-4-5 FRESH=1` (`make spike-stage2a
  LLM=haiku-4-5 FRESH=1 VECTORS=<mode>`, `make spike-confirm STEP=a
  LLM=haiku-4-5 FRESH=1`). Each step then rebuilds the stale work it
  makes: generated queries and topics, top-ups, M4, M5 and topic results
  (with the ambiguity checks and adjusted success). Nothing is deleted
  first: stale work is overwritten as it is rebuilt, and until then it
  is simply never used. Embeddings and loads stay, and so do the
  model-free marks (M1 to M3, M6 to M9, cold probes) unless they are
  stale themselves. M4's runs, grades and cached model replies are stored
  under the query and model they belong to, so they are reused only for
  those. The spend already made still counts against
  the stage's cap. When nothing is stale, `FRESH=1` changes nothing, so
  leaving it on is harmless.

`FRESH=1` rebuilds only what the step itself makes. A step that would
read stale work made elsewhere still stops: `make spike-run STEP=judge
FRESH=1`, say, stops if the stage's queries are another model's, and
stage 2's steps stop if stage 1's queries have changed until stage 1's
`bench` has topped the new set up and the stage 2 step is rerun with
`FRESH=1`.

The report ignores stale results with a warning that names the rebuild
command. It uses a human review only if the review checked the model
that judged the stage's topic results, and every set it checked (the
known-item queries, the topic queries and the grade cache) is one those
topic results used, unchanged. That holds for stage 1's review at a
later stage only when the later stage was judged by the same model, in
real mode, on the same personal queries. Otherwise the review is ignored
with a warning, so it can't mark another model's or another grade set's
topic results indicative only: rerun `make spike-review STAGE=<stage>` to
review that stage. The human review is never rebuilt automatically.

A later stage may use a different model from an earlier one. It reuses
the earlier query sets as they were made, and regrades every pooled
topic result with its own model, since grades carry over only from the
same model. The report gives the model under the verdict, and says
"Stages used different models" when they differ.

## State and config in S3

Terraform keeps its state in the S3 bucket `jmail-spike-tfstate-<account>`,
under `search/terraform.tfstate`, with an S3 lock file beside it. The
bucket is versioned, encrypted (SSE-S3), private and tagged like every
other spike resource. `make spike-state-bucket` makes it with the AWS CLI,
outside Terraform, so that `terraform destroy` can't delete its own state.
It does nothing if the bucket already exists. Teardown deletes it last.

The same bucket holds a copy of the two git-ignored config files, under
`config/`: `infra/spike.tfvars` and `local.mk`.

- `make spike-config-push` uploads whichever of the two exist here. Run it
  after changing either; `make spike-plan` reminds you.
- `make spike-config-pull` downloads them. It keeps a local file that
  already exists unless you add `FORCE=1`.

Every `terraform init` the make targets run points at the bucket: the
backend's settings are in the Makefile (`TF_BACKEND`), and `infra/main.tf`
has an empty `backend "s3" {}`. `make lint` still runs offline, with
`init -backend=false`. Targets that read Terraform's outputs
(`spike-status`, `spike-local`, `spike-review`, `spike-teardown`) connect
first when `infra/.terraform/` isn't connected yet; `make spike-tf-init`
does it by hand.

### Moving local state into S3 (once)

A folder whose state is still in a local `infra/terraform.tfstate` must be
migrated before anything else runs Terraform. Until then, those targets
stop with "run make spike-state-migrate".

    make spike-state-migrate
    make spike-config-push

`spike-state-migrate` makes the bucket if it isn't there, then copies the
local state into S3 (`terraform init -migrate-state`). It refuses if S3
already holds state, so it never overwrites it. Afterwards the local
`infra/terraform.tfstate*` files can stay where they are: Terraform no
longer reads them, and teardown deletes them. If S3 already has the state
and a folder still has an old local copy that isn't connected (say after
deleting `infra/.terraform/`), delete or move the local
`infra/terraform.tfstate*` files, then run any target again.

### On a new machine

1. Install `uv`, Terraform 1.10 or later and the AWS CLI, and log in with AWS
   SSO for the account's profile.
2. Clone the repo and go to `spikes/search/`.
3. `make spike-config-pull AWS_PROFILE=<profile>`. The profile is needed on
   the command line this once, since `local.mk`, which normally sets it,
   isn't there yet.
4. `make test`, then `make spike-status`. The first target that needs
   Terraform connects `infra/` to the state in S3.

## Commands in order

| # | Command | What it does | Cost | Safe to stop? |
| --- | --- | --- | --- | --- |
| 0 | `make test lint` | Offline checks | free | yes |
| 1 | `make spike-preflight LLM=<model>` | Read only: identity, the chosen model's `au.` profile and quota, invocation logging off, the Titan quota. Exits non-zero on a blocker; a Haiku 5.5 quota of 0 suggests `LLM=haiku-4-5` | free | yes |
| 1a | `make spike-state-bucket` | Makes the state bucket, if it isn't there (first setup only) | free | yes |
| 2 | `make spike-plan` | `terraform init` (state in S3) and `plan`, saved to `infra/tfplan`. Read it: about 16 resources; every taggable one carries `Name`, `Application=jmail-spike` and `jmail:spike=search` (teardown keys on the last) | free | yes |
| 3 | `make spike-infra` | Applies the saved plan. Nothing runs yet; the idle cost is S3 storage only | cents | yes |
| 4 | `make spike-stage1 LLM=<model>` | Uploads the runner and starts a stage 1 run: a Step Functions execution that runs builds of up to 45 minutes one after another (about 8 hours unattended; see [How a run works](#how-a-run-works)). Prints the execution's ARN | about $4.95 (Haiku 5.5) or $13.05 (Haiku 4.5) from scratch; the chunked rerun about $3.45 or $4.40 | yes: `make spike-stop`, then rerun step 4 with the same `LLM`; it resumes |
| 5 | `make spike-status` | The latest run (status, step, stage, model), the state it is in, its current build and that build's iteration, then progress (for example `embed-jmap 8,500`) and the last 20 log lines. `make spike-logs` follows the log | free | yes |
| 6 | `make spike-results` | Copies `results/` and the build logs to `data/results/` (git-ignored) | free | yes |
| 7 | Decide | Read `data/results/vectors=real/<scheme>/stage1/report.md` (`<scheme>` names the chunk settings, `chunks1-slice-4000-2-fixed-subj` by default). Red: go to teardown. Green or amber: stage 2 | free | |
| 7a | `make spike-review LLM=<model>` (optional) | Terminal prompts: query realism (about 10 minutes) and a judge spot-check (about 30 minutes); then rerun `make spike-run STEP=report STAGE=stage1` | free | yes |
| 8 | `make spike-stage2a VECTORS=synthetic LLM=<model>` (or `real`) | Fetches and verifies Enron, adds about 100k messages and re-runs the evaluation (about 9 to 12 hours) | about $6 real; synthetic about $7.75 for both steps (Haiku 5.5). With Haiku 4.5, about $8.25 real; synthetic about $10.90 for both | yes, as step 4 |
| 9 | `make spike-results`, decide | Read `data/results/vectors=<mode>/<scheme>/stage2a/report.md`. Its notes give the step A decision: `stop` (green), `run-step-b`, `decide-now`, or `confirm-real` | free | |
| 9a | `make spike-confirm STEP=a LLM=<model>` (only if the verdict is pending, `confirm-real`) | Embeds step A's corpus for real into a fresh `spike-chunks-confirm-a` index and re-runs the benchmarks there (about 3 hours of embedding, plus benchmarks and cold probes); its report (`vectors=real/<scheme>/confirm-a/`) replaces the pending verdict | about $3.50 to $5 (about $1 more with Haiku 4.5) | yes, as step 4 |
| 9b | `make spike-run STEP=filtered STAGE=stage2a VECTORS=real LLM=<model>` (optional) | Tests broad filters split into date windows, apart from the verdict (SEARCH-SPIKE.md, "Filtered search in date windows"). Then `STEP=filtered-rerank`, `spike-local` only, reranks its lists in Oregon. The ordered commands are in [SEARCH-SPIKE-STATUS.md](SEARCH-SPIKE-STATUS.md#how-it-was-run) | about $0.10, then about $0.80 | yes, as step 4 |
| 10 | `make spike-stage2b VECTORS=... LLM=<model>` (only if step A says `run-step-b`) | Adds the rest of Enron (about 535k vectors in all) | about $15.40 real ($16.30 with Haiku 4.5) | yes, as step 4 |
| 10a | `make spike-confirm STEP=b LLM=<model>` (only if step B's verdict is pending) | As 9a, for all of Enron, into `spike-chunks-confirm-b` (about 26 hours); if step A's real-mode Enron queries don't exist yet (no 9a or real step A), it generates them first | about $17.50 (about $18.50 with Haiku 4.5) | yes, as step 4 |
| 11 | `make spike-teardown DRY_RUN=1` | Lists what teardown would remove; changes nothing | free | yes |
| 12 | `make spike-teardown` | Removes everything in the plan's order (below), then runs the inventory | free | rerun it if it stops part way |
| 13 | `make spike-inventory` | Proves nothing is left; exits non-zero if anything is | free | yes |

A few days after teardown, check Cost Explorer for spike charges after
the teardown date.

### Enron source

`fetch-enron` downloads `enron_mail_20150507.tar.gz` from one source, a
third-party Hugging Face copy of CMU's archive (CMU's own site timed out
on 2026-12-21), into its own empty folder. It checks the size
(443,254,787 bytes) and SHA-256 (in `searchspike/enron.py`) before use,
and again before each parse, and stops with "Enron archive ..." on a
mismatch: don't work around that, ask. The archive is streamed and
parsed, never extracted or executed, and tar members with absolute or
`..` paths are skipped.

### Running a single step

`make spike-run STEP=<step> STAGE=<stage> LLM=<model>` starts a run of one step:
`extract-jmap`, `fetch-enron`, `parse`, `embed`, `create`, `load`,
`gen-queries`, `bench`, `judge`, `cold`, `m9`, `merge`, `deep`, `judge-top`,
`grade-top`, `filtered` or `report`, with `STAGE`
one of `stage1`, `stage2a`, `stage2b`, `confirm-a` or `confirm-b` (the
confirmations need `VECTORS=real`). Step B's benchmarks include M9 (the
field backfill, informational); if stage 2 stops at step A, run it as a
short extra run, `make spike-run STEP=m9 STAGE=stage2a`, then rerun
`report`.
`merge` is optional and in no stage's chain: it re-scores M4's saved lists
under other merges and routers, free, and `report` then shows it. `deep` is
also optional: it searches the same queries for 100 results a list (cents), four
queries at a time. At stage 2, start it only once `cold` has finished: its
searches would spoil the idle time that `cold` measures.
`judge-top`, optional too, has the model judge every result in the top 10s that
missed; run `make spike-local STEP=judge-top-price` first for its cost.
`rerank`, optional and `spike-local` only, reranks the `deep` lists in Oregon: it
sends personal mail offshore, so it needs the owner's agreement and
`ALLOW_OFFSHORE=1`; run `STEP=rerank-price` first. It never sends a lookup (a code,
an address or a quoted phrase).
`filtered-rerank` sends personal mail offshore under the same agreement, and is
also `spike-local` only. `filtered` and `filtered-rerank` run at stage 2 only,
with real vectors; `STEP=filtered-price` prices both.
`m3` remakes M3 alone if its result is missing or stale (one from the original
rare-word sampler is), with no model call and no `FRESH=1`: run
`make spike-local STEP=m3 STAGE=stage1`, then `report`. The stage's own chain makes
M3 in `bench`.
`grade-top`, optional, grades the top 10s that missed against the whole query,
and M4's marks then use it; run `STEP=grade-top-price` first, and after `rerank`.
If both cover the chosen setup in every style, the verdict judges that setup.
At stage 2, `deep`, `rerank` and `grade-top` cover the Enron known-item queries
too, and the Enron mark follows the same rule. The commands for stage 2a are in
[SEARCH-SPIKE-STATUS.md](SEARCH-SPIKE-STATUS.md#stage-2a-the-commands-in-order).
`make spike-local STEP=... STAGE=...` runs it on the laptop against the
same S3 state, mirrored to `data/`. Every step skips work whose output
already exists, so a rerun is always safe. Everything that depends on
the vectors is stored under `vectors=real` or `vectors=synthetic`, so a
run in one mode never skips on the other mode's output.

## Guard rails while it runs

- `parse` estimates embedding and PUT cost and stops a stage over its cap
  ($8 for stage 1, $10 for step A and its confirmation, $15 for step B
  and its confirmation).
- Model calls stop at $3 a stage with Haiku 5.5, or $16 with Haiku 4.5;
  every reply is saved, so a rerun doesn't pay twice. The stage's ledger
  counts every model's spend against the cap, split by model. With the
  owner's agreement, `LLM_CAP_USD=` (at most 30) replaces the cap for one
  `spike-local` run.
- `rerank` stops at $1 a stage, over all its runs. `RERANK_CAP_USD=` (at most
  3) replaces that for one `spike-local` run, with the owner's agreement. It
  refuses before sending anything if the estimate would pass the cap.
  `filtered-rerank` shares that cap and ledger.
- `gen-queries` tries at most 1,000 targets a known-item style and saves
  after every target. A style still short then is reported as not
  measured. The report's target selection table gives each style's
  acceptance rate.
- Embedding throttles itself to 280,000 tokens a minute (the Titan quota
  is 300,000).
- Each build works to a deadline 8 minutes before its limit (45 minutes
  in this account), then the state machine starts the next. A run stops
  at 60 builds, when a whole build makes no progress (it saved no
  checkpoint, and no wait it was on advanced; the progress report doesn't
  count), or after 2 builds in a row that timed out. A wait for an index
  or M9's backfill may span builds up to its limit, 6 hours for an index.
  Only one build runs at a time. See [How a run works](#how-a-run-works).
- The budget alerts at the usual spend plus $10, $20 and $30 (actual)
  and plus $40 (forecast). It was plus $30 for Haiku 5.5 only; the full
  real-vector route with Haiku 4.5 is about $33.35. Budgets only alert:
  the caps above stop spend.
- M7 deletes only 100 fresh `set=deltest` records per stage, and M6
  relabels only fresh `set=labeltest` threads (1, 10 and 100 messages),
  deleted afterwards. Neither touches the corpus or the needles.

## How a run works

Every build in this account is cut at 45 minutes (`BUILD_TIMED_OUT`),
even though the project's timeout and the quota are 2,160 minutes and
`--timeout-in-minutes-override` is set; the cause is unknown. So a run is
a Step Functions execution of the state machine `jmail-spike-search`
(`infra/orchestrator.asl.json`). It starts one build after another until
the step is done, and only it can start builds: the build's role can't.

- **Starting.** `make spike-stage1` (and the other run targets) uploads
  the runner and starts an execution named for the stage and the time in
  UTC, for example `stage1-20261223T101500Z` or `stage1-judge-...` for a
  single step. Its input is the step, stage, vectors, model and `FRESH`.
  It prints the execution's ARN. Each build gets those as environment
  overrides, with the execution's name (`SPIKE_CHAIN_ID`) and its
  iteration (`SPIKE_ITERATION`).
- **Deadline.** Each build stops work 8 minutes before its limit, timed
  from `CODEBUILD_START_TIME` (install, re-checking finished steps and
  the final checkpoint fit in that). `SPIKE_DEADLINE_MARGIN_MIN` changes
  the margin; `SPIKE_BUILD_LIMIT_MIN` (45) the limit.
- **Stopping cleanly.** Every long loop checks the deadline between units
  of work: DynamoDB pages, fetch and parse units, Enron shards, embed and
  load chunks, index waits, each search and each new model call, each
  bench measurement (M1 to M9), each M4 query, each judged topic and the
  steps of building M3's cases. Work part done is saved (M4's runs, each
  topic's grades, every model reply, M3's cases once built) or, for a
  measurement saved whole, redone in the next build. The next build skips
  finished work without replaying it: parse saves its place in the Enron
  archive after each shard and passes over the parsed messages unread
  (`state/parse-<set>.json`), and embed and load record the shards they
  have finished (`state/shards-done/`) and check the rest against one
  listing.
- **What comes next.** A build ends by exporting `SPIKE_NEXT`, and logs
  `chain: next: <value>`:
  - `done`: the step finished. The run succeeds.
  - `continue`: the deadline came, with progress saved. The next build
    starts.
  - `wait:<seconds>`: a cold probe needs the index idle for that much
    longer. The run waits (state `Idle`), then starts the next build.
  - `stalled`: no progress in a whole build, a wait past its limit, or a
    unit of work longer than a build. The run fails, naming the build.
- **Timeouts.** A build killed at its limit before it says anything (a
  loop with no deadline check in it) is just another iteration: every
  checkpoint is a single atomic write, so it loses only the unit in hand.
  The state machine can't see whether it made progress, so 2 such builds
  in a row stop the run. A build that ended without a result counts the
  same way.
- **Failures.** A build that fails for any other reason (an error,
  "stale work", a stopped build) stops the run, with the build's ID in
  the cause.
- **Cold probes** need 35 minutes with no query on the index before each
  one. The idle is timed from the index's last activity: when the cold
  step first began, then when each probe's query returned, so a slow cold
  query doesn't shorten the next idle. A build that would wait more than a
  minute ends at once and reports `wait:<seconds>`; the state machine
  waits, and the next build probes as soon as it gets to `cold`. Nothing
  queries the index in between: the earlier steps are finished, and
  rerunning them only reads the spike bucket and the index's status.
  Each probe records the idle it had (`idle_s`), always at least 35
  minutes. Expect one build a probe, a few minutes each.
- **`FRESH=1`** is part of the run's input, so every build of the run
  gets it. A rebuild cut by the deadline leaves the stale work in place
  until its replacement is saved, so the next build needs the same leave
  to carry on rebuilding it. Work a build already rebuilt is current
  under its lineage stamp, so it is never made again.
- **Caps.** A run stops at 60 builds (about 37 hours of build time).
  Each build spends a minute or two installing and re-checking finished
  steps. Waits cost nothing.

**Reading status.** `make spike-status` prints the latest run (its name,
status, step, stage, model and `FRESH`), the state it is in (`Build`, or
`Idle` while waiting out a cold probe's idle), and its latest build with
that build's iteration, status and phase. For a run that ended, it gives
the error and cause instead of the state. Then the progress file and the
last log lines. The Step Functions console shows the same execution,
with every build in its history.

**Stopping.** `make spike-stop` stops the running execution first, so no
build starts after it, then the running build. A build stopped part way
loses only the unit in hand. To resume, run the same make command again:
it starts a new run, and every step skips finished work.

**If a run stops with an error**, `make spike-status` gives its cause.
Read the named build's log (`make spike-logs`, or `data/results/` after
`make spike-results`): its last `== <step>` line names the step. Fix the
cause, then start the same make command again. It resumes.

## Teardown order

`make spike-teardown`:

1. Stops any running execution, so no build starts, then any running or
   queued build (looking twice).
2. Copies results and build logs to `data/results/`, and refuses to go
   on without a final report unless `FORCE=1`. The log group stays until
   this succeeds.
3. Deletes every vector index: `spike-chunks`, any
   `spike-chunks-confirm-a` or `-b`, and the first run's `spike-main`
   (timed, for M7), and checks none remain.
4. Deletes every object version and delete marker in the spike bucket
   (wait records under `state/chain/` included), and aborts incomplete
   uploads.
5. Deletes the CodeBuild build records.
6. Runs `terraform destroy`: the state machine, the project, both roles,
   both buckets, log group and budget.
7. Deletes local state and data: `infra/terraform.tfstate*`,
   `infra/.terraform/`, `infra/tfplan`, `dist/` and `data/` (personal
   mail, results, generated queries and grades).
8. Deletes the state bucket `jmail-spike-tfstate-<account>`: every object
   version and delete marker (Terraform's state, its lock, and the stored
   `spike.tfvars` and `local.mk`), then the bucket. It goes last, so if
   any step before it fails, the state is still in S3 for a rerun.
9. Runs the inventory.

The inventory checks the tagging API for `jmail:spike=search` (re-checking each hit with the
service's own API), then by name: the state machine and any run still
going, the CodeBuild project, any build still running or queued, and its
build records,
IAM roles under `/jmail-spike/`, the spike bucket, vector buckets starting
`jmail-spike` and every index in them (including the confirmation
indexes), the log group, the budget, Bedrock batch
jobs and SSM parameters (neither should exist), local leftovers, and the
state bucket.

## Reading a report

Each report has a verdict, then a table of every pass mark: its mark,
value, whether it was met, and the vector mode, index and stage it was
measured in. Only real-mode measurements set quality verdicts.

- **Green:** every mark met. **Red:** any red mark (the reasons list
  them). **Amber:** anything else, including a mark that wasn't
  measured; each amber reason has a follow-up.
- A mark that wasn't measured is never dropped: it shows as "not
  measured", is listed under "WARNING: marks not measured" at the top of
  the report, and is printed as a `WARNING:` line in the build log, with
  any missing inputs (for example step A's Enron query sets) named.
- **Pending** (synthetic steps only): synthetic vectors would make a
  ranking mark worse than stage 1, or vector or hybrid latency is within
  20% of a threshold. Run `make spike-confirm STEP=a|b` (steps 9a, 10a)
  and decide on that report.
- Known-item success is shown strict (the target only) beside
  cluster-accepted (near-duplicates that match every identifier and
  filter in the query); the verdict uses cluster-accepted.
- M8's verdict is S3 Vectors loading only (500k messages: green at most
  4 hours and $5, amber to 24 hours or $15; the marks are
  `LOADING_MARKS` in `searchspike/config.py`). Embedding time and cost
  appear as an import-planning figure, not a verdict input.

## Where results live

Reports and figures are under `results/vectors=<mode>/<scheme>/<stage>/` in the
spike bucket, and `data/results/` on the laptop after
`make spike-results`.

Everything that quotes personal mail (the corpus, generated queries,
model grades, highlight snippets, review answers) stays in the spike
bucket and `data/`, both removed at teardown, and never in git. Only
figures and the verdict go into SEARCH-SPIKE.md under "Results", with
example queries taken from Enron or written fresh.
