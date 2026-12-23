# Search spike: status and handover (2026-12-24)

Where the search spike stands, so work can carry on from another machine or
session without rebuilding data or paying for model work again. Read with
[SEARCH-SPIKE.md](SEARCH-SPIKE.md) (the plan and marks) and
[SEARCH-SPIKE-RUNBOOK.md](SEARCH-SPIKE-RUNBOOK.md) (how to run it).

## Start here (for a person or agent taking over)

1. Read this page, then "Working rules carried over" below. They are not
   optional: the repo is public, and the data is the owner's personal mail.
2. Set up the machine ("Moving to another machine" below), then run
   `make spike-status` from `spikes/search/`. Expect the last run, finished and
   SUCCEEDED, and nothing running.
3. The work to pick up is "Proposed next step". Its code is the `merge` step
   (`searchspike/rescore.py`); it has not been run on the real lists yet.
4. Ask the owner before anything that writes to AWS, starts a build, or calls
   Bedrock. Reading status and results metadata is fine.

Wider context: the spike tests the search part of the architecture in
[ARCHITECTURE-CANDIDATES.md](../ARCHITECTURE-CANDIDATES.md). Candidate B is the
lean there. Research notes are in [research/](../research/), and the concept is
in [CONCEPT.md](../CONCEPT.md).

## Where we are

Stage 1 (personal mail from the old JMAP test environment) has run twice on
`main` (latest at 1887a98). Both runs are **RED** on the same two marks: meaning
search. Every other mark passes except M3 rare word and M5 snippets.

| | Run 1: one vector per message | Run 2: chunked (`chunks1-slice-4000-2-fixed-subj`) |
|---|---|---|
| M4 hybrid success@10, all styles | 64.8% | 69.2% (77.6% counting equally good answers) |
| paraphrase (hybrid) | 40% | 46% (mark ≥ 70%) |
| meaning (hybrid) | 60% | 64% (mark ≥ 70%) |
| sender (hybrid) | 44% | 58% |
| M1 warm p50 / p95 | 0.19 s / 0.47 s | 0.16 s / 0.26 s |
| M1 cold p95 (5 probes, 35 min idle) | 1.08 s | 0.99 s, none over 3 s |

Run 2, success@10 by search mode (n: keyword 150, paraphrase 50, meaning 100,
sender 50, filters 150, codes 50):

| mode | keyword | paraphrase | meaning | sender | filters | codes |
|---|---|---|---|---|---|---|
| text only | 87 | 6 | 14 | 26 | 89 | 74 |
| vector only | 81 | **58** | **78** | **62** | 82 | 22 |
| S3 Vectors hybrid | 87 | 46 | 64 | 58 | 88 | 72 |
| own fusion (our merge) | 89 | 38 | 61 | 48 | 89 | 72 |

Counting answers the model judged equally good, vector only reaches 70% on
paraphrase and 86% on meaning; hybrid reaches 58% and 69%.

**The finding:** both halves work, but the merge loses the vector half's wins on
natural-language queries. Vector only passes the meaning marks. Text (or hybrid)
is needed for keywords and codes. S3 Vectors' hybrid merge, and our own simple
merge, both drop vector's gains.

Other run 2 results:

- Cold searches: S3 Vectors itself answered in 0.18–0.27 s after 35 minutes idle,
  about the same as warm. The slow part of a cold search (about 0.7 s) is the
  Bedrock embedding of the query.
- M2 filters: precision 100%, recall 97–100%. Pass.
- M3: phrase 97%; codes, email, stemming and non-English 100%; rare word 84% (fail).
- M5 snippets: 26 ms p95 against a 5 ms mark (fail). This is our snippet code, not
  S3 Vectors.
- M6: a 100-message thread is 207 vectors; a label change takes 3 gets and 1 put.
- M8: 1.15 chunks per message on average (p95 1, max 22); 2.15 vectors per message
  including subject vectors; a 500k-message first load would take about 18 h and
  cost about $7.43, mostly Bedrock embedding.
- Query generation: Haiku's queries passed the leakage guard at these rates:
  keyword 100%, paraphrase 34%, meaning 11%, sender 13%, filters 87%, codes 96%.
  The optional human review of misses has **not** been done.

## Proposed next step

Re-score the existing 550 queries with smarter merging. This needs no new
queries, no re-embedding, and probably no AWS calls at all.

**Why it can be offline:** M4 saved every query's top-10 message keys for each
of `text`, `vector` and `hybrid`, with the right answers, in
`queries/vectors=real/chunks1-slice-4000-2-fixed-subj/stage1/m4-runs.json` in the
spike bucket (`m4_known_item` in `searchspike/evaluate.py` writes it). Run 1's lists are
at `queries/vectors=real/stage1/m4-runs.json`, for comparison. A new
merge is a function of those lists. Note that the existing "own fusion"
(`own_fusion`) merges **text with hybrid**, not text with vector, which is why it
scored worst. The vector half was never merged in our own code.

Two things to try:

1. **Text + vector merge in our code.** Weighted reciprocal rank fusion of the
   `text` and `vector` lists. Sweep a few weights, including ones favouring
   vector.
