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
3. "Merging and routing: results" below is the latest finding. It needs a decision
   from the owner before stage 2.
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

## Merging and routing: results (2026-12-24)

The `merge` step (`searchspike/rescore.py`) re-scored run 2's 550 saved queries under
30 other ways of combining text and vector search, with no new searches or model
calls. The figures were computed read-only; the step has not saved its result to the
spike bucket, so the report there doesn't show them yet.

Success@10, as the verdict counts it (%):

| | keyword | codes | filters | sender | paraphrase | meaning | mean |
|---|---|---|---|---|---|---|---|
| mark | 90 | 85 | 90 | 85 | 70 | 70 | 80 |
| S3 Vectors hybrid (now) | 87.3 | 72 | 88.0 | 58 | 46 | 64 | 69.2 |
| merge, k = 1, vector weight 0.7 | 88.0 | 66 | 87.3 | 58 | 58 | 77 | 72.4 |
| **split** (codes to hybrid, others to that merge) | 88.0 | 70 | 88.0 | 58 | 58 | 77 | **73.2** |
| best router (any stopword: vector, else hybrid) | 87.3 | 72 | 88.0 | 60 | 52 | 74 | 72.2 |
| held out (picking the best on other queries) | 87.1 | 69.3 | 87.3 | 56.9 | 55.8 | 76.4 | 72.1 |
| ceiling: any saved list found it | 90.7 | 76 | 92.7 | 68 | 58 | 79 | |

Counting answers the model judged equally good, split scores 96.7 keyword, 80 codes,
97.3 filters, 60 to 64 sender, 70 paraphrase and 86 meaning.

- **Merging fixes meaning.** Split beats hybrid by 13 points there (95% interval 6 to
  20) and by 12 on paraphrase (4 to 22), and costs codes 2 (0 to 6). Meaning passes
  its mark held out too.
- **Merging can't fix paraphrase, codes or sender.** The right message is in none of
  the three saved top 10s often enough: their ceilings are 58, 76 and 68, all under
  the marks. Merging already gets paraphrase to its ceiling. What is left is finding
  the message at all, or queries too vague to have one right answer.
- **The usual k = 60 was the trap.** On 10-long lists its weights only switch between
  the two lists; k = 1 mixes them.
- Split was added after seeing the merges and routers on these queries, so its own row
  is the most flattering. The held-out row is the fairer guide.

Stage 1 stays **RED** on paraphrase under the plan's rules. The owner's options:

1. Accept the "equally good" figure for paraphrase, whose queries are vague by
   design. It is then exactly at its mark (70), with nothing to spare.
2. Search deeper (top 50 from each half, say) and merge. This needs new searches
   (cents), and shows whether the right messages sit just below the top 10.
3. Improve the vector half (another embedding model, or other chunking): re-embedding.

Option 2 is the cheapest way to learn which of the others is needed, and the owner
chose it. The `deep` step (`searchspike/deepen.py`) is built and has not run yet:

```bash
make spike-local STEP=deep LLM=haiku-4-5
```

It searches the 550 queries again for 100 results from each of text, vector and hybrid
(1,650 S3 Vectors searches and 550 short Titan embeddings: cents, and no Claude call),
so ask the owner first. It then reports how deep the right answers sit, what merging
the first 10, 20, 50 or 100 of each list scores, and how many top 10s still match the
ones M4 saved. Lists are saved as they come (`deep-runs.json`, beside `m4-runs.json`),
so a stopped run resumes and a rerun only re-scores.

How to read it: if paraphrase's "text or vector, first 100" is well over 70%, the right
messages are there and ranking is the problem (tune the merge, or add a reranker). If
it is near 58%, vector search doesn't find them at all, and only option 1 or 3 is left.

To save the result and add it to the report (both write to the spike bucket, so ask
the owner first):

```bash
make spike-local STEP=merge LLM=haiku-4-5
```

```bash
make spike-local STEP=report LLM=haiku-4-5
```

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

In a Claude Code cloud session, the environment installs the AWS CLI and Terraform.
Unset the placeholder `AWS_ACCESS_KEY_ID` and `AWS_SECRET_ACCESS_KEY` first: they
override any profile. Put the SSO settings in `~/.aws/config`, run `aws sso login
--no-browser --use-device-code`, and give the owner the link and code to approve.
Use the read-only role unless the owner has approved a write.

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
| `make spike-local STEP=deep LLM=haiku-4-5` | *Writes*, and calls Titan. Searches M4's queries again for 100 results a list. Cents. |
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
- Prefer Australia for personal mail (`au.` profiles or in-Region models). Going
  outside is fine when there's a real need: say why, and ask the owner first.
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
