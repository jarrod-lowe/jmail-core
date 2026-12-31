# Architecture candidates

> **Settled (2026-12-26): the owner chose B**, split by repository. Its detailed design is in
> [architecture/](architecture/README.md), which wins where the two differ
> ([what changed](architecture/README.md#what-changed-from-candidate-b)) and answers most of
> [Open for detailed design](#open-for-detailed-design). This page is kept as the comparison.
>
> **Also settled that day, and replacing what is said below:** imported history is summarised up
> front, but importing waits for a later version. AI spending gets an alarm only, with no token ledger
> and no block on Bedrock (element 8). Reranking in Oregon applies to every account. Sync compares
> fingerprints and has no change number (element 11), and each repo has one DynamoDB table, with no
> separate directory table (element 17)
> ([why](architecture/DATA-MODEL.md#why-not-one-version-number-for-each-account)).
>
> **Settled on 2026-12-31:** no purge bypasses Object Lock (element 4). [A locked file goes
> later](architecture/DATA-MODEL.md#a-locked-file-goes-later).

Four general AWS architectures for jmail-core, written at the stage before a
detailed design. They answer the task at the end of
[CONCEPT.md](CONCEPT.md). Every candidate meets the concept. They differ in
where the logic lives, which database holds the metadata, and how clients
talk to the system. Prices are Sydney (ap-southeast-2) list prices, and the
research behind them was done on 2026-12-21. The search parts were updated on
2026-12-25, after the search spike; the full search design is in
[SEARCH-DESIGN.md](SEARCH-DESIGN.md). What is left to settle is in
[Open for detailed design](#open-for-detailed-design).

## The reviewer leans to B, and the choice is yours

| | Candidate | In one line |
| --- | --- | --- |
| A | Managed integrations | AppSync GraphQL resolvers read and write DynamoDB directly. Lambda only parses, threads and signs. |
| B | Own HTTP protocol | A versioned `/v1` JSON API on one coarse Go Lambda behind CloudFront and an HTTP API. DynamoDB. AppSync Events for push. |
| C | Relational core | B's shape with Aurora DSQL in place of DynamoDB. |
| D | Event-sourced | A per-account append-only log in DynamoDB. Every view is built from it. AppSync for reads, one command Lambda. |

**The reviewer's lean** (a recommendation, not a decision):

- **Take B forward.** It is strongest on what is hardest to change later:
  test-first development, protocol control and versions for late mobile
  apps, HTTP caching, correct delta sync, low vendor coupling, and the
  freedom to swap search engines in code. Its one real cost is a cold start
  on user calls. Spike 2 would measure it, but is postponed, so choosing B now
  means accepting that risk unmeasured. The recommendation is to measure it
  first when building B ([the owner decides](#open-for-detailed-design)).
- **Keep C as the store alternative behind the same protocol.** C shares
  B's whole shape, so the question becomes "DynamoDB or DSQL behind B's
  protocol". DSQL is better at move, merge and split, people merges, ad hoc
  queries and sync. It costs about $3–6 a month more (almost all of it
  storage), adds a database connect to the cold path, and is very young.
  Revisit it if DynamoDB shows a problem that DSQL would solve.
- **Borrow D's ideas, not its core:** a per-commit change item listing the
  affected IDs (a thin event log), `correlationId` and `causationId` on
  commits, replay-style rebuilds of the search index, and the option of
  crypto-shredding content fields later.
- **Hold an A+B hybrid as the fallback.** If B's cold-start spike fails,
  serve reads and push from AppSync resolvers (as A does) and keep commands,
  search and sync in one Go Lambda resolver.

**Decided (2026-12-21):**

1. **A 7-day "gone for good" horizon** is accepted (see
   [Hard delete](#hard-delete-means-unreadable-everywhere-within-7-days)).
   Data held by ses-mail, including its bucket, is out of scope for now.
2. **Imported history is summarised up front** for now, which needs no extra
   code. A lazy summariser, run when a thread is first opened, can be added
   later. **Still needs the owner's reconfirmation:** this was decided at Haiku
   5.5's price, about $100 an account, and this account can't use Haiku 5.5.
   Price is no longer the obstacle: on Nemotron Nano, chosen since (5 below),
   it is about $37 ([the costs](#summaries-now-dominate-the-cost)).
3. **S3 Vectors is the search engine** (decided 2026-12-25), after the
   [search spike](spikes/SEARCH-SPIKE-STATUS.md). **The spike's verdict was
   red**, and its rule was to fall back to per-account index files (E) for
   text and filters. The owner made an exception: a vector query with a
   filter misses results once a few hundred vectors match, but filtered
   text search was complete, so E would have replaced the part that works.
   Splitting the query into date windows fixed it in a test whose marks
   were set beforehand. [SEARCH-DESIGN.md](SEARCH-DESIGN.md) has the design.
   E is not built, and it is no longer the standing fallback.
4. **A's signed-cookie window** (about 15 minutes in which a deleted file
   can still be fetched) is acceptable as stated.
5. **Nemotron Nano 3 30B writes the thread summaries** (decided 2026-12-26), in
   Sydney, with Nova Lite as the backup at the same price. The owner chose it
   after a blind look at five of their own threads. The model is a setting.
   Their open concern is that its summaries may be too long. See
   [the decision](spikes/SUMMARY-SPIKE.md#the-decision-2026-12-26).

**Settled since (2026-12-26): B goes into detailed design.** As first written: which
candidate goes into detailed design is still open. That is the owner's choice, and [no spike has to run before it](#spikes-and-checks-for-the-build). The
search spike's result doesn't change the lean, but it does shift the balance:
see [What the search result means for each
candidate](#what-the-search-result-means-for-each-candidate).

## Cost does not separate the candidates; risk and testability do

Ratings: ✅ good, ⚠️ acceptable with caveats, ❌ weak. "(fixed)" means the
rating assumes the correction described in that candidate's section.

Abbreviations: PITR is point-in-time recovery (restorable backups);
GSI is a DynamoDB global secondary index; WCU is DynamoDB write capacity
units; OCC is optimistic concurrency control; DPU is DSQL's billed compute
unit; RLS is Postgres row-level security; ASL is the Step Functions
workflow language; GIR is S3 Glacier Instant Retrieval; STS is the AWS
Security Token Service.

| Criterion | A: AppSync-first | B: own HTTP protocol | C: DSQL relational | D: event-sourced |
| --- | --- | --- | --- | --- |
| Idle cost | ✅ ~$15, storage only | ✅ ~$15, storage only | ⚠️ ~$21 (DSQL storage 3x) | ✅ ~$15 (+$1 KMS) |
| Normal month, 10 accounts, excl. AI | ✅ ~$24–28 | ✅ ~$21–25 | ✅ ~$24–30, mostly storage | ✅ ~$22–26 |
| Gmail import per account, excl. summaries | ✅ ~$25–40 | ✅ same as A | ✅ ~$26–42 | ✅ same as A |
| Lambdas; on the request path? | ✅ 4 (+import, export); only cookies and presign, and probably search | ⚠️ 5; every request | ⚠️ 6; every request plus a DB connect | ✅ 3 (+export later); commands and search only |
| Startup / open thread, incl. cold | ✅ 150–300 ms, no cold start on reads | ⚠️ 150–300 ms warm, +150–300 ms cold, parallel colds | ⚠️ 0.6–1.2 s cold (unverified) | ✅ 150–400 ms, no Lambda on reads |
| Search and highlighting (analysis, not measured) | ⚠️ weakest: dozens to hundreds of queries for a broad filter, our own merge and a rerank probably need a search Lambda | ⚠️ ordinary Go code; needs a projection of vector counts by date, and probably by address | ⚠️ as B, but SQL gives the counts, and the best exact filters | ⚠️ in its command Lambda; the counts are one more projection |
| Delta sync | ❌ as written (GSI) → ✅ (fixed) | ✅ base-table change log | ✅ one snapshot, the best | ❌ as written (GSI) → ✅ (fixed) |
| Live updates | ✅ Streams → Pipe → EventBridge → AppSync, no code | ✅ IAM publish to AppSync Events from code | ✅ as B, plus catch-up | ✅ as A |
| Mixed-type threads; move, merge, split | ⚠️ procedural, chunked workflow | ⚠️ procedural, chunked jobs | ✅ SQL `UPDATE`s; chunk above ~1,400 | ✅ first-class events; views still chunked |
| Hard delete | ⚠️ cookie window; 7-day PITR | ✅ purge plus invalidation; 7-day PITR | ⚠️ chunked purge; 7-day PITR | ⚠️ strongest in theory, most moving parts; key backup trap |
| Export and backup | ✅ EML plus JSONL | ✅ as A | ✅ SQL makes ad hoc export easy | ✅ best (replayable log); view restore time unknown |
| Account isolation | ⚠️ resolver convention; data sources use a fixed role, so no IAM scoping (a search Lambda could have it) | ✅ IAM-scoped credentials per account (DynamoDB, S3, vectors) | ⚠️ C1 views keyed on a session setting; ✅ C2 cluster per account; no RLS | ⚠️ command Lambda IAM-scoped; AppSync reads by convention; key for events only |
| Schema change without downtime | ⚠️ no staged AppSync rollout | ✅ versioned items, Lambda aliases | ⚠️ DSQL DDL rules, no `ALTER COLUMN TYPE` | ⚠️ upcasters forever; projections rebuild cleanly |
| Test-first | ❌ APPSYNC_JS, JSONata and Go; `EvaluateCode` | ✅ plain Go, local fakes, independent client | ✅ plain Go and SQL; no local DSQL | ⚠️ deciders ✅; resolvers and ASL ⚠️ |
| One-person operation | ⚠️ few parts, logic spread across services | ✅ one language, SQS everywhere | ⚠️ young service, OCC tuning | ❌ projections, checkpoints, poison events, keys |
| Vendor coupling | ❌ protocol, auth and push all in AppSync | ✅ lowest | ⚠️ Postgres-like SQL; DSQL limits | ⚠️ AppSync plus DynamoDB |
| Maturity risk | ⚠️ AppSync → S3 Vectors unproven, and no numbered spike tests it | ✅ only the shared S3 Vectors risk | ❌ DSQL FKs 4 months, triggers 4 days, PITR 11 days old | ⚠️ home-grown crypto layer |
| New message types | ✅ type table, normaliser, interface | ✅ `MessageType` package | ✅ detail table plus package | ✅ new event type plus adapter |

### Cost is level; C pays a few dollars more for storage

Normalised for all four: 10 accounts, 5M messages, 500 GB of files,
3k messages a day, 300k API calls and 50k pushes a month, 7-day PITR, small
objects in S3 Standard. AI adds the same to every candidate: about $125–250 a
month on Haiku 4.5, or about $6–10 on Nova Micro (next section). **On Nemotron
Nano, the model chosen on 2026-12-26, it is about $12**, or more with long threads.

| | Idle / month | Normal / month, excl. AI | Gmail import / account, excl. summaries |
| --- | --- | --- | --- |
| A | `███████▌` ~$14–16 | `█████████████` ~$24–28 | `████████▌` ~$25–40 |
| B | `███████▌` ~$14–16 | `███████████▌` ~$21–25 | `████████▌` ~$25–40 |
| C | `██████████▌` ~$21 | `█████████████▌` ~$24–30 | `█████████` ~$26–42 |
| D | `███████▌` ~$14–16 | `████████████` ~$22–26 | `████████▌` ~$25–40 |

- Idle cost is data at rest (DynamoDB or DSQL storage, PITR, S3), not
  compute: it grows with the data held, not with time, but at ~$15 for
  500 GB it is above the concept's "close to zero when idle". Any design
  holding this much data pays it.
- C's premium is almost all DSQL storage at $0.36/GB: about $6 idle and
  $3–5 a month against B. DSQL compute (DPU) is about $0–3 a month, and its
  uncertainty is now about 2–3x rather than ten times.
- Including AI on Haiku 4.5, a normal month is about $150–280 (A), $145–275
  (B), $150–280 (C) and $150–275 (D). One heavy account is about $19–34 a
  month (about $1 more on C), which can pass the concept's $10–20. On Nova
  Micro it is about $7–10, and on Nemotron Nano, the model chosen, about $7–11.
- The import figures leave out summaries, which are the same for every
  candidate. Summarising all imported history up front would add about $37 per
  account on Nemotron Nano (on Haiku 4.5, about $660).
- Reranking searches adds $0.002 a search, which isn't in the table: ten a day
  is about $0.60 a month.

### Summaries now dominate the cost

**No longer true on the chosen model (2026-12-26).** Nemotron Nano 3 30B costs about
**$1 a month and $37 an import** for each account, and Nova Lite, the backup, the same.
The rule repeated after the mail (about 70 tokens a call) adds about $0.04 a month and
$0.90 an import. The monthly figure supposes 1,500 tokens in for each new email. We now
[summarise the whole thread each time](spikes/SUMMARY-SPIKE.md#what-goes-with-it), so it
rises with long threads: about $1.70 at 2,800 tokens, and about $0.0012 for one full
thread of 20,000. The rest of this section is the comparison that led there.

These are **estimates**, from the token counts and prices in
[research/03-search-ai.md](research/03-search-ai.md#7f-re-costed-for-haiku-45-2026-12-25),
which has the working. The candidates were first costed on Haiku 5.5, which
this account can't use for the foreseeable future. Haiku 4.5 costs ten times
as much a token. Haiku 5.5 counts about 30% more tokens in the same text, and
the import was costed with that added, so the import goes up about eight times
and not ten.

The owner has since chosen one-sentence summaries (2026-12-25), so about **40 tokens
out**. The first assumption was 150 for the import and 200 for each new message, and the
other AI costs in this document still use it.

| Summaries, per account | Import, once (200k threads): 40 out / as first assumed | Each month (9k messages): 40 out / as first assumed |
| --- | --- | --- |
| Haiku 5.5, as first costed | – / about $100 | – / about $2.50 |
| **Haiku 4.5** | **about $660** / $780 | **about $17** / $25 (half if bulk mail is skipped) |
| Haiku 4.5, batch | about $330 / $390 | not suited: a batch can take a day |
| Nova Lite | about $37 / $43 (batch: $19 / $21) | about $0.94 / $1.30 |
| Nova Micro | about $22 / $25 (batch: $11 / $13) | about $0.55 / $0.77 |
| **Nemotron Nano 3 30B (chosen)** | **about $37** (batch: $18) / – | **about $0.93** / – |
| GPT-6 Luna (US), in reserve | about $66 / – | about $1.68 / – |
| Nemotron Super 3 120B | about $89 / – | about $2.27 / – |
| Qwen3 Next 80B | about $91 / – | about $2.39 / – |

- **The owner should still reconfirm summarising imported history up front.** At
  about $37 an account it is affordable. The other options are batch, or summarising
  only recent threads or on first open (5 to 10 times fewer).
- **Where they run, on demand:** Nova, Nemotron and Qwen in Sydney itself, and
  Haiku 4.5 through the `au.` profile (Sydney and Melbourne). GPT-6 Luna runs in
  the US. It is in reserve, mainly because AWS keeps flagged traffic for up to 30
  days, against our [7-day horizon](#hard-delete-means-unreadable-everywhere-within-7-days),
  and because a retention setting of `none` may block it (untested).
- **Batch differs.** Nova's is half price, but its `apac.` profile may take mail
  outside Australia, and may fail here because the organisation blocks some of
  its Regions (not tested). It is an option for the owner. Nemotron Nano and
  Qwen have batch in Sydney itself. Haiku 4.5's goes through a cross-Region
  profile, and whether `au.` is accepted hasn't been confirmed.
- **Tried on little of this mail:** the five cheaper models on five of the owner's
  threads, none of them long ([spike 9](spikes/SUMMARY-SPIKE.md#the-decision-2026-12-26)).
  Haiku 4.5 has written one short line for each email, in the previous system (jmap).
- **Shorter summaries don't fix the import cost**, because input dominates:
  about $660 on Haiku 4.5 at 40 tokens out, and still about $638 at the 20 that
  jmap averages.
- **An import on Nova is slow at today's quota:** 200,000 tokens a minute, so
  about 47 hours an account at best for 560M tokens, unless it is raised.
  Nemotron and Qwen have 100M.

- **Haiku 4.5 is no longer planned for summaries** (the owner, 2026-12-25): it is too
  expensive. The owner chose Nemotron Nano from the five cheaper models
  ([spike 9](spikes/SUMMARY-SPIKE.md#the-decision-2026-12-26)). Read the Haiku 4.5
  summary costs in this document as the dearest case.

## All four share one backbone

Most of the system is the same whichever candidate is chosen. The
candidates differ only in the API front, where Lambda sits on the request
path, the metadata store and the push path.

```mermaid
flowchart LR
  Q[SQS FIFO intake<br/>jmail-owned + DLQ]
  SES[ses-mail rule] -->|recipient, S3 key| Q
  SCH[EventBridge Scheduler<br/>one per RSS feed] -->|poll| Q
  Q -->|one writer per account| IN[intake code<br/>parse, thread, people]
  IN -->|raw MIME, parts, text| S3[(S3 raw store<br/>versioning + Object Lock)]
  IN -->|one commit + change item| DB[(metadata store<br/>+ per-account change log)]
  DB -->|stream or outbox| EN[enrichment]
  EN -->|embed, summarise| BR[Bedrock<br/>Titan V2 + summary model]
  EN -->|PutVectors| VEC[(S3 Vectors<br/>text + vector index per account)]
  API[API front<br/>differs per candidate] -->|reads, commits,<br/>vector counts by date| DB
  API -->|embed query| BR
  API -->|text + vector queries,<br/>1 more per 100 matches| VEC
  API -->|query + 50 excerpts| RR[Bedrock us-west-2<br/>Cohere Rerank 3.5]
  DB -.->|nudge| PUSH[push<br/>differs per candidate]
  PUSH -.->|state changed| CL[clients]
  CL -->|calls| API
  CL -->|signed cookie GET| CF[CloudFront] --> S3
  COG[Cognito Essentials<br/>+ IAM SigV4] -.->|auth| API
```

### Shared elements

1. **Handover.** ses-mail's EventBridge rule targets an SQS queue that jmail
   owns, with a DLQ. The payload carries the S3 location, recipient
   addresses, verdicts and headers, and no account IDs. Use **FIFO grouped
   by account** (or a per-account concurrency of 1), so intake never
   conflicts with itself. Nothing is acknowledged before the commit.
2. **Addresses map to accounts in jmail**, not in ses-mail. Unknown
   addresses go to an "unrouted" DLQ with an alarm.
3. **Idempotency:** a dedupe key per type (Message-ID or SES ID for email,
   feed plus entry for RSS) under a conditional write or unique constraint,
   and deterministic S3 keys written with `If-None-Match: *`.
4. **S3 raw and file store:** one bucket per environment, opaque keys
   prefixed by account, write-once, versioning plus **Object Lock in
   governance mode** (never compliance mode), a purge role holding
   `BypassGovernanceRetention`, lifecycle rules for aborted uploads and old
   versions, and SSE-S3 with Bucket Keys. Retention is 30 days in prod and
   1 day in test, where the `make reset` tooling also holds the bypass
   permission: resets don't wait, and the same purge code still runs
   against a real lock.
5. **Storage classes:** objects under 128 KB stay in S3 Standard, since
   GIR bills at least 128 KB per object and Intelligent-Tiering leaves
   small objects alone. Large objects (128 KB or more) from new mail go
   to **S3 Intelligent-Tiering**: a new message is likely to be read in its
   first few days and rarely after, and Intelligent-Tiering moves an
   object to cheaper tiers after 30 and 90 days without access, with no
   retrieval fee and a small per-object monitoring fee. Putting new mail
   straight into GIR would pay its retrieval fee and 90-day minimum on the
   reads most likely to happen. Large objects from imported history, which
   is already old and rarely read, are written straight to GIR. A direct
   GIR PUT costs the same $0.02 per 1,000 as a lifecycle transition. Import
   PUTs cost about $8 (Standard) to $30 (GIR) per account.
6. **Files to clients:** CloudFront with Origin Access Control, signed
   cookies or URLs under a key group (rotation without downtime), the
   private key in an SSM SecureString, and a key-age alarm. Uploads use a
   presigned PUT or multipart upload with a size limit and a quota check.
   Cookie lifetimes are short (about 15 minutes) and a purge invalidates the
   CloudFront paths.
7. **Search:** specified in [SEARCH-DESIGN.md](SEARCH-DESIGN.md), with what was
   tested and what wasn't. In short: an S3 Vectors `ENHANCED` index per
   account, with several Titan V2 vectors a message and one full-text
   document. The app runs a text query and a vector query, **merges the two
   lists itself**, and Cohere Rerank 3.5 reorders the first 50. Lookups
   (codes, addresses, quoted phrases) use the index's own hybrid instead and
   are never reranked. **A vector query whose filter matches more than about
   100 vectors is split into date windows** of at most 100, up to 16 queries
   at a time, because a single query silently misses some. So **the database
   must give vector counts by date**. **The number of queries has no ceiling
   yet:** it grows by one for each 100 matching vectors. The most tested was
   3,000 vectors (about 1,400 emails), at about 33 queries. A filter for one
   year of an account like ses-mail would need over 570, so broad filters need
   [a decision](#open-for-detailed-design). The reranker runs in us-west-2: the query and up to 50 email
   excerpts leave Australia, though not AWS (the owner agreed, 2026-12-24).
   If it is slow or down, the merged order is shown. Only immutable fields
   are filter metadata; labels and read state are re-checked against the
   database. Searches with filters alone, and all listing, come from the
   database and never touch S3 Vectors.
8. **AI:** Titan V2 embeddings in-Region, and Nemotron Nano 3 30B in Sydney for
   summaries, with Nova Lite as the backup
   ([decided 2026-12-26](spikes/SUMMARY-SPIKE.md#the-decision-2026-12-26)). The
   model is a setting. Nano can be made to
   obey text in an email (12 of 24 in a test), which the owner accepts **only while a
   summary is shown as plain text, without links, marked as written by
   AI, never acted on (no filtering, spam decisions or notifications), and
   untrusted to any other AI that reads it**. Text a
   reader can't see is removed first. Summaries are debounced, and each is made
   from the whole thread, cut to 20,000 tokens, not by updating the last one
   (changed 2026-12-26). Imported history is
   summarised up front for now, if the owner reconfirms it at about $37 an
   account (a lazy summariser can be added later). A
   per-account monthly token ledger (a conditional
   write) defers summaries over the cap; an AWS Budgets action blocks
   Bedrock account-wide through an SCP; Bedrock data retention is `none`.
9. **Auth:** Cognito Essentials with passkeys or TOTP, invite-only, no
   trigger Lambdas. Trusted processes use IAM SigV4, with a role to
   account allow-list. Membership is checked on every request, against
   the trusted directory table (element 17).
   **First login is detected by jmail, not Cognito:** each request does an
   idempotent get-or-create (a conditional write) on the login identity,
   the startup call then creates the account and emits `account.created`,
   and a failed step is retried by the next request. Cognito's
   post-confirmation trigger fires only once for a federated user, isn't
   retried if that first sign-in fails, and never fires for pre-linked
   users, so nothing may depend on it. **Users have an internal ID:** a
   login identity (issuer plus `sub`) links to a jmail user, and accounts
   hang off the user, never off the Cognito `sub`, because a federated
   login is a separate Cognito user from a native one with the same email,
   and a re-created Cognito user gets a new `sub`. This also leaves room
   for several accounts per person and shared accounts. **Invite-only is
   enforced in jmail:** the startup call refuses a user without an invite,
   whatever the login method, since blocking federated sign-ups in Cognito
   would need a pre-sign-up trigger Lambda. **Email is optional:** it is
   only in the ID token, and only when the attribute is mapped. Link a
   federated provider to an existing user before its first sign-in, since
   linking afterwards means deleting a user. Federated login (Google,
   Apple, OIDC, SAML) can then be added later without changing any of
   this.
10. **Background work:** DLQs everywhere, `maxReceive` about 5, alarms on
    DLQ depth and the oldest message's age, and a `make redrive` runbook.
    Step Functions Standard with Distributed Map runs only rare long flows:
    import, export, account delete and big merges.
11. **Change feed:** one gapless commit sequence per account, **read from a
    strongly consistent source** (a base-table read with `ConsistentRead`,
    or one SQL snapshot), a window-based `changes` call, 90-day tombstones,
    `cannotCalculateChanges` beyond that, and live push as a content-free
    nudge. Reading the feed from a DynamoDB GSI is unsafe, because GSIs are
    eventually consistent and can show change N+1 before N.
12. **Import mode.** The Gmail backfill can't go one message per commit
    through the per-account counter (3–28 hours, competing with live mail).
    Each candidate batches it, as its section describes, and clients reload
    their windows once at an import "reset horizon".
13. **Backup and export:** PITR at 7 days, S3 versioning and Object Lock, no
    AWS Backup for S3 (too costly), and an export job producing EML or mbox
    plus JSONL behind a presigned link.
14. **Observability:** structured JSON logs that never contain message
    content, X-Ray or OpenTelemetry without the ADOT layer, about 12 alarms,
    up to 3 dashboards, and ses-mail's canary confirming arrival over IAM.
15. **Ways of working:** Terraform and a Makefile (`_shared`, test, prod and
    personal dev environments), GitHub Actions with OIDC, every PR deployed
    to test with an independent-client end-to-end suite, merge to deploy
    prod. No VPC, NAT, provisioned concurrency or Secrets Manager.
16. **Region:** ap-southeast-2. Every service named here is available
    there, except the search reranker (element 7), in us-west-2: the one
    exception the owner has approved ([CONCEPT.md](CONCEPT.md#region)).
    Model and profile IDs, and the reranker's Region, are configuration.
17. **Per-account IAM scoping.** Lambda code that touches account data
    narrows its own credentials to one account after the membership check.
    STS `GetScopedCredentials` (released 2026-11-19) intersects the Lambda's
    session with an inline policy naming the account; the fallback is
    `AssumeRole` plus `TagSession` into a `tenant-data` role. Credentials
    are cached per account in a warm Lambda, so only the first request for
    an account pays the STS call, roughly 10–50 ms (an estimate; STS has no
    charge). Every data client is built from those credentials.
    **DynamoDB** uses a `dynamodb:LeadingKeys` prefix match (`A#<acct>#*`):
    every table and GSI partition key starts with the account ID, and
    `Scan` is never granted. Logins, users, memberships, invites and the
    address map are looked up across accounts, so they live in a trusted
    **directory table** read with the base role. **S3** is scoped by key
    prefix; presigned URLs signed with scoped credentials expire when the
    credentials do, so a session must outlive its URLs. CloudFront signed
    cookies don't use IAM, so their path is set by app code. **S3 Vectors**
    is scoped by index ARN, which works only because each account has its
    own index (element 7). A shared index with a metadata filter can't be
    scoped, so **one index per account is now a constraint**. **Bedrock** has
    no per-account resource: whatever runs a search needs
    `bedrock:InvokeModel` on Titan V2 in ap-southeast-2 and on Cohere Rerank
    3.5 in us-west-2, and any policy that limits Regions must allow that one
    use. A role that runs `QueryVectors` with a filter, or that returns
    metadata, **also needs `s3vectors:GetVectors`** on the account's index
    ([research 06](research/06-iam-tenant-isolation.md#4-s3-vectors)). This guards
    against bugs: a handler using the wrong account ID, a missing key prefix
    or a key built from client input. It doesn't stop a compromised Lambda,
    whose base role can mint credentials for any account. Step Functions,
    Pipes and EventBridge keep fixed, trusted roles; Lambda workers inside
    them scope themselves once they know the account. How far each
    candidate can use this differs (see the account isolation row).

### Per-account writes are serialised, which suits live mail

Every commit for an account goes through one counter (or log head), which
keeps the change feed gapless. That allows an estimated 5–50 commits a second
per account, depending on the candidate, against about 300 messages a day, and
a 50-message burst clears in 1–10 seconds. Only the Gmail import needs a
separate, batched path.

| | Commit cycle | Commits/s per account | Import, 500k messages |
| --- | --- | --- | --- |
| A | Lambda reads N, Step Functions commits | ~5–15 | ~15–60 min, invisible import |
| B | read N and commit in one Lambda | ~20–50 | ~15–60 min, invisible import |
| C | one DSQL transaction, OCC on `account_state` | ~10–30 | ~35–90 min, ~50 messages a transaction |
| D | consistent read of the log head, then append | ~20–50, ≤1,000 WCU/s on the tail | ~1–3 h, through the log |

### What the search result means for each candidate

**This is analysis, not a measurement.** The [search
design](SEARCH-DESIGN.md) asks more of the API than one hybrid call: a text
query, and with a broad filter one vector query for each 100 matching vectors,
16 at a time; our own merge; a Bedrock call to us-west-2; and vector counts by
date from the database, with IAM to match. That was about 33 queries at 3,000
vectors, the most tested, and would be over 570 for a year of an account like
ses-mail unless the design [sets a limit](#open-for-detailed-design).

| | Fit | Why |
| --- | --- | --- |
| A | Weaker | Probably needs a search Lambda. A pipeline resolver has at most 10 functions, each making one data-source call, one after another, so it runs out at fewer than 10 windows, and can't run 16 at once. A limit on broad filters would have to be very low to change that. Merging and highlighting would also have to fit 1,000 loop iterations and 32 KB of code a function. A Lambda resolver solves this, at the cost of A's "no Lambda on reads" for search |
| B | Ordinary | The Go `api` Lambda runs the queries side by side and merges them in plain code. DynamoDB can't sum by date, so it needs a projection of vector counts by date, and probably by address (below), kept up to date at intake, delete and re-index |
| C | Best for counts | As B, but the counts are one SQL query, for any mix of filters. That saves the projection |
| D | Workable | Search already runs in its `api` Lambda, so the queries, merge and rerank fit there. The counts are one more projection, built and rebuilt from the log |

A projection by date alone counts every message, so with a sender or type
filter it gives more windows than needed. That is safe, but can be far slower: a
sender's 20 emails over a year would still be split into over 570 windows, when
one query would do. Counting by filter as well means a bigger projection (B, D)
or nothing extra (C). So C's edge grows as filters cover longer periods, unless
broad filters are capped. A cap helps all four.

None of this settles the choice. B stays the lean, C's edge on counts is one
more reason to keep it as the store alternative, and A's case is weaker than
it was.

### Hard delete means unreadable everywhere within 7 days

"Deleted for good" is defined as unreadable everywhere within **7 days**.
The purge removes database items, every S3 object version, vectors and
summaries straight away; the copies below age out.

| Copy | Policy |
| --- | --- |
| Database point-in-time backups | 7 days everywhere (DSQL's window is configurable from 1 to 35 days) |
| S3 object versions | purge lists and deletes every version, bypassing governance |
| Cross-Region replica, if any | version deletes aren't replicated: purge the replica too, or don't replicate |
| S3 Vectors | `DeleteVectors` is immediate; the index can be rebuilt from S3 text (about $7 per account, [projected by the spike](SEARCH-DESIGN.md#what-was-measured)) |
| CloudFront edge and cookies | short cookie lifetime plus invalidation on purge |
| DLQs and queues | retention of 7 days or less, or payloads without content |
| DynamoDB Streams | 24 hours; accept and document |
| ses-mail's own bucket | out of scope for now: ses-mail-owned data isn't covered by the horizon |
| Logs | never log content; set retention |

## A: fewest Lambdas, with logic in AppSync and the most coupling

AWS services do most of the work. AppSync GraphQL reads and writes DynamoDB
through APPSYNC_JS resolvers, Step Functions Express runs intake and
enrichment, and EventBridge drives push. Lambda appears only where no
managed service can do the job: MIME parsing, threading and URL signing.

**Pick it if** you most want the fewest Lambdas, no cold start on reads, and
push with no code, and you are happy to bet on AppSync for the long term.
**Don't** if you want domain logic as ordinary unit-tested code, cacheable
GETs, or an easy move off AWS.

```mermaid
flowchart LR
  CL[client] -->|GraphQL POST| GQL[AppSync GraphQL<br/>APPSYNC_JS resolvers]
  GQL -->|direct reads and commits| DDB[(DynamoDB<br/>core + per-type tables)]
  GQL -->|cookies, presign only| LA[λ api-assist]
  GQL -->|search| LS[λ search, probably needed]
  LS -->|text + vector queries,<br/>1 more per 100 matches| VEC[(S3 Vectors)]
  LS -->|embed| BR[Bedrock Titan V2]
  LS -->|rerank 50| RR[Bedrock us-west-2<br/>Cohere Rerank]
  LS -->|counts by date| DDB
  Q[SQS intake] -->|Pipe| SFN[Step Functions Express]
  SFN -->|parse, thread| LN[λ normalise, thread-people]
  SFN -->|TransactWriteItems| DDB
  DDB -->|Streams → Pipe| EB[EventBridge bus]
  EB -->|IAM mutation| GQL
  GQL -.->|subscription nudge| CL
```

### A: key mechanisms

- **Data model.** A `core` table plus one table per message type, GSIs only
  (no LSIs), and every message and thread in its own partition. A label
  index GSI gives "label by date"; an address GSI gives "messages by
  address". The only per-account item is the counter. Every partition key,
  base table and GSI, still starts with the account (`A#<acct>#M#<id>`),
  so A's Lambdas, or a later move to B, can use IAM scoping (element 17).
- **Sync (corrected).** Every commit is one `TransactWriteItems` that moves
  the counter from N to N+1 on condition it is still N, stamps every
  touched record, and writes **one change item per commit**
  (`A#acct#CHG / modseq`, listing the changed IDs). `changes` reads those
  items with `ConsistentRead`, then batch-gets the records consistently.
  The original design read a GSI, which could skip a change. Because a
  Lambda reads N and Step Functions commits, the window is the widest of the
  four, at about 5–15 commits a second per account. Mutations that lose the
  race return `conflictRetry` and the client retries once.
- **Bulk.** A mutation takes about 30 threads, counting label counters and
  index items within the 100-item transaction limit. Bigger jobs go to a
  Standard workflow.
- **Push.** Streams → Pipe → EventBridge → an IAM-only AppSync mutation →
  a filtered subscription. No code. A single API is the safe default:
  Merged API plus subscriptions plus the EventBridge target is unverified.
- **Search.** The original design was a resolver pipeline: embed the query
  with Bedrock, call S3 Vectors once through an HTTP data source signed for
  `s3vectors` (plausible but unproven), re-check labels and read state, then
  group and highlight in JS. The spike's search doesn't fit that: a query for
  each 100 vectors a broad filter matches, our own merge and a rerank in
  us-west-2. **It probably needs a
  search Lambda behind the resolver**, which moves A toward B for search only
  ([analysis](#what-the-search-result-means-for-each-candidate)). A narrow
  filter needs only a text and a vector query, so a pipeline might still serve
  those, but then search has two code paths.
- **Hard delete.** A Standard workflow purges items, vectors and every S3
  version; short cookie lifetimes plus CloudFront invalidation narrow the
  download window, but someone already holding a cookie can still fetch a
  deleted file for up to its lifetime (about 15 minutes) until the object
  is purged. That falls short of the concept's "anything marked deleted
  can't be downloaded"; a Lambda-checked presign path (as in B) closes it.
- **Import.** Distributed Map writes with `BatchWriteItem`, not stamped into
  the change log, then bumps the counter once and sets a reset horizon. An
  `import-split` Lambda (or `normalise-email`) indexes mbox offsets, because
  Distributed Map can't split an mbox.

**Lambdas:** `normalise-email`, `normalise-rss`, `thread-people`,
`api-assist`, probably `search`, plus `import-split` and `export` later. Go on
arm64, reusing the previous attempt's MIME code. Resolvers are TypeScript compiled to
APPSYNC_JS; workflows are ASL with JSONata.

### A: cost and latency

Idle about $14–16, a normal month about $24–28 before AI, import about
$25–40 per account before summaries. Startup 150–300 ms and open thread
100–250 ms, with no cold start on reads. Typical calls 50–150 ms. Search
about 0.4–1.5 s (an estimate, plus a cold start if it needs a Lambda). A new
message is visible in about 3–8 s.

### A: strengths, weaknesses and risks

Strengths:

- Fewest moving parts at runtime: no dispatcher, no cold starts on reads.
- Push and enrichment need no Lambda at all.
- GraphQL gives one call per screen, field selection, parallel startup
  fields, typed per-item errors, and Cognito and IAM on one schema.

Weaknesses and risks:

- **Test-first is hard.** Logic sits in APPSYNC_JS (1,000-iteration loops,
  32 KB per function, 10 functions per pipeline), JSONata and Go. Resolver
  tests need `EvaluateCode` or a deployed environment.
- **AppSync coupling.** Protocol, auth, push and versions all live in
  AppSync. A breaking version means a second API, and there is no staged
  rollout.
- **No HTTP caching of metadata**, because GraphQL uses POST.
- **The weakest fit for search as it now stands.** Date windows, our own
  merge and reranking probably need a Lambda, which breaks the "no Lambda on
  reads" thesis for search. Calling S3 Vectors straight from AppSync is
  unproven, and none of the numbered spikes tests it.
- **Isolation by convention.** AppSync data sources sign with a fixed role,
  so every resolver must start with an authorise step that puts the account
  in the stash, and every key must be built from the stash, checked by
  tooling. `useCallerCredentials` takes only Cognito identity-pool
  credentials, which conflicts with element 9, and signed cookies are
  app-level. Only A's Lambdas (`api-assist`, `normalise`, `thread-people`)
  can use IAM scoping.

## B: own HTTP protocol, with every request in testable Go

A small, versioned `/v1` JSON-over-HTTP protocol designed around screens,
served by one fast-starting Go Lambda behind CloudFront and an API Gateway
HTTP API. DynamoDB and S3 hold the data; AppSync Events carries only "state
changed" nudges. Everything is ordinary code that runs on a laptop.

**Pick it if** you value testability, protocol control, HTTP caching and
long-lived versions for mobile apps above having the fewest Lambdas. It is
also the easiest to move: to another Region, to containers or off AWS.

```mermaid
flowchart LR
  CL[client] -->|GET, POST /v1| CF[CloudFront Free plan]
  CF -->|JWT or IAM route| HAPI[API Gateway HTTP API]
  HAPI -->|every request| API[λ api, Go]
  API -->|read N, commit, retry loop| DDB[(DynamoDB<br/>+ base-table change log)]
  API -->|text + vector queries,<br/>1 more per 100 matches| VEC[(S3 Vectors)]
  API -->|embed query| BR[Bedrock Titan V2]
  API -->|rerank 50| RR[Bedrock us-west-2<br/>Cohere Rerank]
  Q[SQS intake] --> IW[λ intake-worker]
  IW -->|commit| DDB
  API -->|IAM publish after commit| EVT[AppSync Events]
  IW -->|IAM publish after commit| EVT
  EVT -.->|WebSocket nudge| CL
  CF -->|signed cookies| S3[(S3 files)]
```

### B: key mechanisms

- **Protocol.** `GET /v1/startup`, `GET /v1/threads?fields=…`,
  `GET /v1/threads/{id}`, `POST /v1/threads:modify` (per-item results),
  `POST /v1/search`, `POST /v1/sync` and `POST /v1/uploads`, specified in
  OpenAPI. A fixed set of error kinds. The major version is in the path;
  old majors live on as adapter packages. Immutable bodies and files are
  cached for a year; mutable GETs use `ETag` and `304`.
- **Data model.** A few DynamoDB tables, each owned by one group of closely
  related features: `core` (accounts, labels, the change log; members and
  logins are in the trusted directory table), `messages` (messages, type
  detail, threads) and `people` (people and their addresses). Each table
  uses **single-table design**: its entity types share generic `PK`/`SK`
  keys (for example `A#<acct>#T#<threadId>` / `META`). Other features reach
  a table only through its owner's package API, matching the code layout
  below. No LSIs; items keyed by account, then entity. Thread membership and
  label views are GSIs, whose partition keys also start with `A#<acct>#`, so
  IAM scoping covers them (element 17). Thread membership read straight
  after a move may be briefly stale; threading decisions use base-table
  `TK#` items.
- **Sync (corrected).** Each commit reads the counter N and writes the
  counter, the data items and **one `CHG` item listing the changed IDs** in
  one transaction, so a bulk chunk still fits in 100 items. `sync` reads the
  `CHG` partition with `ConsistentRead=true`. About 20–50 commits a second
  per account; conflicts retry in a plain Go loop.
- **Import (corrected order).** Either write the items first, then the
  counter and a `CHG` item atomically, or use A's invisible import plus a
  reset horizon. Bumping the counter before the items land would lose them.
- **Push.** The committing Lambda publishes to AppSync Events with IAM
  SigV4, with no secret. The native EventBridge-to-AppSync target supports
  only GraphQL APIs, so a code-free path to Events would need an API key in
  an EventBridge connection. A lost nudge is harmless: clients catch up on
  reconnect and focus.
- **Search.** The Lambda earns its place: it runs the text query and the date
  windows side by side, merges them, calls the reranker in us-west-2, then
  re-checks labels and read state, highlights (Snowball-stemmed) and groups by
  thread, all in ordinary Go. DynamoDB needs a **projection of vector counts
  by date** to choose the windows. Date sort and paging beyond the 50 reranked
  are [open](#open-for-detailed-design).
- **Hard delete.** A purge worker covers items, vectors, every S3 version
  and CloudFront invalidation. The `302` download path checks `deletedAt`;
  direct cookie holders are cut off by cookie lifetime and invalidation.

**Lambdas:** `api`, `intake-worker`, `rss-fetcher`, `index-worker`,
`jobs-worker`. All Go on `provided.al2023` arm64 from one module, with
features kept apart by Go `internal/` packages and an import linter.
`index-worker` could become a Lambda-free Step Functions pipeline (see
[hybrids](#two-hybrids-are-worth-keeping-in-view)).

### B: cost and latency

Idle about $14–16, a normal month about $21–25 before AI, import about
$25–40 per account before summaries. The CloudFront Free plan bundles
WAF and Route 53; pay-as-you-go is about $0 plus $0.50 for Route 53.
Startup 150–300 ms warm, plus 150–300 ms cold, and an app opening with
several parallel requests may hit several cold starts. Open thread
100–250 ms, typical calls 50–150 ms, search about 0.4–1.5 s, a new message
visible in about 2–6 s.

### B: strengths, weaknesses and risks

Strengths:

- The best protocol fit: every "Talking to clients" requirement maps to an
  endpoint we specify and control.
- The best testability: plain Go handlers with local fakes, and a
  separately written TypeScript client testing the deployed protocol.
- Real HTTP caching and explicit `/v1` versions for late mobile apps.
- Delta sync is correct as designed, and the lowest vendor coupling.
- Large reuse of the previous attempt's Go code.
- **Isolation backed by IAM.** The `api` Lambda and the workers use
  credentials scoped to one account for DynamoDB, S3 and S3 Vectors, so
  a wrong account ID is refused by AWS, not just by `AccountScope`.

Weaknesses and risks:

- **Lambda on every request.** The money is trivial (about $0.90 a month);
  cold starts on user calls are the risk, and provisioned concurrency would
  break the no-standing-cost rule.
- **Monolith drift.** One binary, one cold-start budget and one IAM role
  for the API; feature separation relies on linting.
- **More protocol to own:** spec, SDK, adapters, and a client store for
  optimistic updates and undo, with no off-the-shelf GraphQL cache.
- CloudFront Free plan limits: 1M requests a month, managed cache policies
  only.

## C: relational core on Aurora DSQL, B's shape with SQL

All metadata lives in one serverless Postgres-compatible database, reached
through a few coarse Go Lambdas. SQL handles threading, people, filters,
bulk changes, catch-up and hard delete. S3, S3 Vectors and AppSync Events
play the same roles as in B.

**Pick it if** fast change later (move, merge and split, people
management, rules, ad hoc queries) matters more than the lowest bill, and
you accept DSQL's constraints: optimistic-concurrency retries, a 3,000-row
transaction cap, and a very young feature set.

```mermaid
flowchart LR
  CL[client] -->|GET, POST /v1| HAPI[API Gateway HTTP API]
  HAPI -->|every request| API[λ api, Go]
  DSQL[(Aurora DSQL<br/>metadata, change log,<br/>outbox, AI ledger)]
  API -->|TLS + IAM token connect| DSQL
  API -->|text + vector queries,<br/>1 more per 100 matches| VEC[(S3 Vectors)]
  API -->|embed query| BR[Bedrock Titan V2]
  API -->|rerank 50| RR[Bedrock us-west-2<br/>Cohere Rerank]
  Q[SQS intake] --> IN[λ intake]
  IN -->|one transaction| DSQL
  IN -->|enrich job| QE[SQS enrich] --> EN[λ enrich]
  SCH[Scheduler, 5 min] --> MT[λ maintenance<br/>outbox sweep, purge]
  MT --> DSQL
  API -->|IAM publish after commit| EVT[AppSync Events]
  IN -->|IAM publish after commit| EVT
  EVT -.->|WebSocket nudge| CL
```

### C: key mechanisms

- **Data model.** Shared tables with `account_id` leading every key:
  `message` plus `email_detail` and other per-type tables, `thread`,
  `thread_label`, `label_count`, `person`, `address`, `email_ref` for
  out-of-order threading, `change_log`, `outbox` and `ai_ledger`. Foreign
  keys and savepoints are used; triggers are avoided (4 days old).
- **Sync.** Every transaction increments `account_state.modseq`; DSQL's
  optimistic concurrency lets only one of two concurrent commits through,
  so commit order equals modseq order. `changes` reads `change_log` and the
  counter in one snapshot, the cleanest of the four. About 10–30 commits a
  second per account.
- **Move, merge, split.** Plain `UPDATE`s plus an aggregate recompute.
  Above about 1,400 messages the work is chunked, with a `merged_into`
  alias keeping the half-done state readable. Bulk user actions cap at
  about 200 threads (3–5 rows each plus change rows) or chunk
  automatically.
- **Import.** About 50 messages (about 600 rows) per transaction, one
  modseq each, **one import writer per account**, so about 35–90 minutes.
- **Push and outbox.** No CDC (it feeds only Kinesis, a standing fee). The
  writer publishes to AppSync Events after commit; an outbox row in the
  same transaction lets the 5-minute sweeper re-send lost work.
- **Search.** As B, plus SQL joins for exact filters and person filters,
  which are the best of the four. The vector counts by date that choose the
  windows are one query, for any mix of filters, with no projection to keep.
- **Hard delete.** Mark deleted at once, then purge bottom-up in chunks of
  at most about 2,500 rows, plus S3 versions and vectors. Downloads use
  short-lived signed URLs issued after a deleted check.
- **Isolation.** DSQL has no RLS, and IAM only grants a connect to a whole
  cluster, so the DynamoDB scheme doesn't carry over. **C1 (default):**
  the app's DB role gets no grants on base tables, only on
  `security_barrier` views filtered on `current_setting('jmail.account')`
  with `CHECK OPTION`, and the API runs `SET LOCAL jmail.account` at the
  start of each transaction; a missing setting fails closed. Against bugs
  it is roughly as strong as B (pending a spike), but a compromised Lambda
  can set any account. **C2:** one cluster per account, a real IAM
  boundary and the strongest option. It has no standing cost, but the free
  tier is per AWS account, the default limit is 20 clusters per Region
  (adjustable), and every migration fans out to N clusters. **C3**, a
  schema per account, is not viable: the 1,000-table limit allows about 75
  accounts. S3 and S3 Vectors are scoped as in B.

**Lambdas:** `api`, `intake`, `rss-fetch`, `enrich`, `maintenance`,
`migrate`. All Go on arm64 with `pgx` and the DSQL token generator; one
connection per execution environment, no proxy.

### C: cost and latency

Idle about $21, a normal month about $24–30 before AI, import about $26–42
per account before summaries. DSQL compute is small: its metering is
published as formulas that match measurements, giving about $0–3 of DPU a
month and $1–5 per import, within about 2–3x. DSQL storage at $0.36/GB is
the swing factor: the 25 GB estimate assumes about 5 KB per message; at
10 KB DSQL storage alone is about $18 a month. PITR at 7 days adds about
$2.75 a month. Startup 150–300 ms warm and **0.6–1.2 s cold
(unverified)**: Go init, TLS and IAM connect, then about 4 queries, and
parallel cold requests each pay the connect. Open thread 80–200 ms, search
about 0.4–1.5 s, a new message visible in about 1–5 s.

### C: strengths, weaknesses and risks

Strengths:

- The most natural model for threads, people and labels; move, merge and
  split stay correct without denormalised copies.
- Ad hoc SQL for debugging, export, migrations and future rules.
- Every multi-entity change is atomic, and sync reads one snapshot.
- No idle compute, and no resume delay (unlike Aurora Serverless v2).

Weaknesses and risks:

- **Maturity.** Foreign keys arrived in August 2026, savepoints and PITR in
  December 2026. No local emulator; integration tests need the real
  cluster.
- **Cost:** DSQL storage is three times DynamoDB's, so C is about $3–6 a
  month dearer at full scale. PITR is set to 7 days (configurable 1–35),
  which meets the hard-delete horizon like the others.
- **Limits:** 3,000 rows and 10 MiB per transaction, 5-minute transactions,
  one DDL statement per transaction, no `ALTER COLUMN TYPE`, no RLS
  (isolation uses views or a cluster per account instead).
- **Lambda on every request, plus a database connect** on the cold path.

## D: event-sourced, the most adaptable and the heaviest to run

Each account's history is an append-only, gapless event log in DynamoDB.
Every screen, the search index, people and summaries are projections built
from that log. AppSync serves reads straight from the projections, and one
command Lambda appends events.

**Pick it if** you value reshaping data later (threading fixes, merges, new
projections, new types backfilled by replay) over the simplest model, and
you are happy to write domain logic as pure "decide" and "apply" functions.
**Don't** if you want the fewest concepts to run: events, projections,
checkpoints, upcasters and key management are all extra.

```mermaid
flowchart LR
  CL[client] -->|GraphQL queries| GQL[AppSync GraphQL]
  GQL -->|direct reads| VIEW[(DynamoDB views)]
  GQL -->|mutations, search| API[λ api, commands]
  API -->|append + inline views| EV[(DynamoDB events<br/>log per account)]
  Q[SQS intake] --> IN[λ intake]
  IN -->|append + inline views| EV
  EV --> VIEW
  EV -->|Streams → Pipe → bus| FQ[SQS FIFO per projection]
  FQ --> PJ[λ projector<br/>search, people, purge]
  PJ -->|PutVectors| VEC[(S3 Vectors)]
  API -->|text + vector queries,<br/>1 more per 100 matches| VEC
  API -->|embed query| BR[Bedrock Titan V2]
  API -->|rerank 50| RR[Bedrock us-west-2<br/>Cohere Rerank]
  API -->|counts by date| VIEW
  EV -->|Streams → Pipe → bus| GQL
  GQL -.->|subscription nudge| CL
  KEYS[(keys table<br/>per-message data keys)] -.-> API
```

### D: key mechanisms

- **Log and views.** `events` (one partition per account, sequence-number
  sort key, encrypted payloads), `views` (thread, message, label, address
  and Message-ID rows, rebuildable, PITR off) and `keys` (per-message data
  keys wrapped by a per-account key, wrapped in turn by one KMS key). The
  hot views are written in the same transaction as the events, so reads
  see writes at once.
- **Ordering (corrected).** The appender reads the log head consistently
  and writes the next sequence numbers on condition they don't exist. The
  log head is the serialisation point, exactly like a counter, with a
  ceiling of 1,000 WCU/s on the tail: about 125–250 messages a second,
  still ample.
- **Sync (corrected).** `changes` reads the `events` partition from `since`
  with `ConsistentRead` (envelopes only) to find affected IDs, then
  batch-gets the views. The original design read a GSI, which could skip a
  change. The GSI stays for widening windows only.
- **Move, merge, split** are ordinary events, and can be back-tested by
  replay. View rewrites are still chunked.
- **Import (corrected).** Each message writes an event plus about 6–8
  inline view items, so about 10 messages fit in one 100-item transaction,
  not 20. Expect about 1–3 hours per account, or pack a batch of events into
  one log item and build import views without transactions.
- **Hard delete (corrected).** Purge deletes the message's data keys,
  redacts the events in place, and deletes vectors, summaries and S3
  versions. Ciphertext left in backups becomes unreadable **once the
  `keys` PITR window (7 days) has passed**. Summary prompts written to S3
  expire within a day and are included in the purge.
- **Search** runs in the `api` Lambda: the parallel queries, our merge, the
  rerank in us-west-2 and the re-checks. The vector counts by date are one
  more projection, rebuilt by replay like the rest.
- **Summaries** run in Step Functions; their append should go through the
  shared append code rather than a separate loop in ASL.

**Lambdas:** `intake`, `api`, `projector`, plus `export` later. TypeScript on
Node 24, so event schemas, upcasters and reducers are one package shared by
resolvers, Lambdas and the client. `intake` can be Go if Node MIME parsing
falls short.

### D: cost and latency

Idle about $14–16, which includes about $1 a month of KMS, the one small
standing fee unique to D. A normal month about $22–26 before AI, import
about $25–40 per account before summaries. Startup 150–400 ms with no
Lambda on reads; open thread 100–300 ms. Commands 60–150 ms warm and
400–700 ms cold (Node init plus one KMS decrypt). Search about 0.5–1.5 s, a
new message visible in about 2–6 s.

### D: strengths, weaknesses and risks

Strengths:

- History-reshaping features become ordinary events, and any new view or
  search engine backfills itself from the log.
- The best audit and export story: a complete, replayable history.
- Lambda-free reads and push; one well-tested decider path for writes.

Weaknesses and risks:

- **Conceptual load for one maintainer:** upcasters, checkpoints, poison
  events, replays, the inline/async split and key management.
- **A durability trap in `keys`.** Its 7-day PITR is also the shred
  horizon, so corruption noticed on day 8 loses every payload that raw MIME
  can't rebuild (user actions, people, summaries). Options: accept it, add
  a separate-account backup with the same horizon, or encrypt only content
  and personal data.
- **Isolation is split.** The command Lambda and projector can use IAM
  scoping as in B (`views` rows need the `A#<acct>#` prefix), but AppSync
  reads of plaintext views rely on resolver checks; the per-account key
  protects `events` only.
- Event schema mistakes are permanent, and the time to rebuild a view over
  5M events is unknown.

## Two hybrids are worth keeping in view

1. **B plus A's enrichment pipeline.** Replace `index-worker` with Streams →
   Pipe → Step Functions Express → Bedrock and S3 Vectors. It removes a
   Lambda without touching the testable core.
2. **A's reads plus B's commands.** AppSync JS resolvers for `startup`,
   `threads`, `thread` and push; one Go Lambda resolver for commands,
   search and sync. Effectively D without event sourcing. It removes cold
   starts from reads but splits logic across APPSYNC_JS and Go and keeps
   GraphQL coupling. This is the fallback if B's cold-start spike fails.

## Ruled out: standing costs, cold resumes or the wrong shape

- **Aurora PostgreSQL Serverless v2:** a steady trickle of mail keeps it
  awake at about $73 a month (0.5 ACU), and it resumes in about 15 s (30 s
  or more after 24 hours paused).
- **OpenSearch Serverless, classic:** a minimum of 2 OCU, about $410 a
  month.
- **OpenSearch Serverless, NextGen:** scales to zero, but a first search
  after idle takes 10–30 s (measured 12.8–15.7 s) and realistic use is about
  $40–100 a month.
- **Managed OpenSearch:** an always-on instance, about $41–82 a month.
- **DynamoDB → OpenSearch zero-ETL:** its ingestion pipeline alone is about
  $191–382 a month, on top of OpenSearch.
- **Bedrock Knowledge Bases:** no hybrid search on S3 Vectors, 1 KB of
  custom metadata, sync jobs that take minutes, no control of chunk IDs for
  hard delete, no highlighting.
- **API Gateway WebSocket:** connections end after 2 hours (10 minutes
  idle), and per-connection fan-out needs a Lambda.
- **AWS IoT Core:** cheap ($1.20 per million messages) but its auth and
  policy model needs a Lambda per identity and fits a web app poorly.
- **E, per-account index files on S3** (Tantivy or SQLite FTS5, queried by
  a Lambda): full search features at no standing cost, but 0.5–1 GB of
  index per account, a 5–15 s cold load without range-read work, segment
  merges, and harder hard delete. It was held as the fallback until the search
  spike. S3 Vectors was then kept, so **E is not built and is no longer the
  standing fallback**. If S3 Vectors has to go later, the replacement is a new
  decision.

### Search for one account like ses-mail costs about 20 to 40 cents a month

Worked out on 2026-12-25 from the ses-mail account's own rate: 2,204 emails
in the last 30 days (73 a day, up from 46 a day over the whole period since
February), with one search a day. Sydney prices, tax excluded.

| Each month | Basis | Cost |
| --- | --- | --- |
| Reranking | 30 searches at $0.002, if none is a lookup | $0.06 |
| Adding emails to the index | one write each, billed as at least 128 KB, at $0.219 per GB | $0.06 |
| Embedding | about 435 tokens an email ([measured](SEARCH-DESIGN.md#what-was-measured)), at $0.026 per million | $0.02 |
| Index storage | about 13 KB an email, at $0.066 per GB: 16,751 emails now, about 149,000 in 5 years | $0.01, rising to $0.13 |
| Index queries | 30 searches of up to 33 queries (3,000 matching vectors), at $2.70 per million. If every search covered a year, over 570 each and about $0.05 | under $0.01 |
| **Total** | | **about $0.17 now, $0.28 in 5 years** |

- S3 Vectors also has a charge of $0.06 per 1,000 for some requests. If it
  applies to each write it adds $0.13, which is not in the total.
- Search use hardly matters: 10 searches a day would add about $0.55.
- Loading an existing mailbox is a one-off: about $7 for 500,000 emails
  ([how that compares with other figures](SEARCH-DESIGN.md#what-was-measured)).
- This is search only. Summaries are a separate cost: well under $1 a month
  here on Nemotron Nano, chosen on 2026-12-26. On Haiku 4.5 it would be a
  bigger one: very roughly **$3 to $6 a month**. That is 2,204 emails at
  1,500 tokens in ($1.10 a million) and 200 out ($5.50 a million): $3.64 +
  $2.42 = $6.06, or half if bulk mail is skipped. On Nova Micro it would be
  about $0.10 to $0.20. As a cross-check, jmap's summaries on Haiku 4.5, one
  short line for each email, measured about 1,180 tokens in and 20 out, or about
  $2 a month since February ($2.61 in November), at list price. At 2,204
  emails that is about $3. The rest of the app (database, files, API) is not
  included.

## Spikes, and checks for the build

**Nothing here has to run before a candidate is chosen (2026-12-25).** The
candidate is still not chosen: that is the owner's decision, and the reviewer
leans to B. The numbers are kept from the first list, so that older references
still work.

| Spike | Where it stands |
| --- | --- |
| 1. S3 Vectors search | Done |
| 2. Cold path | Postponed. Recommended first step when building B |
| 3. Commits and import | Not a spike: checked in the build |
| 4. DSQL cost and PITR | Answered from documentation |
| 5. AppSync Events | Not a spike: checked in the build |
| 6. Object sizes and DLQ retention | Can wait until the detailed design |
| 7. IAM scoping in DynamoDB | Not a spike: checked in the build |
| 8. DSQL isolation views | Only if C is chosen |
| 9. Summary model | Done: [Nemotron Nano 3 30B](spikes/SUMMARY-SPIKE.md#the-decision-2026-12-26) |

The owner agreed on 2026-12-25 that 3, 5 and 7 are no longer spikes. **If C is
chosen, that changes a little:** 8 still applies, and the DSQL half of 3 matters
more, because C's commit rate rests on DSQL's conflict retries, which this
project hasn't measured. One gap: **A's path from AppSync to S3 Vectors has no
numbered spike.** If A is chosen, add one, or plan on a search Lambda.

1. **S3 Vectors search: done.** It ran in stages to 122,972 messages (real
   mail plus Enron), with queries generated and graded by Claude Haiku 4.5
   through Bedrock's `au.` profile, and was torn down on 2026-12-25. **Red at
   118k, and S3 Vectors was kept as a deliberate exception** (see "Decided"
   above). The outcome is in [SEARCH-DESIGN.md](SEARCH-DESIGN.md), the
   results in [the status page](spikes/SEARCH-SPIKE-STATUS.md) and the plan
   in [SEARCH-SPIKE.md](spikes/SEARCH-SPIKE.md).
2. **The cold path from Sydney** (B, and B with DSQL). **Postponed** until
   DynamoDB shows a problem that needs solving. When run: a Go arm64 `api`
   behind HTTP API and CloudFront, with 5 parallel cold requests; then the
   same with a DSQL connect and 4 queries. Pass mark: startup under 1 s
   cold and under 300 ms warm. **Recommended, not decided:** if B is chosen,
   measure its half first when building it, with the
   [A+B hybrid](#two-hybrids-are-worth-keeping-in-view) as the fallback.
3. **Per-account commit serialisation and import mode: not a spike, checked in
   the build.** The database limits are published, and the estimated 5–50
   commits a second for an account (it depends on the candidate) is far above
   the 73 to 300 emails that arrive in a day. What is left is whether a client poller misses a change,
   and whether the batched import works. Those test our own code, so they
   belong in the build.
4. **DSQL economics and PITR: answered from documentation, no spike
   needed.** DPU metering is published as formulas, and two independent
   measurements match them: about $0–3 of DPU a month and $1–5 per import,
   within about 2–3x. PITR is configurable from 1 to 35 days, so 7 days
   (about $2.75 a month) matches the horizon. Bytes per message, which sets
   storage, is still worth measuring if C goes ahead.
5. **AppSync Events: not a spike, checked in the build.** Its authorisation,
   the `onSubscribe` check and IAM publishing are documented. No published
   figure for the delay was found, but a late or lost nudge does no lasting
   harm, because clients catch up anyway. Measure it during the build.
6. **Paper checks: can wait until the detailed design.** The object size
   distribution from a Takeout sample (to set the 128 KB split and import PUT
   cost), and DLQ retention (to meet the 7-day horizon; ses-mail's bucket is
   out of scope for now). They set thresholds and the import cost, not the
   choice.
7. **IAM scoping in DynamoDB: not a spike, checked in the build.** It follows
   from our key design: every table and index partition key starts with the
   account. AWS's documentation doesn't say outright that
   `dynamodb:LeadingKeys` checks an index's own partition key, so one
   automated test stays (below).
8. **DSQL isolation views (small; run only if C is chosen).** Docs plus a
   script: do custom settings (`SET LOCAL jmail.account` read through
   `current_setting`) and updatable `security_barrier` views with
   `CHECK OPTION` work in DSQL, and does a missing setting fail closed?
9. **Which model writes the summaries: done (2026-12-26).** The owner compared five cheap
   models, unnamed, on five of their own threads, and chose Nemotron Nano 3 30B, with Nova
   Lite as the backup. Haiku 4.5 was out, as too expensive. Results and what is still
   uncertain are in [SUMMARY-SPIKE.md](spikes/SUMMARY-SPIKE.md#the-decision-2026-12-26). It
   doesn't affect the choice of candidate.

### Checks for the build

Tests of our own code and setup, written as each part is built:

- **No missed changes (from 3).** A randomised client poller, running against
  bursts of intake and bulk user actions, ends with exactly what the server
  has.
- **Batched import (from 3).** 50,000-message batches finish in the expected
  time and leave live mail unaffected. Record commits a second and conflicts.
- **Nudge delay (from 5).** Time from commit to an open client, and confirm that
  the `onSubscribe` check refuses another account's channel.
- **Index keys and IAM (from 7, wherever scoped credentials reach DynamoDB).**
  Query a GSI with a key that lacks the account's prefix, and expect
  `AccessDenied`. Automate it, and keep it for good.
- **`GetScopedCredentials` (from 7, any candidate that uses it).** Confirm it
  works in ap-southeast-2 and in the pinned Go SDK, and time its first call. If
  it doesn't, fall back to `AssumeRole` plus `TagSession`.

### Open for detailed design

What the detailed design has to settle on search, summaries and the choices
around them. The first group could change how a user sees search work.

#### Broad filters: this needs a decision first

A search by meaning takes one more query for each 100 vectors its filter
matches, and nothing in the tested design stops that growing. Ordinary filters
reach it: at ses-mail's 73 emails a day and 2.15 vectors an email, **"this
year" matches about 57,000 vectors, so over 570 queries**, in about 36 rounds
of 16. The most tested was 3,000 vectors, about 1,400 emails or 19 days of that
mail. Options, **none tested beyond 3,000**:

- **A cap:** window only up to a limit, and tell the user to narrow the filter.
- **Newest first:** window the newest matches up to a limit, and search older
  ones only if asked. Older, better matches would be missed at first.
- **One plain query** above a limit: fast, but it misses results. Its
  recall@10 was 86.6% at 3,000 vectors, and unknown above that.

The choice also decides how much the candidates
[differ on search](#what-the-search-result-means-for-each-candidate).

#### Search behaviour

- **Label, read and flag filters with a search by meaning.** These aren't in
  the index, so they are re-checked after the results come back. If few
  messages carry the label, that can leave few results or none. One way out is
  to get the matching message IDs from the database and put them in the filter,
  50 at a time. In the spike that was complete on the 20 filters tried
  (about 8 queries each, for a few hundred matches), but it wasn't tested with
  reranking, and the cost grows with the number of matches.
- **Person and other filters** (sender, recipient, type). Windows were tested
  with dates alone. A person with many addresses also uses up the 100 filter
  constraints a query may have.
- **Date sort, paging and thread grouping beyond the 50 reranked.** What comes
  after the 50, whether page two is reranked, and how many threads 50 messages
  make.
- **Splitting words at dots and apostrophes:** whether to add the extra text
  field. It would take the last of the ten.
- **Faster previews.** The prototype highlighter took 26 ms at p95 for a
  result, against a 5 ms mark. Remembering stems cut that to 1.5 ms on made-up
  text, which the real one should do.
- **Rechecking sender and paraphrase searches.** Both passed narrowly on 50
  queries each, so measure them again in the first working version.

#### Summaries

- **Keeping them short.** The owner is concerned that Nano's may be too long: on 26 test
  threads, 15 went over the 25 words asked for, and 3 were cut off. A retry, then Nova Lite
  or a cut at a sentence, is [proposed but not
  tested](spikes/SUMMARY-SPIKE.md#open-concern-summaries-that-are-too-long).
- **Long conversations** are barely tested. Check the summaries of real ones once the
  owner's mail is in the new system.

#### How it runs

- **Which changeable metadata to index**, if any: labels, read, flagged, and
  `threadId`, which changes when a message is moved. Each change rewrites every
  vector of the messages it touches.
- **Searches at the same time.** Only one at a time was tested. Each can have 16
  queries under way.
- **The rerank timeout**, after which the merged order is shown.
- **Where the vector counts by date live** and how finely they count, in the
  candidate chosen.

#### Decisions for the owner

- **When to run B's half of spike 2.** B's cold start is its main risk, and
  moving to the A+B hybrid depends on that spike's result, yet it is postponed.
  The recommendation is to choose without it, and measure it first when building
  B (the DSQL half can wait). The other choice is to run it before choosing.
- **The summary budget**, and whether imported history is still summarised up
  front, now [about $37 an account](#summaries-now-dominate-the-cost). The model
  [is chosen](spikes/SUMMARY-SPIKE.md#the-decision-2026-12-26).
  Note that the AWS Budgets action (element 8) blocks all of Bedrock, so it
  would also stop search from embedding queries and reranking.
- **Consent for reranking outside Australia**, if family members join. The
  owner agreed when the only mail was their own.

## Sources and dates

Written on 2026-12-21. Facts come from AWS documentation, What's New posts
and the Sydney Price List API, fetched on that date unless another date is
given. "Unverified" marks items not yet confirmed.

| Fact | Date or status |
| --- | --- |
| S3 Vectors GA; Sydney supported | December 2025 |
| S3 Vectors full-text BM25 and hybrid search (`ENHANCED` indexes) | 2026-11-16, five weeks old |
| Step Functions SDK integration for S3 Vectors | March 2026 |
| Claude Haiku 5.5 released; `au.` profile routes to Sydney and Melbourne only | 2026-10-07; model card checked 2026-12-21 |
| Claude Haiku 4.5: `au.` profile, $1.10 / $5.50 per million tokens; Haiku 5.5 not available to this account for the foreseeable future | Price List 2026-12-21; [spike status](spikes/SEARCH-SPIKE-STATUS.md), 2026-12-24 |
| Cohere Rerank 3.5: us-west-2, not Sydney; no cross-Region routing; $0.002 a search unit | Model card and price list, 2026-12-24 |
| Search quality, latency and limits ([spike status](spikes/SEARCH-SPIKE-STATUS.md)) | Measured 2026-12-24 and 25 |
| Claude Haiku 4.5, Nova Lite and Nova Micro authorised and available to the account; on-demand quotas a minute: 200 requests and 200,000 tokens for each Nova, 10,000 and 5M for Haiku 4.5 | Checked read-only, 2026-12-25 |
| Nemotron Nano 3 30B, Nemotron Super 3 120B and Qwen3 Next 80B: on demand in Sydney, available to the account, 100M tokens a minute each. "No sooner than" retirement dates: 2026-12-15, 2027-03-11 and 2026-09-11 | Checked read-only, 2026-12-25; prices from the Price List, that date |
| Claude Opus 4.6, `au.` profile: $5.50 / $27.50 per million tokens, 3M tokens a minute; no Marketplace agreement yet, so the first call subscribes the account | Checked read-only, 2026-12-25 |
| GPT-6 Luna, `us.` profile from Oregon: $0.11 / $0.55 per million tokens, 4M tokens a minute, authorised but no Marketplace agreement yet; flagged traffic kept up to 30 days | Checked read-only, 2026-12-25 |
| Claude Haiku 5.5 listed for the account, with a tokens-a-minute quota of 0, global included | Checked read-only, 2026-12-25 |
| jmap's summaries on Haiku 4.5: 16,195 calls, about 1,180 tokens in and 20 out | CloudWatch, 2026-02-08 to 2026-12-25; cost calculated from list price |
| Titan Text Embeddings V2 in-Region, $0.026 per million tokens | Price list 2026-12-21 |
| AWS Budgets action to block Bedrock through an SCP | 2026-12-01 (re:Invent) |
| DSQL in Sydney: single-Region / multi-Region | 2026-02-11 / 2026-12-10 |
| DSQL foreign keys, PL/pgSQL, savepoints, triggers | 2026-08-26, 2026-11-19, 2026-12-16, 2026-12-17 |
| DSQL PITR, recovery period configurable 1–35 days; CDC (Kinesis only) | 2026-12-10, docs fetched 2026-12-21; 2026-07-08 |
| DSQL billing: DPU metering formulas, Sydney DPU $9 per million, storage $0.36/GB, PITR storage $0.11/GB | Billing docs fetched 2026-12-21; Price List 2026-12-10 |
| DSQL DPU measured against the formulas: Marc Bowes, 12.5M-row load; Luca Agostini, put and get of 10 KB rows | 2025-06-01/02; 2026-12-20 |
| DSQL quotas: 3,000 rows and 10 MiB per transaction, 1,000 tables; no RLS | Docs checked 2026-12-21 |
| DynamoDB PITR configurable from 1 to 35 days | 2025-01-07 |
| Cognito triggers for federated users; consolidating users; ID token claims | docs fetched 2026-12-21 |
| DynamoDB GSIs are eventually consistent only | Docs checked 2026-12-21 |
| No 10 GB item-collection cap without LSIs | Docs checked 2026-12-21 |
| EventBridge can target AppSync GraphQL mutations (IAM only), not AppSync Events | Docs checked 2026-12-21 |
| AppSync HTTP data sources can SigV4-sign calls to any AWS service | Docs checked 2026-12-21 |
| S3 replication doesn't replicate deletes of a specific version | Docs checked 2026-12-21 |
| AppSync Events handler data sources | 2025-04-24 |
| CloudFront flat-rate plans (Free: 1M requests, 100 GB) | 2025-11 |
| OpenSearch Serverless NextGen GA, scales to zero | 2026-05-28; cold start measured by a third party, December 2026 |
| Aurora Serverless v2 resume about 15 s | Docs checked 2026-12-21 |
| STS [`GetScopedCredentials`](https://docs.aws.amazon.com/STS/latest/APIReference/API_GetScopedCredentials.html): narrows temporary credentials with an inline policy | Released 2026-11-19; docs fetched 2026-12-21 |
| [IAM and STS quotas](https://docs.aws.amazon.com/IAM/latest/UserGuide/reference_iam-quotas.html) and [policy variables](https://docs.aws.amazon.com/IAM/latest/UserGuide/reference_policies_variables.html) | Docs fetched 2026-12-21 |
| [DynamoDB `dynamodb:LeadingKeys`](https://docs.aws.amazon.com/amazondynamodb/latest/developerguide/specifying-conditions.html): prefix match with `StringLike`; every item in batches and transactions checked | Docs fetched 2026-12-21; GSI behaviour unverified |
| [S3 presigned URLs](https://docs.aws.amazon.com/AmazonS3/latest/userguide/using-presigned-url.html) expire with the signing credentials | Docs fetched 2026-12-21 |
| S3 Vectors index is an IAM resource with no condition keys on filters ([authorization reference](https://docs.aws.amazon.com/service-authorization/latest/reference/list_amazons3vectors.html), [access management](https://docs.aws.amazon.com/AmazonS3/latest/userguide/s3-vectors-access-management.html), [limits](https://docs.aws.amazon.com/AmazonS3/latest/userguide/s3-vectors-limitations.html)) | Docs fetched 2026-12-21 |
| [AppSync `useCallerCredentials`](https://docs.aws.amazon.com/appsync/latest/APIReference/API_DynamodbDataSourceConfig.html) takes Cognito credentials only | Docs fetched 2026-12-21 |
| DSQL: no RLS, `security_barrier` views ([CREATE VIEW](https://docs.aws.amazon.com/aurora-dsql/latest/userguide/create-view.html)), `SECURITY DEFINER` SQL functions ([CREATE FUNCTION](https://docs.aws.amazon.com/aurora-dsql/latest/userguide/create-function-syntax-support.html)), IAM role to DB role mapping ([roles](https://docs.aws.amazon.com/aurora-dsql/latest/userguide/using-database-and-iam-roles.html)), triggers supported ([compatibility](https://docs.aws.amazon.com/aurora-dsql/latest/userguide/working-with-postgresql-compatibility-unsupported-features.html)) | Docs fetched 2026-12-21 |
| DSQL [quotas](https://docs.aws.amazon.com/aurora-dsql/latest/userguide/CHAP_quotas.html) (20 clusters per Region, adjustable; 1,000 schemas and tables per database), [IAM resources](https://docs.aws.amazon.com/service-authorization/latest/reference/list_amazonauroradsql.html), [free tier per AWS account](https://aws.amazon.com/rds/aurora/dsql/pricing/) | Docs fetched 2026-12-21 |

Unverified: AppSync to S3 Vectors through an HTTP data source (no numbered
spike covers it); one data-source call per AppSync pipeline function (from
research 02, marked there to verify); Merged API with subscriptions and the
EventBridge target; C's 0.6–1.2 s cold start; Go cold-start
figures of about 50–200 ms; DSQL storage of about 5 KB per message (which
also sets DSQL's write DPU); `dynamodb:LeadingKeys` on GSI queries,
`GetScopedCredentials` in Sydney and its 10–50 ms first-call cost (both in
[Checks for the build](#checks-for-the-build)); and custom settings in DSQL
(spike 8).