2. **Route by query shape.** Keyword-like and code-like queries go to hybrid (or
   text); natural-language queries go to vector. The router must decide from the
   query text alone, never from the style label the test set gives each query.
   Report how often it routes as intended, as well as the end result.

Limits: each saved list has 10 results, so a merge can only reorder at most 20
candidates. That's enough for success@10. If a deeper merge is wanted, new
searches are needed: cheap (S3 Vectors queries plus Titan query embeddings,
cents), but they are AWS calls.

The `merge` step does this, reading saved work only: no search, embedding, model
call or build. It writes `merge.json` beside the stage's other results, and prints
aggregates only.

```bash
make spike-local STEP=merge LLM=haiku-4-5
```

Then `make spike-local STEP=report LLM=haiku-4-5` adds its section to the report.
Both write to the spike bucket, so ask the owner first. What it covers:

- **Merges:** the weight and RRF's k are both swept. On 10-long lists with the
  usual k = 60, a vector weight above 0.53 just returns vector's own ten.
- **Routers:** four simple rules on the query text (question form, one or two
  stopwords, six or more words). Codes, addresses and quoted phrases always count
  as lookups. It reports the share of each style each rule sends to vector.
- **Ceilings:** the most any merge of the saved lists could score, per style.
- **Held out:** the best of 26 candidates on the queries that picked it flatters
  itself, so it also reports what picking that way scores on queries not used.
- **"Equally good" figures:** from the judge step's saved replies. Where a merge
  puts a result on top that was never judged, it gives a range, not a new call.

**What the run 2 table already settles:** paraphrase can't reach 70% this way on
the verdict's figure. Text found 6% and vector 58%, so no merge of those two lists
can pass 64%, and routing every paraphrase query to vector gives 58%. Meaning can
pass (vector alone has 78%). Only the "equally good" figure puts paraphrase at the
mark (vector: 70%), and the plan doesn't count that figure in the verdict.

So expect a decision with the owner on paraphrase whatever the step shows: accept
the "equally good" figure for that style, search deeper before merging (new
searches), or improve the vector half itself. If they accept it and meaning
passes held out, move on to stage 2 (Enron).

## What exists, and how not to rebuild it

All in the AWS account that holds the old JMAP test environment, in
ap-southeast-2. Every resource is tagged `Name`, `Application=jmail-spike` and
`jmail:spike=search`.

- **Spike bucket** `jmail-spike-search-<account>`, about 560 MB. It holds:
  - checkpoints and lineage under `state/`;
  - parsed mail and embeddings;
  - generated queries, judgements and topics;
  - every model reply, cached under `llm-cache/`;
  - results under `results/vectors=real/<scheme>/stage1/`.
- **S3 Vectors bucket**, with two indexes:
  - `spike-chunks` (run 2);
  - `spike-main` (run 1, one vector per message). Not needed any more; it could be
    deleted to save storage.
- **CodeBuild project** `jmail-spike-search` (ARM small; concurrent build limit 1).
- **Step Functions state machine** `jmail-spike-search`, which drives builds.
- **AWS Budget** alarm on the account.
- **State bucket** `jmail-spike-tfstate-<account>`, made by
  `make spike-state-bucket` outside Terraform. It holds Terraform's state
  (`search/terraform.tfstate`) and a copy of `infra/spike.tfvars` and `local.mk`
  under `config/`. Teardown deletes it last.
- Standing cost is S3 and S3 Vectors storage only, a few cents a month.

**Rules that keep reruns free:**

- **Always pass `LLM=haiku-4-5`.** The Makefile defaults to `haiku-5-5`. All
  existing work was made with Haiku 4.5. Under another model it counts as stale,
  and the run stops or rebuilds.
- **Never pass `FRESH=1`** unless you mean to throw work away and pay for it again.
  Without it, stale artifacts make a step stop rather than rebuild.
- Keep the chunk settings at their defaults (`INDEX=spike-chunks`,
  `CHUNK_UNIT=slice`, `CHUNK_CHARS=4000`, `CHUNK_OVERLAP=2`, `CHUNK_ELIDE=fixed`,
  `SUBJECT_VECTOR=1`). Other settings need a new index and new embeddings.
- `make spike-stage1 LLM=haiku-4-5` replays from checkpoints. Every finished
  step, and every current result (M1 latencies and the cold probes included), is
  reused, not measured again: a replay is fast and changes nothing.
- No make flag measures again. `FRESH=1` only rebuilds results that are *stale*.
  For new latency evidence (after changing search code, say), delete the saved
  result first; `_bench` and `cold` in `searchspike/evaluate.py` name the keys. The
  cold probes then take about 3 hours of free idle.
- **Haiku 4.5 ledger for stage 1: $12.65 of a $16 cap** (in
  `state/vectors=real/llm-stage1.json`). The cap counts every run of the stage, and
  the run stops before passing it.
- Whole spike spend so far is about $16–17: Haiku $12.65, Titan embeddings about
  $0.56, CodeBuild about $2–3. The monthly budget is $90.

## Moving to another machine

