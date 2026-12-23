# Search spike: status and handover (2026-12-24)

Where the search spike stands, so work can carry on from another machine or
session without rebuilding data or paying for model work again. Read with
[SEARCH-SPIKE.md](SEARCH-SPIKE.md) (the plan and marks) and
[SEARCH-SPIKE-RUNBOOK.md](SEARCH-SPIKE-RUNBOOK.md) (how to run it).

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

Re-score the existing 550 queries with smarter merging. This needs no new query
generation and no re-embedding of mail:

1. **Route by query shape.** Keyword-like and code-like queries go to hybrid;
   natural-language queries go to vector only. Measure the router's own accuracy
   as well as the result.
2. **Weighted merge in our code.** For example, weighted reciprocal rank fusion
   favouring vector. Sweep a few weights.

Report strict success@10 first: it needs no model calls. The "equally good
answer" figures need Haiku to judge any (query, hit) pair not judged before.
Judgements are cached by key, so only new pairs cost anything. Keep that number
small, and remember the stage cap below.

If merging clears 70% on paraphrase and meaning, move on to stage 2 (Enron).
Otherwise decide whether the marks or the approach need to change.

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

On the original laptop, once `make spike-state-migrate` has copied the state
into S3, its local `infra/terraform.tfstate*` files are no longer used.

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
- Get explicit approval before AWS writes, `terraform apply`, starting builds or
  Bedrock calls.
- Everything the spike creates is torn down at the end (`make spike-teardown`,
  then `make spike-inventory` to confirm), including the runner and the state
  machine.
- Changes go through a PR. Codex reviews each PR; reply to every comment and fix
  or explain it. The repo owner merges.

## Later

- Stage 2 (Enron, 2a and 2b), once the merge question is settled.
- Optional human review of M4 misses: the owner reads their own mail; tooling is
  `make spike-review`.
- Teardown.