Terraform's state, `infra/spike.tfvars` and `local.mk` are kept in the state
bucket, so nothing needs copying by hand (see "State and config in S3" in the
runbook). Never commit `spike.tfvars` or `local.mk`.

On the new machine:

- Install `uv`, Terraform 1.10 or later and the AWS CLI. Log in with AWS SSO for
  the account's profile. Sessions expire every few hours, and the builds keep
  running while you're logged out.
- In `spikes/search/`, run `make spike-config-pull AWS_PROFILE=<profile>`. The
  profile is needed on the command line this once, since `local.mk`, which
  normally sets it, isn't there yet.
- Run `make test`, then `make spike-status`. Terraform's state comes from the S3
  backend: the first target that needs Terraform connects `infra/` to it.
- After changing `spike.tfvars` or `local.mk`, run `make spike-config-push`.

The state was migrated into S3 on 2026-12-24, and `make spike-plan` against it
showed no changes. Don't run `make spike-state-migrate` again. Local
`infra/terraform.tfstate*` files on the original laptop are no longer used.

## Make commands

Run from `spikes/search/`. Commands marked *writes* need the owner's approval
first.

| Command | What it does |
|---|---|
| `make test`, `make lint` | Offline tests and checks. |
| `make spike-status` | The latest run: state, current build, progress per step, last log lines. Read-only. |
| `make spike-logs` | Follows the build log live. Read-only. |
| `make spike-inventory` | Lists everything the spike created, by tag. Read-only. |
| `make spike-stage1 LLM=haiku-4-5` | *Writes.* Starts a stage 1 run; finished work is reused. |
| `make spike-run STEP=<step> STAGE=stage1 LLM=haiku-4-5` | *Writes.* Runs one step in CodeBuild through the state machine. Uploads the current code first. |
| `make spike-local STEP=<step> LLM=haiku-4-5` | Runs one step on this machine against the same S3 data. Writes if the step does. |
| `make spike-local STEP=merge LLM=haiku-4-5` | *Writes* its result only. Re-scores M4's saved lists under other merges and routers. Free. |
| `make spike-stop` | *Writes.* Stops the running execution, then its build. Rerun the same command to resume. |
| `make spike-review` | The owner's own review of M4 misses. It shows personal mail: for the owner only, never an agent. |
| `make spike-plan`, then `make spike-infra` | *Writes.* Terraform changes: review the plan before applying. |
| `make spike-config-push` | *Writes.* After changing `spike.tfvars` or `local.mk`. |
| `make spike-teardown` (`DRY_RUN=1` to list) | *Writes.* Deletes everything, the state bucket last. |

To watch a long run, use `make spike-status` every hour or so. Check:

- the run is still RUNNING, or SUCCEEDED;
- the log shows no errors or throttling;
- the Haiku ledger (`state/vectors=real/llm-stage1.json` in the spike bucket)
  isn't climbing unexpectedly.

AWS SSO sessions expire after a few hours. Builds keep running, but status
commands fail until you log in again.

## Things learned the hard way

- CodeBuild kills builds at about 45 minutes whatever the timeout says. Builds stop
  8 minutes early and hand over through `SPIKE_NEXT`. The state machine loops up
  to 60 iterations, and two stalls fail the run.
- S3 Vectors metadata limits are measured as serialised JSON (40 KiB filterable,
  100 KiB total). The code keeps a 1 KiB margin.
- One vector per message was a mistake. jmap-service-email chunks deliberately.
  The spike now mirrors its text chain, and deviations are switchable and
  recorded. Before skipping something a sibling `jmap-service-*` repo does on
  purpose, find out why it does it.
- Leakage-guard rejections for meaning and sender queries are high. Generation
  makes 2 attempts and grows its pool up to 1,000 candidates.

## Working rules carried over

- This repo is public. Never commit:
  - personal mail, generated queries, model replies or per-query results (the
    aggregates above are fine);
  - AWS account IDs, profile or SSO names, or credentials.
- Personal mail stays in Australia: Bedrock `au.` inference profiles only.
- An agent never reads personal mail content into its conversation: no bodies,
  subjects, addresses, generated queries, model replies or per-query results.
  Aggregates only: counts, rates, latencies, costs. When downloading result
  files to compute aggregates, print numbers only, and delete the files
  afterwards. Mask 12-digit account IDs in anything shown.
- Get explicit approval before AWS writes, `terraform apply`, starting builds or
  Bedrock calls.
- Everything the spike creates is torn down at the end (`make spike-teardown`,
  then `make spike-inventory` to confirm), including the runner and the state
  machine.
- Changes go through a PR. Codex reviews each PR; reply to every comment and fix
  or explain it. Codex reacts 👀 while reviewing and 👍 when it has nothing
  more. If no review starts, comment `@codex review`. The repo owner merges.
- Write changes test-first, and run `make test lint` before pushing.
- Every AWS resource carries `Name` and `Application=jmail-spike` tags.
- Commits are signed through 1Password's SSH agent. A commit can hang waiting
  for approval: if it does, stop and ask the owner.

## Later

- Stage 2 (Enron, 2a and 2b), once the merge question is settled.
- Optional human review of M4 misses: the owner reads their own mail; tooling is
  `make spike-review`.
- Teardown.
